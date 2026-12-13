// Package tests exercises the actual packaged executable over loopback. Set
// RELAY_TEST_BINARY to an absolute executable path to opt in.
package tests

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Stephen2974/relay-switch/internal/testssh"
	"github.com/pelletier/go-toml/v2"
)

type object = map[string]any

func require(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type admin struct {
	client        *http.Client
	base, session string
}

type response struct {
	ID, PreviewID, Session, Fingerprint string
	Initialized, Unlocked               bool
	GatewayPort                         int
	Servers                             []struct{ Tunnel string }
	History                             []struct{ ID string }
	Models                              []string
	Stats                               struct{ Events []struct{ Status int } }
}

func (ui *admin) api(t *testing.T, name string, payload any) response {
	t.Helper()
	var body bytes.Buffer
	method := http.MethodGet
	if payload != nil {
		method = http.MethodPost
		require(t, json.NewEncoder(&body).Encode(payload))
	}
	req, err := http.NewRequestWithContext(t.Context(), method, ui.base+"/api/"+name, &body)
	require(t, err)
	req.Header.Set("X-Relay", "1")
	req.Header.Set("Origin", ui.base)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Relay-Session", ui.session)
	res, err := ui.client.Do(req)
	require(t, err)
	defer res.Body.Close()
	if res.StatusCode != 200 {
		var result struct{ Detail string }
		json.NewDecoder(res.Body).Decode(&result)
		t.Fatalf("%s returned HTTP %d %s", name, res.StatusCode, result.Detail)
	}
	var out response
	require(t, json.NewDecoder(res.Body).Decode(&out))
	return out
}

func (ui *admin) asset(t *testing.T, path string) []byte {
	t.Helper()
	res, err := ui.client.Get(ui.base + path)
	require(t, err)
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	require(t, err)
	if res.StatusCode != 200 || len(data) == 0 {
		t.Fatalf("missing bundled asset %s", path)
	}
	if strings.HasSuffix(path, ".svg") && !strings.HasPrefix(res.Header.Get("Content-Type"), "image/svg+xml") {
		t.Fatalf("wrong media type for %s", path)
	}
	return data
}

func ports(t *testing.T, reserved int) (int, int) {
	t.Helper()
	var allocated []int
	for len(allocated) < 2 {
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		require(t, err)
		defer listener.Close()
		if port := listener.Addr().(*net.TCPAddr).Port; port != reserved {
			allocated = append(allocated, port)
		}
	}
	return allocated[0], allocated[1]
}

func launch(t *testing.T, binary string, tunnelPort int) *admin {
	t.Helper()
	management, gateway := ports(t, tunnelPort)
	dir := t.TempDir()
	cmd := exec.Command(binary, "-port", strconv.Itoa(management), "-gateway-port", strconv.Itoa(gateway),
		"-data-dir", dir, "-no-browser")
	cmd.Dir = dir
	require(t, cmd.Start())
	exit := make(chan error, 1)
	go func() { exit <- cmd.Wait(); close(exit) }()
	t.Cleanup(func() {
		cmd.Process.Kill()
		<-exit
	})
	jar, err := cookiejar.New(nil)
	require(t, err)
	// Do not use a system proxy, follow redirects or connect to an existing
	// user session. All sockets and both temporary directories belong here.
	ui := &admin{
		base: fmt.Sprintf("http://127.0.0.1:%d", management),
		client: &http.Client{
			Transport: &http.Transport{}, Jar: jar, Timeout: 25 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	t.Cleanup(ui.client.CloseIdleConnections)
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-exit:
			t.Fatalf("packaged app exited before serving HTTP: %v", err)
		case <-time.After(50 * time.Millisecond):
		}
		res, err := ui.client.Get(ui.base + "/api/state")
		if err != nil {
			continue
		}
		var state response
		err = json.NewDecoder(res.Body).Decode(&state)
		res.Body.Close()
		if err != nil || res.StatusCode != 200 || state.Initialized || state.GatewayPort != gateway {
			t.Fatal("refusing to operate on anything except the freshly started test app")
		}
		return ui
	}
	t.Fatal("timeout waiting for the packaged app")
	return nil
}

func TestRelease(t *testing.T) {
	binary := os.Getenv("RELAY_TEST_BINARY")
	if binary == "" {
		t.Skip("set RELAY_TEST_BINARY to an absolute release executable path")
	}
	if !filepath.IsAbs(binary) {
		t.Fatal("RELAY_TEST_BINARY must be absolute")
	}
	key := "test-" + rand.Text()
	upstream := httptest.NewServer(testssh.ChatUpstream(key))
	defer upstream.Close()
	ssh := testssh.New(t)
	server := ssh.Server
	ui := launch(t, binary, server.TunnelPort)
	index := ui.asset(t, "/")
	assets := regexp.MustCompile(`(?:src|href)="(/[^"]+)"`).FindAllSubmatch(index, -1)
	if len(assets) < 3 {
		t.Fatal("bundled JavaScript, CSS and icon expected")
	}
	for _, asset := range assets {
		ui.asset(t, string(asset[1]))
	}
	t.Log("Bundled UI assets served")
	ui.session = ui.api(t, "unlock", object{"password": rand.Text()}).Session
	pin := ui.api(t, "servers/probe", object{"host": server.Host, "port": server.Port}).Fingerprint
	if pin != server.Fingerprint {
		t.Fatal("host fingerprint mismatch")
	}
	server.ID = ""
	id := ui.api(t, "servers/save", server).ID
	ui.api(t, "servers/check", object{"id": id})
	t.Log("Fresh vault, pinned SSH authentication and SFTP verified")

	var targets []object
	for _, provider := range []struct{ name, path string }{{"outage", "/unavailable/v1"}, {"primary", "/v1"}} {
		saved := ui.api(t, "providers/save", object{"name": provider.name, "protocol": "chat", "baseUrl": upstream.URL + provider.path, "apiKey": key})
		models := ui.api(t, "providers/models", object{"id": saved.ID}).Models
		if len(models) != 1 || models[0] != "demo-model" {
			t.Fatal("unexpected discovered models")
		}
		targets = append(targets, object{"providerId": saved.ID, "model": models[0]})
	}
	route := ui.api(t, "routes/save", object{"name": "dev", "strategy": "priority", "targets": targets})
	profile := ui.api(t, "profiles/save", object{"name": "test", "agent": "codex", "mode": "gateway", "routeId": route.ID})
	preview := ui.api(t, "preview", object{"serverId": id, "profileId": profile.ID})
	ui.api(t, "deploy", object{"previewId": preview.PreviewID})
	path := filepath.Join(ssh.Home, ".codex", "config.toml")
	raw, err := os.ReadFile(path)
	require(t, err)
	var cfg struct {
		Providers map[string]struct {
			Base  string `toml:"base_url"`
			Token string `toml:"experimental_bearer_token"`
		} `toml:"model_providers"`
	}
	require(t, toml.Unmarshal(raw, &cfg))
	settings := cfg.Providers["relay"]
	if settings.Base != fmt.Sprintf("http://127.0.0.1:%d/v1", server.TunnelPort) ||
		settings.Token == "" || bytes.Contains(raw, []byte(key)) {
		t.Fatal("invalid gateway deployment or leaked provider credential")
	}
	input := strings.NewReader(`{"model":"dev","input":"test","stream":true}`)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, settings.Base+"/responses", input)
	require(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+settings.Token)
	res, err := ui.client.Do(req)
	require(t, err)
	data, err := io.ReadAll(res.Body)
	res.Body.Close()
	require(t, err)
	if res.StatusCode != 200 || !bytes.Contains(data, []byte("Relay demo OK")) || !bytes.Contains(data, []byte("response.completed")) {
		t.Fatalf("incomplete streamed response, HTTP %d", res.StatusCode)
	}
	state := ui.api(t, "state", nil)
	events := state.Stats.Events
	if len(events) != 2 || events[0].Status != 200 || events[1].Status != 503 {
		t.Fatalf("unexpected failover order %+v", events)
	}
	t.Log("Reverse tunnel, real HTTP 503 failover and streamed Chat Completions to Responses verified")
	if len(state.History) != 1 {
		t.Fatal("missing recorded deployment")
	}
	ui.api(t, "rollback", object{"id": state.History[0].ID})
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("rollback did not remove new configuration")
	}
	state = ui.api(t, "state", nil)
	if len(state.Servers) != 1 || state.Servers[0].Tunnel != "off" {
		t.Fatal("tunnel still running after rollback")
	}
	ui.api(t, "lock", object{})
	if ui.api(t, "state", nil).Unlocked {
		t.Fatal("vault still unlocked")
	}
	t.Log("Rollback, tunnel shutdown and vault lock verified")
}
