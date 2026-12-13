// Package tests exercises the desktop IPC boundary and a real loopback
// inference listener against disposable SSH and upstream fixtures.
package tests

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Stephen2974/relay-switch/internal/control"
	"github.com/Stephen2974/relay-switch/internal/device"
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

type desktop struct {
	service    *control.Service
	client     *http.Client
	base, home string
	secrets    []string
}

type response struct {
	ID, PreviewID, Fingerprint                       string
	Initialized, Unlocked, GatewayOnline, Remembered bool
	Created, CreatedRoute, QuickSafe                 bool
	GatewayPort                                      int
	Workspace                                        struct {
		ID, Tunnel    string
		Local, Online bool
		Agents        map[string]struct {
			Model, Provider, Effort, ProfileID string
			Exists, Valid, Modified            bool
		}
	}
	Servers []struct {
		Tunnel    string
		Connected bool
	}
	History []struct {
		ID, ServerID, Action, Agent, BatchID string
		CanRollback                          bool
	}
	Models []string
	Files  []struct {
		Path    string
		Changed bool
	}
	Stats struct {
		Requests, Failures, InputTokens, OutputTokens int
		Events                                        []struct {
			Status          int
			Provider, Model string
		}
	}
}

// Serialize both sides of the same Request(op, payload) contract used by the
// embedded desktop window. None of these operations have an HTTP route.
func (d *desktop) call(t *testing.T, op string, payload any, want int) response {
	t.Helper()
	if payload == nil {
		payload = object{}
	}
	raw, err := json.Marshal(payload)
	require(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	res := d.service.Call(ctx, op, string(raw))
	if res.Status != want {
		t.Fatalf("%s status %d, expected %d: %v", op, res.Status, want, res.Data["detail"])
	}
	data, err := json.Marshal(res.Data)
	require(t, err)
	for _, secret := range d.secrets {
		if bytes.Contains(data, []byte(secret)) {
			t.Fatalf("%s leaked a credential to the desktop", op)
		}
	}
	var out response
	require(t, json.Unmarshal(data, &out))
	return out
}

func (d *desktop) ok(t *testing.T, op string, payload any) response {
	t.Helper()
	return d.call(t, op, payload, 200)
}

func start(t *testing.T) *desktop {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	require(t, err)
	port := listener.Addr().(*net.TCPAddr).Port
	home := t.TempDir()
	service := control.New(t.TempDir(), home, port)
	server := &http.Server{Handler: service.Gateway, ReadHeaderTimeout: 5 * time.Second}
	exited := make(chan error, 1)
	go func() { exited <- server.Serve(listener) }()
	client := &http.Client{
		Transport: &http.Transport{}, Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	t.Cleanup(func() {
		client.CloseIdleConnections()
		service.Close()
		if err := server.Close(); err != nil {
			t.Error(err)
		}
		if err := <-exited; !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("gateway stopped: %v", err)
		}
	})
	d := &desktop{service: service, client: client, home: home, base: "http://" + listener.Addr().String() + "/v1"}
	state := d.ok(t, "state", nil)
	if state.Initialized || state.Unlocked || !state.GatewayOnline || state.GatewayPort != port ||
		!state.Workspace.Local || state.Workspace.ID == "" {
		t.Fatal("fresh desktop did not start in an empty local workspace")
	}
	return d
}

type endpoint struct {
	Base  string `toml:"base_url"`
	Token string `toml:"experimental_bearer_token"`
}

func readCodex(t *testing.T, path, base, apiKey string) endpoint {
	t.Helper()
	raw, err := os.ReadFile(path)
	require(t, err)
	var cfg struct {
		Model     string              `toml:"model"`
		Provider  string              `toml:"model_provider"`
		Effort    string              `toml:"model_reasoning_effort"`
		Providers map[string]endpoint `toml:"model_providers"`
	}
	require(t, toml.Unmarshal(raw, &cfg))
	target := cfg.Providers["relay"]
	if cfg.Model != "dev" || cfg.Provider != "relay" || cfg.Effort != "high" || target.Base != base ||
		!strings.HasPrefix(target.Token, "rly-") || bytes.Contains(raw, []byte(apiKey)) {
		t.Fatal("invalid Codex gateway settings or exposed provider credential")
	}
	return target
}

func (d *desktop) request(t *testing.T, target endpoint, stream bool, want int) {
	t.Helper()
	method, url, body := http.MethodGet, target.Base+"/models", ""
	if stream {
		method, url, body = http.MethodPost, target.Base+"/responses", `{"model":"client-override","input":"test","stream":true}`
	}
	req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
	require(t, err)
	req.Header.Set("Authorization", "Bearer "+target.Token)
	req.Header.Set("Content-Type", "application/json")
	res, err := d.client.Do(req)
	require(t, err)
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	require(t, err)
	if res.StatusCode != want {
		t.Fatalf("gateway status %d, expected %d", res.StatusCode, want)
	}
	if stream && (!strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") ||
		!bytes.Contains(data, []byte("Relay demo OK")) || !bytes.Contains(data, []byte("response.output_text.delta")) ||
		!bytes.Contains(data, []byte("response.completed")) || bytes.Contains(data, []byte("Simulated outage"))) {
		t.Fatal("invalid Responses event stream after failover")
	}
	if !stream && want == 200 {
		var list struct{ Data []struct{ ID string } }
		require(t, json.Unmarshal(data, &list))
		if len(list.Data) != 1 || list.Data[0].ID != "dev" {
			t.Fatal("unexpected models for route-scoped credential")
		}
	}
	for _, secret := range d.secrets {
		if bytes.Contains(data, []byte(secret)) {
			t.Fatal("gateway response leaked credentials")
		}
	}
}

func TestRelease(t *testing.T) {
	apiKey, password := "test-"+rand.Text(), rand.Text()
	upstream := httptest.NewServer(testssh.ChatUpstream(apiKey))
	t.Cleanup(upstream.Close)
	d := start(t)
	ssh := testssh.New(t)
	server := ssh.Server
	d.secrets = []string{apiKey, password, server.Password, "rly-", "fixture-login-private"}
	localPath := filepath.Join(d.home, ".codex", "config.toml")
	loginPath := filepath.Join(d.home, ".codex", "auth.json")
	original := []byte("# keep this\r\nmodel='local-default'\r\n[mcp_servers.docs]\r\ncommand='docs'\r\n")
	login := []byte("fixture-login-private")
	require(t, os.Mkdir(filepath.Dir(localPath), 0700))
	require(t, os.WriteFile(localPath, original, 0600))
	require(t, os.WriteFile(loginPath, login, 0600))
	d.ok(t, "unlock", object{"password": password})
	state := d.ok(t, "state", nil)
	local := state.Workspace.ID
	if !state.Unlocked || !state.Initialized || state.Workspace.Agents["codex"].Model != "local-default" {
		t.Fatal("local discovery failed")
	}

	pin := d.ok(t, "servers/probe", object{"host": server.Host, "port": server.Port}).Fingerprint
	if pin != server.Fingerprint {
		t.Fatal("host fingerprint mismatch")
	}
	server.ID = ""
	id := d.ok(t, "servers/save", server).ID
	d.ok(t, "servers/check", object{"id": id})
	var targets []object
	for _, p := range []struct{ name, path string }{{"outage", "/unavailable/v1"}, {"primary", "/v1"}} {
		saved := d.ok(t, "providers/save", object{"name": p.name, "protocol": "chat", "baseUrl": upstream.URL + p.path, "apiKey": apiKey})
		models := d.ok(t, "providers/models", object{"id": saved.ID}).Models
		if len(models) != 1 || models[0] != "demo-model" {
			t.Fatal("unexpected discovered models")
		}
		targets = append(targets, object{"providerId": saved.ID, "model": models[0]})
	}
	route := d.ok(t, "routes/save", object{"name": "dev", "strategy": "priority", "targets": targets})
	profile := d.ok(t, "profiles/save", object{"name": "test", "agent": "codex", "mode": "gateway", "routeId": route.ID, "effort": "high"})
	localPick := object{"serverId": local, "profileId": profile.ID}
	remotePick := object{"serverId": id, "profileId": profile.ID}
	stale := d.ok(t, "preview", localPick)
	d.call(t, "preview", remotePick, 409)
	d.ok(t, "workspaces/connect", object{"serverId": id})
	d.call(t, "switch", object{"previewId": stale.PreviewID}, 409)
	opens := ssh.PasswordCalls.Load()
	d.ok(t, "inspect", object{"serverId": id})
	preview := d.ok(t, "preview", remotePick)
	if ssh.PasswordCalls.Load() != opens || opens == 0 || len(preview.Files) != 1 ||
		preview.Files[0].Path != ".codex/config.toml" || !preview.Files[0].Changed {
		t.Fatal("SSH session was not reused or unexpected remote preview")
	}
	remotePath := filepath.Join(ssh.Home, ".codex", "config.toml")
	if _, err := os.Stat(remotePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preview wrote a file")
	}
	d.ok(t, "switch", object{"previewId": preview.PreviewID})
	d.call(t, "switch", object{"previewId": preview.PreviewID}, 409)
	remoteTarget := readCodex(t, remotePath, fmt.Sprintf("http://127.0.0.1:%d/v1", server.TunnelPort), apiKey)
	raw, err := os.ReadFile(localPath)
	require(t, err)
	if !bytes.Equal(raw, original) {
		t.Fatal("remote switch altered local configuration")
	}
	state = d.ok(t, "state", nil)
	if len(state.History) != 1 || !state.History[0].CanRollback || state.History[0].ServerID != id ||
		state.Workspace.Local || state.Workspace.ID != id || !state.Workspace.Online || state.Workspace.Tunnel != "online" ||
		len(state.Servers) != 1 || !state.Servers[0].Connected {
		t.Fatal("missing remote binding, active connection or tunnel")
	}
	remoteChange := state.History[0].ID
	t.Log("Pinned SSH connection reused for inspection and preview, then switched remote Codex")

	// Management and forwarding have independent lifetimes. Switching the
	// management workspace must leave the deployed tunnel operational.
	d.ok(t, "workspaces/local", object{})
	d.call(t, "rollback", object{"id": remoteChange}, 409)
	d.request(t, remoteTarget, true, 200)
	state = d.ok(t, "state", nil)
	stats := state.Stats
	if !state.Workspace.Local || state.Workspace.ID != local || len(state.Servers) != 1 || state.Servers[0].Connected ||
		stats.Requests != 1 || stats.Failures != 0 || stats.InputTokens != 8 || stats.OutputTokens != 3 ||
		len(stats.Events) != 2 || stats.Events[0].Status != 200 || stats.Events[0].Provider != "primary" ||
		stats.Events[0].Model != "demo-model" || stats.Events[1].Status != 503 || stats.Events[1].Provider != "outage" {
		t.Fatalf("unexpected failover stats %+v", stats)
	}
	t.Log("Reverse tunnel survived workspace change, failed over on HTTP 503 and streamed Chat Completions as Responses")

	preview = d.ok(t, "preview", localPick)
	d.ok(t, "switch", object{"previewId": preview.PreviewID})
	localTarget := readCodex(t, localPath, d.base, apiKey)
	raw, err = os.ReadFile(localPath)
	require(t, err)
	if !bytes.Contains(raw, []byte("[mcp_servers.docs]")) || !bytes.Contains(raw, []byte("command='docs'")) {
		t.Fatal("local switch changed unrelated MCP settings")
	}
	state = d.ok(t, "state", nil)
	summary := state.Workspace.Agents["codex"]
	if len(state.History) != 2 || state.History[0].ServerID != local || localTarget.Token == remoteTarget.Token ||
		!summary.Exists || !summary.Valid || summary.Modified || summary.Model != "dev" || summary.Provider != "relay" ||
		summary.Effort != "high" || summary.ProfileID != profile.ID {
		t.Fatal("local gateway binding is missing, stale or shared")
	}
	d.request(t, localTarget, true, 200)
	d.ok(t, "rollback", object{"id": state.History[0].ID})
	d.request(t, localTarget, false, 401)
	d.request(t, remoteTarget, false, 200)
	for path, want := range map[string][]byte{localPath: original, loginPath: login} {
		bytesAfter, err := os.ReadFile(path)
		require(t, err)
		if !bytes.Equal(bytesAfter, want) {
			t.Fatal("local rollback did not preserve exact bytes")
		}
	}

	d.ok(t, "workspaces/connect", object{"serverId": id})
	d.ok(t, "rollback", object{"id": remoteChange})
	if _, err := os.Stat(remotePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("rollback did not remove remote configuration")
	}
	state = d.ok(t, "state", nil)
	if len(state.Servers) != 1 || state.Servers[0].Tunnel != "off" {
		t.Fatal("tunnel still running after rollback")
	}
	// Check the revoked token through our own listener, never a released port.
	remoteTarget.Base = d.base
	d.request(t, remoteTarget, false, 401)
	d.ok(t, "lock", nil)
	state = d.ok(t, "state", nil)
	if state.Unlocked || !state.Workspace.Local || len(state.History) != 0 || len(state.Workspace.Agents) != 0 {
		t.Fatal("lock left private workspace data visible")
	}
	d.call(t, "inspect", object{"serverId": local}, 401)
	d.request(t, localTarget, false, 503)
	d.call(t, "unlock", object{"password": rand.Text()}, 401)
	d.ok(t, "unlock", object{"password": password})
	state = d.ok(t, "state", nil)
	if !state.Unlocked || len(state.History) != 4 || state.Stats.Requests != 0 {
		t.Fatal("vault history or gateway reset failed after unlocking again")
	}
	t.Log("Separate local and remote keys, byte-exact rollback, tunnel teardown and vault lock verified")
}

func TestDeviceAutoUnlock(t *testing.T) {
	if !device.Supported {
		t.Skip("Windows current-user DPAPI required")
	}
	dir, home, password := t.TempDir(), t.TempDir(), rand.Text()
	// No profiles or gateway requests are involved in this lifecycle check.
	run := func(fn func(*desktop)) {
		t.Helper()
		svc := control.New(dir, home, 0)
		defer svc.Close()
		svc.AutoUnlock(t.Context())
		fn(&desktop{service: svc, secrets: []string{password}})
	}
	// A stale device credential alone must never create a new vault.
	require(t, device.Remember(dir, rand.Text()))
	run(func(d *desktop) {
		if state := d.ok(t, "state", nil); state.Initialized || state.Unlocked {
			t.Fatal("stale device credential initialized a new vault")
		}
		d.ok(t, "unlock", object{"password": password, "remember": true})
		if !d.ok(t, "state", nil).Remembered {
			t.Fatal("remember option did not persist")
		}
	})
	run(func(d *desktop) {
		if state := d.ok(t, "state", nil); !state.Unlocked || !state.Remembered {
			t.Fatal("normal exit lost automatic unlock")
		}
		d.ok(t, "lock", nil)
		if device.Saved(dir) {
			t.Fatal("manual lock retained the credential")
		}
	})
	run(func(d *desktop) {
		if state := d.ok(t, "state", nil); state.Unlocked || !state.Initialized || state.Remembered {
			t.Fatal("unexpected automatic unlock after manual lock")
		}
		d.ok(t, "unlock", object{"password": password, "remember": true})
		d.ok(t, "device/forget", nil)
		if state := d.ok(t, "state", nil); !state.Unlocked || state.Remembered {
			t.Fatal("forgetting the credential changed the running session")
		}
	})
}

func TestReleaseVersion(t *testing.T) {
	binary := os.Getenv("RELAY_TEST_BINARY")
	if binary == "" {
		t.Skip("set RELAY_TEST_BINARY to an absolute release executable path to check --version")
	}
	if !filepath.IsAbs(binary) {
		t.Fatal("RELAY_TEST_BINARY must be absolute")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "--version")
	cmd.Dir = t.TempDir()
	cmd.Env = []string{"HOME=" + cmd.Dir, "USERPROFILE=" + cmd.Dir, "APPDATA=" + cmd.Dir, "LOCALAPPDATA=" + cmd.Dir,
		"TEMP=" + cmd.Dir, "TMP=" + cmd.Dir, "TMPDIR=" + cmd.Dir}
	data, err := cmd.Output()
	require(t, err)
	if string(bytes.TrimSpace(data)) != "0.3.0" {
		t.Fatal("unexpected release version")
	}
}
