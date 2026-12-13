package control

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Stephen2974/relay-switch/internal/testssh"
)

func TestGeminiFirstModelRequiresFreshReview(t *testing.T) {
	b := newDesktop(t)
	b.login()
	provider := b.save("providers", object{"name": "Google", "protocol": "gemini", "baseUrl": "https://example.org", "apiKey": "example"})
	route := func(id, first, other string) string {
		return b.save("routes", object{"id": id, "name": "my-route", "strategy": "priority", "targets": []object{
			{"providerId": provider, "model": first}, {"providerId": provider, "model": other},
		}})
	}
	r := route("", "gemini-one", "gemini-two")
	p := b.save("profiles", object{"agent": "gemini", "name": "CLI", "mode": "gateway", "routeId": r})
	args := object{"profileId": p}
	b.confirm(b.localPlan(args))
	outdated := func() bool {
		return b.call("state", nil, 200)["workspace"].(object)["agents"].(object)["gemini"].(object)["outdated"].(bool)
	}
	route(r, "gemini-one", "gemini-three")
	if outdated() || b.localPlan(args)["quickSafe"] != true {
		t.Fatal("changing a failover model should not stale an unchanged file")
	}
	route(r, "gemini-two", "gemini-one")
	review := b.localPlan(args)
	if !outdated() || review["quickSafe"] != false {
		t.Fatal("new primary model requires review")
	}
	b.confirm(review)
	if outdated() || !strings.Contains(b.read(".gemini/settings.json"), "gemini-two") {
		t.Fatal("new primary model was not written")
	}
}

func TestSSHLoopbackWarningForSavedProfilesAndPresets(t *testing.T) {
	b := newDesktop(t)
	b.login()
	upstream := b.save("providers", object{"name": "Local", "protocol": "openai", "baseUrl": "http://127.0.0.1:8383/v1", "apiKey": "placeholder"})
	p := b.save("profiles", object{"name": "Direct", "agent": "codex", "mode": "direct", "providerId": upstream, "model": "local"})
	group := b.save("presets", object{"name": "Group", "picks": object{"codex": p}})
	if strings.Contains(fmt.Sprint(b.localPlan(object{"profileId": p})["warnings"]), "回环地址") {
		t.Fatal("unexpected remote warning on this computer")
	}
	f := testssh.New(t)
	sid := b.host(f)
	if got := b.svc.workspace()["endpoint"].(string); !strings.HasSuffix(got, fmt.Sprintf(":%d", f.Server.Port)) {
		t.Fatal("endpoint missing port")
	}
	for _, selection := range []object{{"profileId": p}, {"presetId": group}, {"quick": object{"agent": "codex", "providerId": upstream, "model": "local"}}} {
		selection["serverId"] = sid
		preview := b.call("preview", selection, 200)
		if preview["quickSafe"] != false || !strings.Contains(fmt.Sprint(preview["warnings"]), "回环地址指向远端") {
			t.Fatal("missing warning")
		}
	}
	for _, base := range []string{"http://[::1]:9500", "https://127.0.0.3", "https://Localhost./path"} {
		if !loopbackEndpoint(base) {
			t.Fatal("not recognized", base)
		}
	}
	if loopbackEndpoint("https://localhost.example.org") {
		t.Fatal("non-local domain flagged")
	}
}

func TestClaudeModelHintIsClientOnly(t *testing.T) {
	b := newDesktop(t)
	b.login()
	provider := b.save("providers", object{"name": "Claude", "baseUrl": "https://example.org", "apiKey": "example", "protocol": "anthropic"})
	model := "claude-sonnet-4-6[1m]"
	profile := b.save("profiles", object{"name": "Claude 1M", "mode": "direct", "agent": "claude", "providerId": provider, "model": model})
	quick := object{"agent": "claude", "providerId": provider, "model": model}
	if b.localPlan(object{"quick": quick})["created"] != false {
		t.Fatal("should reuse existing profile")
	}
	b.confirm(b.localPlan(object{"profileId": profile}))
	if !strings.Contains(b.read(".claude/settings.json"), model) || b.svc.summaries["claude"].Model != model {
		t.Fatal("model hint lost")
	}
	quick["gateway"] = true
	b.call("preview", object{"serverId": b.svc.localID, "quick": quick}, 400)
	for _, candidate := range []string{"[1m]", "example[1m][1m]", "example[1M]junk", "example[code]"} {
		if validAgentModel("claude", candidate) {
			t.Fatal("invalid hint accepted", candidate)
		}
	}
	if validAgentModel("codex", model) {
		t.Fatal("unsupported suffix outside Claude Code")
	}
}
