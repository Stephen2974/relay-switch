package main

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Stephen2974/relay-switch/internal/control"
)

// Exercise the real desktop bridge and HTTP listener without creating a
// Wails application, a window or a tray. Reserve an ephemeral port first so
// the startup conflict is deterministic and independent of other instances.
func desktopFixture(t *testing.T) (*Desktop, net.Listener, string) {
	t.Helper()
	reserved, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reserved.Close() })
	port := reserved.Addr().(*net.TCPAddr).Port
	home := t.TempDir()
	d := &Desktop{port: port, core: control.New(t.TempDir(), home, port)}
	t.Cleanup(d.shutdown)
	return d, reserved, home
}

func desktopCall(t *testing.T, d *Desktop, op, payload string) map[string]any {
	t.Helper()
	result := d.Request(t.Context(), op, payload)
	if result.Status != 200 {
		t.Fatalf("%s returned %d", op, result.Status)
	}
	return result.Data
}

func TestDesktopBridgeDuringPortConflict(t *testing.T) {
	d, reserved, home := desktopFixture(t)
	if d.RetryGateway() {
		t.Fatal("reported success on a port held by another process")
	}
	state := desktopCall(t, d, "state", "{}")
	if state["platform"] != runtime.GOOS || state["version"] != version ||
		state["initialized"] != false || state["unlocked"] != false ||
		state["gatewayOnline"] != false || state["gatewayPort"] != d.port {
		t.Fatal("incorrect startup state or desktop metadata")
	}
	workspace, ok := state["workspace"].(map[string]any)
	if !ok || workspace["local"] != true || workspace["online"] != true ||
		workspace["endpoint"] != home || workspace["id"] == "" {
		t.Fatal("the isolated local workspace must remain available")
	}
	for _, key := range []string{"agents", "id", "name"} {
		if _, ok := workspace[key]; !ok {
			t.Fatalf("workspace omitted %s", key)
		}
	}
	if res := d.Request(t.Context(), "state", "[]"); res.Status != 422 ||
		res.Data["platform"] != nil || res.Data["version"] != nil {
		t.Fatal("the bridge must preserve input validation errors")
	}
	d.Background(true)
	if d.background.Load() != (runtime.GOOS != "linux") {
		t.Fatal("unexpected platform support for background mode")
	}
	d.Background(false)
	if d.background.Load() {
		t.Fatal("background mode could not be disabled")
	}

	// A listener conflict must not prevent local management or force the
	// user to unlock the vault again after the port becomes available.
	desktopCall(t, d, "unlock", `{"password":"temporary-fixture-only"}`)
	if err := reserved.Close(); err != nil {
		t.Fatal(err)
	}
	if !d.RetryGateway() {
		t.Fatal("could not retry the released port")
	}
	state = desktopCall(t, d, "state", "{}")
	if state["gatewayOnline"] != true || state["unlocked"] != true ||
		state["initialized"] != true || state["gatewayPort"] != d.port {
		t.Fatal("retry lost the vault session or did not mark the gateway online")
	}
	// Model the interval after Quit sets its flag and before Wails
	// delivers OnShutdown. The listener is still attached at this point.
	d.quitting.Store(true)
	if d.RetryGateway() || d.Request(t.Context(), "state", "{}").Status != 503 {
		t.Fatal("an existing listener or a live vault bypassed the quit flag")
	}
}

func TestDesktopGatewayExposesOnlyInference(t *testing.T) {
	d, reserved, _ := desktopFixture(t)
	base := "http://" + reserved.Addr().String()
	if err := reserved.Close(); err != nil {
		t.Fatal(err)
	}
	if !d.RetryGateway() {
		t.Fatal("could not start the desktop listener")
	}
	client := &http.Client{
		Transport: &http.Transport{}, Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	t.Cleanup(client.CloseIdleConnections)
	check := func(method, path, key string, want int) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, base+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(io.LimitReader(res.Body, 4096))
		if err != nil || res.StatusCode != want || res.Header.Get("Cache-Control") != "no-store" ||
			!json.Valid(body) || strings.Contains(string(body), "workspace") ||
			key != "" && strings.Contains(string(body), key) {
			t.Fatalf("%s %s: unexpected gateway response (HTTP %d, expected %d)", method, path, res.StatusCode, want)
		}
	}
	check("GET", "/v1/models", "", 503)
	desktopCall(t, d, "unlock", `{"password":"temporary-fixture-only"}`)
	check("GET", "/v1/models", "", 401)
	check("GET", "/v1/models", "not-a-real-key", 401)
	key, _ := desktopCall(t, d, "keys/create", `{"routeId":"*","label":"temporary"}`)["token"].(string)
	if key == "" {
		t.Fatal("missing gateway credential")
	}
	check("GET", "/v1/models", key, 200)
	// Even an authenticated gateway client has no HTTP access to the
	// embedded management UI, Wails bindings or previous web API.
	for _, path := range []string{"/", "/admin", "/state", "/api/state", "/wails/runtime"} {
		check("GET", path, key, 404)
	}
	for _, path := range []string{"/api/lock", "/api/unlock", "/api/preview", "/api/servers/save", "/admin/state"} {
		check("POST", path, key, 404)
	}
	check("GET", "/v1/models", key, 200)
	desktopCall(t, d, "lock", "{}")
	check("GET", "/v1/models", key, 503)
}

func TestDesktopConcurrentRetryAndShutdown(t *testing.T) {
	d, reserved, _ := desktopFixture(t)
	addr := reserved.Addr().String()
	if err := reserved.Close(); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 16 {
		wg.Go(func() {
			<-start
			if !d.RetryGateway() {
				t.Error("concurrent retry failed")
			}
			res := d.Request(t.Context(), "state", "{}")
			if res.Status != 200 || res.Data["gatewayOnline"] != true || res.Data["version"] != version {
				t.Error("inconsistent bridge state after retry")
			}
		})
	}
	close(start)
	wg.Wait()
	// Complete an actual request before racing shutdown. This also ensures
	// Serve owns its listener, so a subsequent bind tests its release.
	client := &http.Client{Transport: &http.Transport{}, Timeout: 5 * time.Second}
	res, err := client.Get("http://" + addr + "/v1/models")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	client.CloseIdleConnections()
	stop := make(chan struct{})
	for range 8 {
		wg.Go(func() { <-stop; d.RetryGateway() })
		wg.Go(func() { <-stop; d.shutdown() })
	}
	close(stop)
	wg.Wait()
	if !d.quitting.Load() || d.RetryGateway() {
		t.Fatal("a late listener retry restarted a stopped desktop")
	}
	for _, op := range []string{"state", "unlock", "lock", "inspect", "switch"} {
		payload := `{"password":"temporary-fixture-only"}`
		if result := d.Request(t.Context(), op, payload); result.Status != 503 || result.Data["workspace"] != nil {
			t.Fatalf("desktop accepted a late %s request", op)
		}
		// A request may have passed the desktop flag just before shutdown
		// and still be waiting on the core's management lock.
		if result := d.core.Call(t.Context(), op, payload); result.Status != 503 {
			t.Fatalf("closed core accepted a late %s request", op)
		}
	}
	rebound, err := net.Listen("tcp4", addr)
	if err != nil {
		t.Fatalf("shutdown failed to release the loopback listener: %v", err)
	}
	rebound.Close()
}
