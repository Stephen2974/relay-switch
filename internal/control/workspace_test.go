package control

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Stephen2974/relay-switch/internal/testssh"
)

func (b *desktop) read(agentPath string) string {
	b.t.Helper()
	raw, err := os.ReadFile(filepath.Join(b.svc.home, agentPath))
	if err != nil {
		b.t.Fatal(err)
	}
	return string(raw)
}

func (b *desktop) localPlan(args object) object {
	b.t.Helper()
	args["serverId"] = b.svc.localID
	return b.call("preview", args, 200)
}

func (b *desktop) confirm(plan object) {
	b.t.Helper()
	b.call("switch", object{"previewId": plan["previewId"]}, 200)
}

func TestLocalSwitchCaptureUndoAndQuickReview(t *testing.T) {
	b := newDesktop(t)
	sid := b.svc.localID
	dir := filepath.Join(b.svc.home, ".codex")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	original := "# user note\r\nmodel = \"local-model\"\r\n[mcp_servers.example]\r\ncommand = \"fixture-value\"\r\n"
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), []byte(`{"access_token":"fixture-value-only"}`), 0600); err != nil {
		t.Fatal(err)
	}
	seen := b.call("inspect", object{"serverId": sid}, 200)
	if !strings.Contains(fmt.Sprint(seen), "local-model") || strings.Contains(fmt.Sprint(seen), "fixture-") {
		t.Fatal("summary mismatch")
	}
	b.login()
	b.call("servers/delete", object{"id": sid}, 409)
	b.call("servers/check", object{"id": sid}, 404)
	res := b.call("profiles/capture", object{"serverId": sid, "name": "initial", "agent": "codex"}, 200)
	copy := b.call("profiles/read", object{"id": res["id"]}, 200)
	if copy["config"] != original || copy["authConfig"] != "" {
		t.Fatal("implicit login capture")
	}
	res = b.call("profiles/capture", object{"serverId": sid, "name": "including login", "agent": "codex", "includeAuth": true}, 200)
	if b.call("profiles/read", object{"id": res["id"]}, 200)["authConfig"] == "" {
		t.Fatal("explicit login selection lost")
	}
	upstream := b.save("providers", object{"name": "test", "protocol": "openai", "baseUrl": "https://example.org", "apiKey": "fixture-secret"})
	first := b.save("profiles", object{"name": "first", "agent": "codex", "mode": "direct", "providerId": upstream, "model": "model-a", "effort": "high"})
	second := b.save("profiles", object{"name": "second", "agent": "codex", "mode": "direct", "providerId": upstream, "model": "model-b"})
	for i, id := range []string{first, second, first} {
		review := b.localPlan(object{"profileId": id})
		if review["quickSafe"] != (i == 2) {
			t.Fatal("wrong review decision", i)
		}
		b.confirm(review)
	}
	current := b.read(".codex/config.toml")
	if !strings.Contains(current, "model-a") || !strings.Contains(current, "fixture-value") || !strings.Contains(current, "# user note") || !strings.Contains(current, "high") {
		t.Fatal("managed fields or untouched settings lost")
	}
	if !strings.Contains(b.read(".codex/auth.json"), "fixture-value-only") {
		t.Fatal("login overwritten")
	}
	b.save("profiles", object{"id": second, "name": "second", "agent": "codex", "mode": "direct", "providerId": upstream, "model": "model-c"})
	if b.localPlan(object{"profileId": second})["quickSafe"] != false {
		t.Fatal("new revision must require review")
	}
	if err := os.WriteFile(path, []byte(current+"\n# third party"), 0600); err != nil {
		t.Fatal(err)
	}
	b.call("inspect", object{"serverId": sid}, 200)
	if !b.svc.summaries["codex"].Modified {
		t.Fatal("failed to detect drift")
	}
	b.call("rollback", object{"id": b.svc.data.History[0].ID}, 409)
	if err := os.WriteFile(path, []byte(current), 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		b.call("rollback", object{"id": b.svc.data.server(sid).Bindings["codex"].DeploymentID}, 200)
	}
	if b.read(".codex/config.toml") != original {
		t.Fatal("exact backup lost")
	}
}

