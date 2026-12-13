package control

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Stephen2974/relay-switch/internal/gateway"
	"github.com/Stephen2974/relay-switch/internal/testssh"
)

const address = "http://127.0.0.1:17430"
const password = "fixture-pass-123"

type desktop struct {
	t   *testing.T
	svc *Service
}

func newDesktop(t *testing.T) *desktop {
	t.Helper()
	svc := New(t.TempDir(), t.TempDir(), 17431)
	t.Cleanup(svc.Close)
	return &desktop{t: t, svc: svc}
}

func (b *desktop) call(path string, body any, status int) object {
	b.t.Helper()
	if body == nil {
		body = object{}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		b.t.Fatal(err)
	}
	response := b.svc.Call(b.t.Context(), path, string(raw))
	if response.Status != status {
		b.t.Fatalf("%s got %d want %d: %v", path, response.Status, status, response.Data["detail"])
	}
	raw, err = json.Marshal(response.Data)
	if err != nil {
		b.t.Fatal(err)
	}
	var result object
	if err = json.Unmarshal(raw, &result); err != nil {
		b.t.Fatal(err)
	}
	return result
}

func (b *desktop) login() { b.t.Helper(); b.call("unlock", object{"password": password}, 200) }
func (b *desktop) save(section string, body any) string {
	b.t.Helper()
	return b.call(section+"/save", body, 200)["id"].(string)
}
func (b *desktop) host(f *testssh.Fixture) string {
	b.t.Helper()
	target := f.Server
	target.ID = ""
	probe := b.call("servers/probe", object{"host": target.Host, "port": target.Port}, 200)
	if probe["fingerprint"] != target.Fingerprint {
		b.t.Fatal("wrong fingerprint")
	}
	sid := b.save("servers", target)
	b.call("servers/check", object{"id": sid}, 200)
	b.call("workspaces/connect", object{"serverId": sid}, 200)
	return sid
}

func TestDesktopLockAndPayloads(t *testing.T) {
	b := newDesktop(t)
	if b.call("state", nil, 200)["initialized"] != false {
		t.Fatal("unexpected vault")
	}
	b.call("servers/probe", object{}, 401)
	b.call("unlock", object{"password": "short"}, 400)
	b.login()
	b.call("unlock", object{"password": "invalid-value"}, 409)
	if b.call("state", nil, 200)["unlocked"] != true {
		t.Fatal("unlock lost")
	}
	for _, raw := range []string{"", "null", "[]", `{"id":"a","id":"b"}`} {
		if b.svc.Call(t.Context(), "state", raw).Status != 422 {
			t.Fatal("invalid IPC accepted")
		}
	}
	b.call("lock", object{}, 200)
	if b.call("state", nil, 200)["unlocked"] != false {
		t.Fatal("lock failed")
	}
	b.call("inspect", object{"serverId": b.svc.localID}, 401)
	b.call("unlock", object{"password": "invalid-value"}, 401)
	b.login()
}

func TestLegacyVault(t *testing.T) {
	b := newDesktop(t)
	enc, err := os.ReadFile("testdata/legacy.b64")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(enc)))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b.svc.path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		b.call("unlock", object{"password": "test-migration"}, 200)
		d := b.svc.data
		if d.profile("imported").Name != "开发配置" || d.provider("provider").APIKey != "migration-test-only" || !d.canRollback(d.History[0]) || d.server("s").Port != 22 {
			t.Fatal("legacy vault schema mismatch")
		}
		state := fmt.Sprint(b.call("state", nil, 200))
		if strings.Contains(state, "migration-test-only") || strings.Contains(state, "fixture-value-only") {
			t.Fatal("secret leaked")
		}
		b.save("profiles", object{"id": "imported", "name": "开发配置", "agent": "codex", "mode": "custom"})
		b.call("lock", object{}, 200)
	}
}

func TestModelDiscoveryAndRedirectPolicy(t *testing.T) {
	b := newDesktop(t)
	b.login()
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected forwarded credentials")
		}
		switch r.URL.Path {
		case "/v1/models":
			if r.Header.Get("Authorization") != "Bearer dummy" {
				t.Error("missing auth")
			}
			fmt.Fprint(w, `{"data":[{"id":"fast"},{"id":"fast"},{"id":"bad name"},{"id":"a/b"}]}`)
		case "/v1beta/models":
			if r.Header.Get("X-Goog-Api-Key") != "dummy" {
				t.Error("missing Gemini auth")
			}
			fmt.Fprint(w, `{"models":[{"name":"models/gemini-pro"}]}`)
		case "/redirect/models":
			http.Redirect(w, r, "/secret", 302)
		default:
			t.Error("unexpected request", r.URL.Path)
		}
	}))
	defer mock.Close()
	for _, tc := range []struct {
		protocol, path, result string
		status                 int
	}{
		{"chat", "", "[fast a/b]", 200}, {"gemini", "", "[gemini-pro]", 200}, {"openai", "/redirect", "", 400},
	} {
		id := b.save("providers", object{"name": tc.protocol, "protocol": tc.protocol, "baseUrl": mock.URL + tc.path, "apiKey": "dummy"})
		res := b.call("providers/models", object{"id": id}, tc.status)
		if tc.status == 200 && fmt.Sprint(res["models"]) != tc.result {
			t.Fatal(res)
		}
		b.call("providers/save", object{"id": id, "name": tc.protocol, "protocol": tc.protocol, "baseUrl": "https://different.example"}, 400)
	}
	for _, addr := range []string{"http://insecure.example/v1", "https://user:pass@example.org", "https://example.org?key=0", "file:///tmp"} {
		b.call("providers/save", object{"name": "bad", "protocol": "chat", "baseUrl": addr, "apiKey": "dummy"}, 400)
	}
}

