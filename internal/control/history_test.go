package control

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Stephen2974/relay-switch/internal/testssh"
)

const codexConfig = ".codex/config.toml"
const codexAuth = ".codex/auth.json"

func trim(b *desktop, keep, removed, count int) {
	b.t.Helper()
	result := b.call("history/trim", object{"serverId": b.svc.activeID, "keep": keep}, 200)
	state := b.call("state", nil, 200)
	if result["ok"] != true || result["removed"] != float64(removed) || result["historyCount"] != float64(count) || state["historyCount"] != float64(count) {
		b.t.Fatalf("unexpected history count %v vs %v", result, state["historyCount"])
	}
	info, err := os.Stat(b.svc.path)
	if err != nil || state["vaultBytes"] != float64(info.Size()) {
		b.t.Fatal("incorrect vault size")
	}
}

func TestHistoryTrimDirectAndCustomAuth(t *testing.T) {
	b := newDesktop(t)
	b.login()
	provider := b.save("providers", object{"name": "test", "protocol": "openai", "baseUrl": "https://example.org", "apiKey": "dummy-direct"})
	direct := b.save("profiles", object{"name": "direct", "mode": "direct", "agent": "codex", "providerId": provider, "model": "sample"})
	custom := func(name string) string {
		return b.save("profiles", object{"name": name, "mode": "custom", "agent": "codex",
			"config": fmt.Sprintf("model = %q\n", name), "authConfig": fmt.Sprintf("{\"access_token\":%q}\r\n", name)})
	}
	a, c := custom("initial"), custom("later")
	b.confirm(b.localPlan(object{"profileId": a}))
	b.confirm(b.localPlan(object{"profileId": direct}))
	oldConfig, oldAuth := b.read(codexConfig), b.read(codexAuth)
	if !strings.Contains(oldConfig, "dummy-direct") || !strings.Contains(oldAuth, "initial") {
		t.Fatal("fixture did not contain direct settings and custom login")
	}
	b.confirm(b.localPlan(object{"profileId": c}))
	ref := b.svc.data.History[0].ID
	stale := b.localPlan(object{"profileId": a})
	size := b.call("state", nil, 200)["vaultBytes"].(float64)
	trim(b, 1, 2, 1)
	if b.svc.data.history(ref).Previous != nil || b.call("state", nil, 200)["vaultBytes"].(float64) >= size || !strings.Contains(b.read(codexAuth), "later") {
		t.Fatal("chain not shortened, vault did not shrink, or live files changed")
	}
	b.call("switch", object{"previewId": stale["previewId"]}, 409)
	b.call("profiles/delete", object{"id": direct}, 200)
	b.call("providers/delete", object{"id": provider}, 200)
	reopenAtPort(b, 17431)
	b.call("rollback", object{"id": ref}, 200)
	if b.read(codexConfig) != oldConfig || b.read(codexAuth) != oldAuth || len(b.svc.data.server(b.svc.localID).Bindings) != 0 {
		t.Fatal("trimmed restore lost original file contents or retained a stale binding")
	}
	// Reverted audit rows are not fresh restore points. A new deployment
	// after reaching the boundary starts a new independent undo chain.
	b.confirm(b.localPlan(object{"profileId": a}))
	trim(b, 1, 2, 1)
	b.call("rollback", object{"id": b.svc.data.History[0].ID}, 200)
	if b.read(codexConfig) != oldConfig || b.read(codexAuth) != oldAuth {
		t.Fatal("new chain did not keep the exact baseline")
	}
}

func TestHistoryTrimGatewayTerminalBinding(t *testing.T) {
	b := newDesktop(t)
	b.login()
	gateway, direct := managedCodex(b)
	gatewayText := b.read(codexConfig)
	key := b.svc.config.Load().Keys[0].Token
	firstID := b.svc.data.History[0].ID
	b.confirm(b.localPlan(object{"profileId": direct}))
	trim(b, 1, 1, 1)
	e := b.svc.data.History[0]
	if e.Previous != nil || e.RestoreGateway == nil || e.RestoreGateway.DeploymentID != "" || len(b.svc.config.Load().Keys) != 0 {
		t.Fatal("missing terminal binding or premature key activation")
	}
	b.call("profiles/delete", object{"id": gateway}, 409)
	b.call("rollback", object{"id": firstID}, 404)
	reopenAtPort(b, 17432)
	b.call("rollback", object{"id": e.ID}, 409)
	reopenAtPort(b, 17431)
	b.svc.SetGatewayAvailable(false)
	b.call("rollback", object{"id": e.ID}, 409)
	b.svc.SetGatewayAvailable(true)
	for i := range 2 {
		if i == 1 {
			b.confirm(b.localPlan(object{"profileId": direct}))
			trim(b, 1, 2, 1)
		}
		b.call("rollback", object{"id": b.svc.data.History[0].ID}, 200)
		keys := b.svc.config.Load().Keys
		if b.read(codexConfig) != gatewayText || len(keys) != 1 || keys[0].Token != key {
			t.Fatal("terminal gateway restoration lost or changed its credential")
		}
		state := b.call("state", nil, 200)
		if strings.Contains(fmt.Sprint(state), key) {
			t.Fatal("credential exposed")
		}
		for _, row := range state["history"].([]any) {
			if row.(object)["canRollback"] == true {
				t.Fatal("deleted deployment is still offered for rollback")
			}
		}
	}
}