func TestPresetTransactionAndNoStalePreview(t *testing.T) {
	b := newDesktop(t)
	b.login()
	pid := b.save("providers", object{"name": "Mock", "protocol": "chat", "baseUrl": "http://127.0.0.1:17643/v1", "apiKey": "test-only"})
	quick := object{"agent": "codex", "providerId": pid, "model": "test-model", "gateway": true}
	plan := b.localPlan(object{"quick": quick})
	if plan["created"] != true || plan["createdRoute"] != true || len(b.svc.data.Profiles) != 0 || len(b.svc.data.Routes) != 0 {
		t.Fatal("draft became visible")
	}
	b.confirm(plan)
	if len(b.svc.config.Load().Keys) != 1 || !strings.Contains(b.read(".codex/config.toml"), "127.0.0.1:17431") || b.svc.tunnels.Status(b.svc.localID) != "off" {
		t.Fatal("local gateway or unexpected tunnel")
	}
	b.call("profiles/capture", object{"name": "stale token", "serverId": b.svc.localID, "agent": "codex"}, 400)
	plan = b.localPlan(object{"quick": quick})
	if plan["created"] != false || plan["createdRoute"] != false {
		t.Fatal("duplicate route or profile")
	}
	c := b.save("profiles", object{"name": "work", "mode": "custom", "agent": "claude", "config": `{"model":"quick"}`})
	g := b.save("profiles", object{"name": "work", "mode": "custom", "agent": "gemini", "config": "GEMINI_MODEL=dev\n", "authConfig": `{"model":{"name":"dev"}}`})
	b.call("switch", object{"previewId": plan["previewId"]}, 409)
	set := b.save("presets", object{"name": "work", "picks": object{"claude": c, "gemini": g}})
	b.call("profiles/delete", object{"id": c}, 409)
	batch := b.localPlan(object{"presetId": set})
	if len(batch["files"].([]any)) != 3 {
		t.Fatal("missing files")
	}
	b.confirm(batch)
	if !strings.Contains(b.read(".claude/settings.json"), "quick") || !strings.Contains(b.read(".gemini/settings.json"), "dev") {
		t.Fatal("not applied")
	}
	id := b.svc.data.History[0].ID
	if b.svc.data.History[0].BatchID == "" || b.svc.data.History[0].BatchID != b.svc.data.History[1].BatchID {
		t.Fatal("split history")
	}
	b.call("rollback", object{"id": id, "all": true}, 200)
	for _, p := range []string{".claude/settings.json", ".gemini/.env", ".gemini/settings.json"} {
		if _, err := os.Stat(filepath.Join(b.svc.home, p)); !os.IsNotExist(err) {
			t.Fatal("failed to restore", p)
		}
	}
	if len(b.svc.config.Load().Keys) != 1 {
		t.Fatal("unrelated binding removed")
	}
	b.svc.SetGatewayAvailable(false)
	b.call("preview", object{"serverId": b.svc.localID, "quick": quick}, 409)
	b.svc.SetGatewayAvailable(true)
}

func TestWorkspaceBoundaries(t *testing.T) {
	b := newDesktop(t)
	b.login()
	f := testssh.New(t)
	id := b.host(f)
	p := b.save("profiles", object{"name": "docs", "mode": "custom", "agent": "claude", "config": `{"model":"ok"}`})
	args := object{"serverId": id, "profileId": p}
	b.call("preview", object{"serverId": b.svc.localID, "profileId": p}, 409)
	b.call("servers/delete", object{"id": id}, 409)
	plan := b.call("preview", args, 200)
	b.svc.ssh.Close()
	b.call("switch", object{"previewId": plan["previewId"]}, 409)
	live := b.call("state", nil, 200)["workspace"].(object)
	if live["local"] != false || live["online"] != false || live["id"] != id {
		t.Fatal("lost remote context")
	}
	if _, err := os.Stat(filepath.Join(b.svc.home, ".claude/settings.json")); !os.IsNotExist(err) {
		t.Fatal("wrote to local home instead of offline host")
	}
	b.call("workspaces/local", object{}, 200)
	b.call("preview", args, 409)
	b.confirm(b.localPlan(object{"profileId": p}))
	b.call("lock", object{}, 200)
	other := New(filepath.Dir(b.svc.path), t.TempDir(), 17431)
	t.Cleanup(other.Close)
	alt := &desktop{t: t, svc: other}
	alt.login()
	if len(alt.call("state", nil, 200)["history"].([]any)) != 0 {
		t.Fatal("foreign local backup offered")
	}
	alt.call("rollback", object{"id": other.data.History[0].ID}, 409)
}