func TestDirectGatewaySwitchAndUndo(t *testing.T) {
	f := testssh.New(t)
	b := newDesktop(t)
	b.login()
	sid := b.host(f)
	pid := b.save("providers", object{"name": "Example", "protocol": "openai", "baseUrl": "https://example.org", "apiKey": "fixture-secret"})
	rid := b.save("routes", object{"name": "primary", "strategy": "priority", "targets": []gateway.Target{{ProviderID: pid, Model: "test"}}})
	a := b.save("profiles", object{"name": "via gateway", "agent": "codex", "mode": "gateway", "routeId": rid})
	direct := b.save("profiles", object{"name": "direct", "agent": "codex", "mode": "direct", "model": "test", "providerId": pid})
	deploy := func(profile string) string {
		t.Helper()
		plan := b.call("preview", object{"serverId": sid, "profileId": profile}, 200)
		if strings.Contains(fmt.Sprint(plan), "fixture-secret") || strings.Contains(fmt.Sprint(plan), "rly-") {
			t.Fatal("unmasked preview")
		}
		payload := object{"previewId": plan["previewId"]}
		b.call("switch", payload, 200)
		b.call("switch", payload, 409)
		return b.svc.data.History[0].ID
	}
	original := deploy(a)
	path := filepath.Join(f.Home, ".codex", "config.toml")
	read := func() string {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	old := read()
	if !strings.Contains(old, "rly-") || strings.Contains(old, "fixture-secret") || b.svc.tunnels.Status(sid) != "online" {
		t.Fatal("gateway setup failed")
	}
	second := deploy(direct)
	if !strings.Contains(read(), "fixture-secret") || len(b.svc.config.Load().Keys) != 0 {
		t.Fatal("direct mode did not revoke gateway key")
	}
	for collection, id := range map[string]string{"routes": rid, "profiles": a, "providers": pid} {
		b.call(collection+"/delete", object{"id": id}, 409)
	}
	edited := f.Server
	edited.ID = sid
	edited.TunnelPort = 1025
	b.call("servers/save", edited, 409)
	edited.TunnelPort = f.Server.TunnelPort
	edited.Name = "renamed-host"
	b.save("servers", edited)
	b.call("rollback", object{"id": second}, 409)
	b.call("workspaces/connect", object{"serverId": sid}, 200)
	b.call("rollback", object{"id": original}, 409)
	b.call("rollback", object{"id": second}, 200)
	if b.svc.data.History[0].ServerName != "renamed-host" {
		t.Fatal("rollback must identify the current host")
	}
	if read() != old || len(b.svc.config.Load().Keys) != 1 {
		t.Fatal("prior gateway config not restored")
	}
	b.call("lock", object{}, 200)
	if b.svc.tunnels.Status(sid) != "off" || b.svc.config.Load() != nil {
		t.Fatal("still active")
	}
	b.login()
	b.call("workspaces/connect", object{"serverId": sid}, 200)
	b.call("rollback", object{"id": original}, 200)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("did not restore absent state")
	}
	b.call("profiles/delete", object{"id": a}, 200)
	b.call("routes/delete", object{"id": rid}, 200)
}

func TestCustomConflictAndRecovery(t *testing.T) {
	f := testssh.New(t)
	b := newDesktop(t)
	b.login()
	sid := b.host(f)
	profile := b.save("profiles", object{"name": "custom", "mode": "custom", "agent": "codex", "config": `model = "local"`, "authConfig": `{"OPENAI_API_KEY":"fixture-secret"}`})
	args := object{"serverId": sid, "profileId": profile}
	plan := b.call("preview", args, 200)
	path := filepath.Join(f.Home, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(raw string) {
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("# externally edited\r\n")
	b.call("switch", object{"previewId": plan["previewId"]}, 409)
	plan = b.call("preview", args, 200)
	payload := object{"previewId": plan["previewId"]}
	e := b.svc.previews[plan["previewId"].(string)].changes[0]
	b.call("workspaces/local", object{}, 200)
	b.call("switch", payload, 409)
	b.call("workspaces/connect", object{"serverId": sid}, 200)
	e.ServerName = "obsolete name"
	next := b.svc.data.clone()
	next.Pending = &e
	if err := b.svc.commit(next); err != nil {
		t.Fatal(err)
	}
	b.call("lock", object{}, 200)
	b.login()
	pending, ok := b.call("state", nil, 200)["pending"].(object)
	if !ok || pending["serverId"] != sid || pending["serverName"] != f.Server.Name {
		t.Fatal("lost journal or stale recovery target")
	}
	b.call("preview", args, 409)
	b.call("workspaces/connect", object{"serverId": sid}, 200)
	write("# third party")
	b.call("recover", object{}, 409)
	write(`model = "local"`)
	b.call("recover", object{}, 200)
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != "# externally edited\r\n" {
		t.Fatal("recovery did not preserve bytes")
	}
	plan = b.call("preview", args, 200)
	b.call("switch", object{"previewId": plan["previewId"]}, 200)
	if strings.Contains(fmt.Sprint(b.call("state", nil, 200)), "fixture-secret") {
		t.Fatal("secret in state")
	}
	b.call("rollback", object{"id": b.svc.data.History[0].ID}, 200)
	if _, err = os.Stat(filepath.Join(f.Home, ".codex", "auth.json")); !os.IsNotExist(err) {
		t.Fatal("extra file still exists")
	}
}