func TestHistoryTrimIsScopedAndRestoresRemoteForward(t *testing.T) {
	host := testssh.New(t)
	b := newDesktop(t)
	b.login()
	gateway, direct := managedCodex(b)
	b.confirm(b.localPlan(object{"profileId": direct}))
	localConfig := b.read(codexConfig)
	localID := b.svc.data.History[0].ID
	sid := b.host(host)
	deploy := func(profile string) {
		b.confirm(b.call("preview", object{"serverId": sid, "profileId": profile}, 200))
	}
	deploy(gateway)
	remoteKey := b.svc.data.server(sid).Bindings["codex"].Key.Token
	deploy(direct)
	b.call("history/trim", object{"serverId": b.svc.localID, "keep": 1}, 409)
	trim(b, 1, 1, 1)
	edited := host.Server
	edited.ID = sid
	edited.TunnelPort = 1025
	b.call("servers/save", edited, 409)
	b.call("rollback", object{"id": b.svc.data.History[0].ID}, 200)
	raw, err := os.ReadFile(filepath.Join(host.Home, codexConfig))
	if err != nil || !strings.Contains(string(raw), remoteKey) || b.svc.tunnels.Status(sid) != "online" {
		t.Fatal("failed to restore remote gateway")
	}
	b.call("workspaces/local", nil, 200)
	if b.read(codexConfig) != localConfig || b.svc.data.history(localID) == nil || b.call("state", nil, 200)["historyCount"] != float64(2) {
		t.Fatal("remote cleanup touched local files or history")
	}
	trim(b, 1, 1, 1)
	if len(b.svc.data.History) != 3 || b.svc.data.server(sid).Bindings["codex"].Key.Token != remoteKey {
		t.Fatal("local cleanup touched remote state")
	}
}

func TestHistoryTrimOptionsAndSplitBatch(t *testing.T) {
	b := newDesktop(t)
	sid := b.svc.localID
	b.call("history/trim", object{"serverId": sid, "keep": 1}, 401)
	b.login()
	for _, keep := range []int{-1, 0, 2, 26} {
		b.call("history/trim", object{"serverId": sid, "keep": keep}, 422)
	}
	b.call("history/trim", object{"keep": 1}, 409)
	c := b.save("profiles", object{"agent": "claude", "mode": "custom", "name": "test", "config": `{"model":"fast"}`})
	d := b.save("profiles", object{"agent": "codex", "mode": "custom", "name": "test", "config": `model = "fast"`})
	preset := b.save("presets", object{"name": "pair", "picks": object{"claude": c, "codex": d}})
	b.confirm(b.localPlan(object{"presetId": preset}))
	claude := b.svc.data.server(sid).Bindings["claude"].DeploymentID
	for range 25 {
		b.confirm(b.localPlan(object{"profileId": d}))
	}
	for _, tc := range [][3]int{{25, 1, 26}, {10, 15, 11}, {5, 5, 6}, {1, 4, 2}, {1, 0, 2}} {
		trim(b, tc[0], tc[1], tc[2])
	}
	if e := b.svc.data.history(claude); e == nil || e.BatchID != "" {
		t.Fatal("incomplete preset still offers grouped rollback")
	}
	b.call("rollback", object{"id": claude}, 200)
	if _, err := os.Stat(filepath.Join(b.svc.home, ".claude", "settings.json")); !os.IsNotExist(err) {
		t.Fatal("other Agent backup was lost")
	}
}

func TestHistoryTrimRejectsUnverifiableGatewaySnapshot(t *testing.T) {
	b := newDesktop(t)
	b.login()
	_, direct := managedCodex(b)
	key := b.svc.config.Load().Keys[0].Token
	edited := strings.ReplaceAll(b.read(codexConfig), key, "rly-unrelated")
	if err := os.WriteFile(filepath.Join(b.svc.home, codexConfig), []byte(edited), 0600); err != nil {
		t.Fatal(err)
	}
	review := b.localPlan(object{"profileId": direct})
	if review["quickSafe"] != false || !strings.Contains(fmt.Sprint(review["warnings"]), "无法自动撤销") {
		t.Fatal("missing warning that the old credential cannot be restored")
	}
	b.confirm(review)
	before := b.svc.data
	b.call("history/trim", object{"serverId": b.svc.localID, "keep": 1}, 409)
	if b.call("state", nil, 200)["history"].([]any)[0].(object)["canRollback"] != false {
		t.Fatal("unsafe restore should not be offered")
	}
	b.call("rollback", object{"id": before.History[0].ID}, 409)
	if b.svc.data != before || b.svc.data.History[0].Previous == nil || len(b.svc.data.History) != 2 {
		t.Fatal("failed cleanup mutated live history")
	}
}
