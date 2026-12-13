package control

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Stephen2974/relay-switch/internal/testssh"
)

func TestTrayLockCancelsStalledProbe(t *testing.T) {
	b := newDesktop(t)
	b.login()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := l.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	result := make(chan Response, 1)
	ctx := t.Context()
	raw, _ := json.Marshal(object{"host": "127.0.0.1", "port": l.Addr().(*net.TCPAddr).Port})
	go func() { result <- b.svc.Call(ctx, "servers/probe", string(raw)) }()
	c, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	started := time.Now()
	b.call("lock", nil, 200)
	reply := <-result
	if reply.Status == 200 || time.Since(started) > 4*time.Second || b.svc.data != nil {
		t.Fatal("stalled lookup prevented locking")
	}
}

func TestGeminiSettingsOnlyPreservesEnvironment(t *testing.T) {
	b := newDesktop(t)
	b.login()
	id := b.svc.localID
	dir := filepath.Join(b.svc.home, ".gemini")
	settings := filepath.Join(dir, "settings.json")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	source := `{"model":{"name":"example"}}`
	if err := os.WriteFile(settings, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	saved := b.call("profiles/capture", object{"name": "local settings", "agent": "gemini", "serverId": id}, 200)
	if err := os.WriteFile(settings, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	const env = "KEEP=secret-from-target\n"
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(env), 0600); err != nil {
		t.Fatal(err)
	}
	review := b.localPlan(object{"profileId": saved["id"]})
	if len(review["files"].([]any)) != 1 || strings.Contains(fmt.Sprint(review), ".env") {
		t.Fatal("unexpected .env operation")
	}
	b.confirm(review)
	if b.read(".gemini/settings.json") != source || b.read(".gemini/.env") != env {
		t.Fatal("unexpected changes")
	}
	b.confirm(b.localPlan(object{"restoreAgent": "gemini"}))
	if b.read(".gemini/settings.json") != "{}" || b.read(".gemini/.env") != env {
		t.Fatal("restore touched the .env file")
	}
}

func TestGeminiSettingsAloneCannotStrandGatewayKey(t *testing.T) {
	b := newDesktop(t)
	b.login()
	sid := b.svc.localID
	provider := b.save("providers", object{"name": "Example", "protocol": "gemini", "baseUrl": "https://example.org", "apiKey": "fixture-only"})
	b.confirm(b.localPlan(object{"quick": object{"agent": "gemini", "model": "gemini-test", "gateway": true, "providerId": provider}}))
	key := b.svc.config.Load().Keys[0].Token
	env := b.read(".gemini/.env")
	settings := b.read(".gemini/settings.json")
	custom := b.save("profiles", object{"name": "settings", "agent": "gemini", "mode": "custom", "authConfig": `{"model":{"name":"changed"}}`})
	group := b.save("presets", object{"name": "group", "picks": object{"gemini": custom}})
	for _, args := range []object{{"profileId": custom}, {"presetId": group}} {
		args["serverId"] = sid
		reply := b.call("preview", args, 409)
		if !strings.Contains(fmt.Sprint(reply["detail"]), "settings.json") || b.read(".gemini/.env") != env ||
			b.read(".gemini/settings.json") != settings || b.svc.config.Load().Keys[0].Token != key {
			t.Fatal("the settings-only preview did not protect the previous credential")
		}
	}
	full := b.save("profiles", object{"name": "full", "agent": "gemini", "mode": "custom", "config": "GEMINI_MODEL=manual\n", "authConfig": "{}"})
	b.confirm(b.localPlan(object{"profileId": full}))
	if len(b.svc.config.Load().Keys) != 0 {
		t.Fatal("full switch left an active gateway credential")
	}
	b.call("rollback", object{"id": b.svc.data.History[0].ID}, 200)
	if b.read(".gemini/.env") != env || b.svc.config.Load().Keys[0].Token != key {
		t.Fatal("full switch could not be undone")
	}
	b.confirm(b.localPlan(object{"restoreAgent": "gemini"}))
	b.confirm(b.localPlan(object{"profileId": custom}))
	if !strings.Contains(b.read(".gemini/settings.json"), "changed") {
		t.Fatal("settings-only switch must still work outside gateway mode")
	}
}

func TestExitManagementOnDesktopAndSSH(t *testing.T) {
	for _, remote := range []bool{false, true} {
		t.Run(fmt.Sprintf("remote=%t", remote), func(t *testing.T) {
			b := newDesktop(t)
			b.login()
			sid, home := b.svc.localID, b.svc.home
			if remote {
				host := testssh.New(t)
				sid, home = b.host(host), host.Home
			}
			if err := os.MkdirAll(filepath.Join(home, ".codex"), 0700); err != nil {
				t.Fatal(err)
			}
			first := "# before Relay\r\nmodel = \"original\"\r\n"
			filename := filepath.Join(home, ".codex", "config.toml")
			auth := filepath.Join(home, ".codex", "auth.json")
			if err := os.WriteFile(filename, []byte(first), 0600); err != nil {
				t.Fatal(err)
			}
			profile := b.save("profiles", object{"name": "Login", "mode": "custom", "agent": "codex", "config": "model = \"session\"", "authConfig": `{"login":"fixture-sensitive-content"}`})
			upstream := b.save("providers", object{"name": "Test", "protocol": "openai", "baseUrl": "https://example.org", "apiKey": "fixture-credential"})
			b.confirm(b.call("preview", object{"profileId": profile, "serverId": sid}, 200))
			b.confirm(b.call("preview", object{"serverId": sid, "quick": object{"agent": "codex", "model": "sample", "providerId": upstream, "gateway": true}}, 200))
			check := object{"restoreAgent": "codex", "serverId": sid}
			plan := b.call("preview", check, 200)
			if plan["restoreCount"] != float64(2) || plan["quickSafe"] != false || len(plan["files"].([]any)) != 2 {
				t.Fatal("incomplete restore preview")
			}
			if s := fmt.Sprint(plan); strings.Contains(s, "fixture-") || strings.Contains(s, "rly-") {
				t.Fatal("sensitive value in preview")
			}
			if len(b.svc.data.gatewayConfig(sid, b.svc.port).Keys) != 1 {
				t.Fatal("preview revoked active key")
			}
			// Simulate a login refreshing between review and confirmation.
			if err := os.WriteFile(auth, []byte(`{"changed":true}`), 0600); err != nil {
				t.Fatal(err)
			}
			b.call("switch", object{"previewId": plan["previewId"]}, 409)
			b.call("preview", check, 409)
			if err := os.WriteFile(auth, []byte(`{"login":"fixture-sensitive-content"}`), 0600); err != nil {
				t.Fatal(err)
			}
			fresh := b.call("preview", check, 200)
			b.confirm(fresh)
			b.call("switch", object{"previewId": fresh["previewId"]}, 409)
			raw, err := os.ReadFile(filename)
			if err != nil || string(raw) != first {
				t.Fatal("did not restore exact pre-Relay contents", err)
			}
			if _, err := os.Stat(auth); !os.IsNotExist(err) {
				t.Fatal("newly created auth file should have been removed")
			}
			srv := b.svc.data.server(sid)
			if len(srv.Bindings) != 0 || srv.Enabled || len(b.svc.data.gatewayConfig(sid, b.svc.port).Keys) != 0 {
				t.Fatal("gateway credentials still enabled")
			}
			e := b.svc.data.History[0]
			if e.Action != "restore" || b.svc.data.canRollback(e) || e.Before != nil || e.After != nil {
				t.Fatal("unsafe restore audit")
			}
			if b.svc.data.profile(profile) == nil {
				t.Fatal("removed saved profile")
			}
			if remote {
				if _, err := os.Stat(filepath.Join(b.svc.home, ".codex", "config.toml")); !os.IsNotExist(err) {
					t.Fatal("remote operation changed local files")
				}
			}
		})
	}
}
