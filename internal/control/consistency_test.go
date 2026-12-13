package control

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Stephen2974/relay-switch/internal/testssh"
)

func TestPresetPreservesOlderAgentUndoChain(t *testing.T) {
	b := newDesktop(t)
	b.login()
	codex := func(name string) string {
		return b.save("profiles", object{"name": name, "agent": "codex", "mode": "custom", "config": fmt.Sprintf("model = %q", name)})
	}
	first, second := codex("initial"), codex("replacement")
	claude := b.save("profiles", object{"name": "test", "agent": "claude", "mode": "custom", "config": `{"model":"test"}`})
	b.confirm(b.localPlan(object{"profileId": first}))
	firstID := b.svc.data.History[0].ID
	// The original Codex deployment is kept only by its active binding.
	for range 50 {
		b.confirm(b.localPlan(object{"profileId": claude}))
	}
	if b.svc.data.history(firstID) == nil {
		t.Fatal("active deployment expired before the preset")
	}
	preset := b.save("presets", object{"name": "both", "picks": object{"claude": claude, "codex": second}})
	b.confirm(b.localPlan(object{"presetId": preset}))
	b.call("rollback", object{"id": b.svc.data.History[0].ID, "all": true}, 200)
	if b.svc.data.history(firstID) == nil {
		t.Fatal("preset pruned the second Agent's original deployment")
	}
	b.call("rollback", object{"id": firstID}, 200)
	if _, err := os.Stat(filepath.Join(b.svc.home, ".codex", "config.toml")); !os.IsNotExist(err) {
		t.Fatal("could not return to original absence")
	}
}

func reopenAtPort(b *desktop, port int) {
	b.t.Helper()
	b.call("lock", nil, 200)
	b.svc = New(filepath.Dir(b.svc.path), b.svc.home, port)
	b.t.Cleanup(b.svc.Close)
	b.login()
}

func managedCodex(b *desktop) (gateway, direct string) {
	b.t.Helper()
	pid := b.save("providers", object{"name": "provider", "protocol": "openai", "baseUrl": "https://example.org", "apiKey": "fixture-only"})
	quick := object{"providerId": pid, "agent": "codex", "model": "sample", "gateway": true}
	b.confirm(b.localPlan(object{"quick": quick}))
	gateway = b.svc.data.History[0].ProfileID
	direct = b.save("profiles", object{"name": "direct", "mode": "direct", "agent": "codex", "providerId": pid, "model": "sample"})
	return gateway, direct
}

func TestGatewayPortChangeRequiresReviewAndOriginalPortForRollback(t *testing.T) {
	b := newDesktop(t)
	b.login()
	gateway, direct := managedCodex(b)
	original := b.read(".codex/config.toml")
	reopenAtPort(b, 17432)
	state := b.call("state", nil, 200)["workspace"].(object)["agents"].(object)["codex"].(object)
	if state["outdated"] != true || state["portMismatch"] != true || len(b.svc.config.Load().Keys) != 0 {
		t.Fatal("old port not identified or old token still authorized")
	}
	b.call("profiles/capture", object{"name": "old credential", "serverId": b.svc.localID, "agent": "codex"}, 400)
	if b.localPlan(object{"profileId": gateway})["quickSafe"] != false {
		t.Fatal("new port implicitly approved")
	}
	b.confirm(b.localPlan(object{"profileId": direct}))
	current := b.read(".codex/config.toml")
	undo := object{"id": b.svc.data.History[0].ID}
	if b.call("state", nil, 200)["history"].([]any)[0].(object)["canRollback"] != false {
		t.Fatal("rollback to old port incorrectly offered")
	}
	b.call("rollback", undo, 409)
	if b.read(".codex/config.toml") != current || len(b.svc.config.Load().Keys) != 0 {
		t.Fatal("failed rollback changed active configuration")
	}
	reopenAtPort(b, 17431)
	b.call("rollback", undo, 200)
	if b.read(".codex/config.toml") != original || len(b.svc.config.Load().Keys) != 1 {
		t.Fatal("original gateway deployment not restored")
	}
}

func TestRecoveryCannotReinstallStaleLocalGatewayPort(t *testing.T) {
	b := newDesktop(t)
	b.login()
	_, direct := managedCodex(b)
	original := b.read(".codex/config.toml")
	plan := b.localPlan(object{"profileId": direct})
	e := b.svc.previews[plan["previewId"].(string)].changes[0]
	interrupted := b.svc.data.clone()
	interrupted.Pending = &e
	if err := b.svc.commit(interrupted); err != nil {
		t.Fatal(err)
	}
	if err := b.svc.write(t.Context(), e.ServerID, e.Before, e.After); err != nil {
		t.Fatal(err)
	}
	reopenAtPort(b, 17432)
	b.call("recover", nil, 409)
	if b.svc.data.Pending == nil || b.read(".codex/config.toml") == original {
		t.Fatal("stale gateway configuration restored")
	}
	reopenAtPort(b, 17431)
	b.call("recover", nil, 200)
	if b.svc.data.Pending != nil || b.read(".codex/config.toml") != original {
		t.Fatal("recovery with matching port failed")
	}
}

func TestGatewayListenerLossCancelsAndRestoresTunnels(t *testing.T) {
	b := newDesktop(t)
	b.login()
	host := testssh.New(t)
	sid := b.host(host)
	b.call("servers/tunnel", object{"id": sid, "enabled": true}, 200)
	if b.svc.tunnels.Status(sid) != "online" {
		t.Fatal("listener never started")
	}
	b.svc.SetGatewayAvailable(false)
	if b.svc.tunnels.Status(sid) != "off" || !b.svc.data.server(sid).Enabled || !b.svc.online() {
		t.Fatal("lost tunnel preference or management session, or listener still active")
	}
	b.call("servers/tunnel", object{"id": sid, "enabled": true}, 409)
	b.svc.SetGatewayAvailable(true)
	select {
	case <-b.svc.jobs[sid].done:
	case <-time.After(5 * time.Second):
		t.Fatal("tunnel restore timed out")
	}
	if b.svc.tunnels.Status(sid) != "online" {
		t.Fatal("listener not restored")
	}
	b.svc.SetGatewayAvailable(false)
	if len(b.svc.jobs) != 0 || b.svc.tunnels.Status(sid) != "off" {
		t.Fatal("tunnel jobs retained on listener loss")
	}
}

func TestDirectOverlaysWarnAboutUnmanagedSettings(t *testing.T) {
	b := newDesktop(t)
	b.login()
	pid := b.save("providers", object{"name": "provider", "protocol": "openai", "baseUrl": "https://example.org", "apiKey": "fixture-only"})
	id := b.save("profiles", object{"name": "settings", "mode": "direct", "agent": "codex", "providerId": pid, "model": "sample", "config": "[mcp_servers.demo]\ncommand = 'test'\n"})
	plan := b.localPlan(object{"profileId": id})
	if !strings.Contains(fmt.Sprint(plan["warnings"]), "钩子") || plan["quickSafe"] != false {
		t.Fatal("extra settings omitted from warnings")
	}
}
