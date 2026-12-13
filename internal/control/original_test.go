package control

import (
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Stephen2974/relay-switch/internal/gateway"
	"github.com/Stephen2974/relay-switch/internal/profiles"
	"github.com/Stephen2974/relay-switch/internal/remote"
)

// Construct real rendered snapshots in memory, including the files skipped
// by intermediate deployments. No Agent directory or network is accessed.
type originalTrace struct {
	*database
	srv   *server
	files map[string]*string
}

func newOriginalTrace(local bool) *originalTrace {
	d := empty()
	d.Servers = []server{{
		Server: remote.Server{ID: "workspace", Name: "old", TunnelPort: 28431},
		Local:  local, Bindings: map[string]binding{},
	}}
	d.Routes = []gateway.Route{{ID: "route", Name: "coding", Targets: []gateway.Target{{Model: "example"}}}}
	return &originalTrace{database: d, srv: &d.Servers[0], files: map[string]*string{}}
}

func (f *originalTrace) deploy(t *testing.T, agent, mode, custom, extra string) {
	t.Helper()
	p := profiles.Profile{ID: id(), Name: mode + "-name", Mode: mode, Agent: agent, Config: custom, AuthConfig: extra}
	b := binding{DeploymentID: id(), ProfileID: p.ID}
	base, model, token := "https://example.org/v1", "example", "direct-key"
	if mode == "gateway" {
		p.RouteID, token = "route", "rly-"+secret()
		b.Key = &gateway.Key{Token: token, RouteID: p.RouteID}
		port := f.srv.TunnelPort
		if f.srv.Local {
			port, b.LocalPort = 17431, 17431
		}
		base = "http://127.0.0.1:" + strconv.Itoa(port)
	}
	f.Profiles = append(f.Profiles, p)
	b.Revision = revision(f.database, p)
	e := event{
		eventInfo: eventInfo{ID: b.DeploymentID, BatchID: "preset", Action: "deploy", ServerID: f.srv.ID,
			ServerName: f.srv.Name, ProfileID: p.ID, ProfileName: p.Name, Agent: agent, Paths: profiles.PathsFor(p)},
		Before: map[string]*string{},
	}
	for _, name := range e.Paths {
		e.Before[name] = f.files[name]
	}
	after, err := profiles.Render(p, e.Before, base, model, token)
	if err != nil {
		t.Fatal(err)
	}
	e.After = after
	maps.Copy(f.files, after)
	if prev, ok := f.srv.Bindings[agent]; ok {
		e.Previous = &prev
	}
	f.srv.Bindings[agent] = b
	if err := f.record([]event{e}, now()); err != nil {
		t.Fatal(err)
	}
}

func originalCodex(t *testing.T) *originalTrace {
	t.Helper()
	f := newOriginalTrace(false)
	f.deploy(t, "codex", "custom", "model = 'one'\n", "{\"login\":1}\r\n")
	f.deploy(t, "codex", "direct", "", "")
	f.deploy(t, "codex", "custom", "model = 'two'\n", "{\"login\":2}\n")
	f.deploy(t, "codex", "gateway", "", "")
	return f
}

func TestOriginalFollowsLiveBindingsPerPath(t *testing.T) {
	f := originalCodex(t)
	initial := "\ufeff# original\r\nmodel = 'initial'\r\n"
	f.History[3].Before[codexConfig] = &initial
	slices.Reverse(f.History[1].Paths)
	// Unrelated history rows, even rows for the same Agent, do not
	// participate. Server and profile names can change after deployment.
	f.History = append(f.History, event{eventInfo: eventInfo{ID: id(), Agent: "codex", ServerID: f.srv.ID, Action: "rollback"}})
	f.srv.Name = "renamed"
	f.Profiles[3].Name = "updated"
	f.Profiles[3].Mode = "direct"
	old, _ := json.Marshal(f.database)
	got, count, err := f.original(f.srv, "codex")
	if err != nil || count != 4 {
		t.Fatalf("restore count %d, err %v", count, err)
	}
	if got.ID == "" || f.history(got.ID) != nil || got.Agent != "codex" || got.ServerID != f.srv.ID ||
		got.ServerName != "renamed" || got.ProfileID != f.Profiles[3].ID || got.ProfileName != "gateway-name" ||
		got.Action != "restore" || got.BatchID != "" || got.Time != "" || got.restoreBinding() != nil || got.Truncated {
		t.Fatal("incorrect restore identity or carried deployment state")
	}
	want := map[string]*string{codexConfig: &initial, codexAuth: nil}
	if !slices.Equal(got.Paths, profiles.Paths["codex"]) || !maps.EqualFunc(got.Before, f.files, sameText) ||
		!maps.EqualFunc(got.After, want, sameText) {
		t.Fatal("restore did not preserve presence, ordering or exact file contents")
	}
	got.Before[codexConfig] = nil
	got.After[codexAuth] = &initial
	got.Paths[0] = "other"
	again, _, err := f.original(f.srv, "codex")
	current, _ := json.Marshal(f.database)
	if err != nil || got.ID == again.ID || string(old) != string(current) || again.Paths[0] != codexConfig {
		t.Fatal("restore plans shared mutable containers, reused IDs or mutated history")
	}
}

func TestOriginalSkipsUntouchedLoginAndDistinguishesEmptyFromAbsent(t *testing.T) {
	f := newOriginalTrace(true)
	empty, auth := "", "untouched"
	f.files[codexConfig], f.files[codexAuth] = &empty, &auth
	f.deploy(t, "codex", "direct", "", "")
	f.deploy(t, "codex", "gateway", "", "")
	got, count, err := f.original(f.srv, "codex")
	if err != nil || count != 2 || !slices.Equal(got.Paths, []string{codexConfig}) ||
		len(got.Before) != 1 || len(got.After) != 1 || !sameText(got.After[codexConfig], &empty) {
		t.Fatalf("unexpected login access or lost empty file: %v", err)
	}
}

func TestOriginalRejectsMalformedChain(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*originalTrace)
		want   string
	}{
		{"no binding", func(f *originalTrace) { delete(f.srv.Bindings, "codex") }, "没有生效"},
		{"cycle", func(f *originalTrace) { b := f.srv.Bindings["codex"]; f.History[3].Previous = &b }, "循环"},
		{"missing event", func(f *originalTrace) { f.History = f.History[:3] }, "缺失"},
		{"duplicate ID", func(f *originalTrace) { f.History = append(f.History, f.History[2]) }, "重复"},
		{"wrong action", func(f *originalTrace) { f.History[1].Action = "rollback" }, "不匹配"},
		{"wrong workspace", func(f *originalTrace) { f.History[3].ServerID = "other" }, "不匹配"},
		{"wrong Agent", func(f *originalTrace) { f.History[3].Agent = "claude" }, "不匹配"},
		{"wrong profile", func(f *originalTrace) { f.History[1].Previous.ProfileID = f.Profiles[0].ID }, "不匹配"},
		{"missing profile", func(f *originalTrace) { f.Profiles = f.Profiles[1:] }, "配置缺失"},
		{"wrong profile Agent", func(f *originalTrace) { f.Profiles[0].Agent = "claude" }, "其他 Agent"},
		{"trim terminal", func(f *originalTrace) { f.History[3].RestoreGateway = &binding{} }, "清理"},
		{"empty previous", func(f *originalTrace) { f.History[3].Previous = &binding{} }, "清理"},
		{"duplicate path", func(f *originalTrace) { f.History[1].Paths[1] = codexConfig }, "重复路径"},
		{"foreign path", func(f *originalTrace) { f.History[1].Paths[1] = ".gemini/.env" }, "不属于"},
		{"missing primary", func(f *originalTrace) { f.History[1].Paths = []string{codexAuth} }, "主配置"},
		{"missing auth backup", func(f *originalTrace) { delete(f.History[1].Before, codexAuth) }, "清单"},
		{"missing auth write", func(f *originalTrace) { f.History[1].After[codexAuth] = nil }, codexAuth},
		{"missing gateway key", func(f *originalTrace) { b := f.srv.Bindings["codex"]; b.Key = nil; f.srv.Bindings["codex"] = b }, "网关"},
		{"absent gateway route", func(f *originalTrace) { f.Routes = nil }, "网关"},
		{"wrong gateway route", func(f *originalTrace) { f.srv.Bindings["codex"].Key.RouteID = "wrong" }, "网关"},
		{"wrong remote port", func(f *originalTrace) { f.srv.TunnelPort++ }, "端口"},
		{"missing auth file", func(f *originalTrace) {
			e := &f.History[1]
			e.Paths = e.Paths[:1]
			delete(e.Before, codexAuth)
			delete(e.After, codexAuth)
		}, "不匹配"},
		{"auth edit across gap", func(f *originalTrace) {
			edited := "private-token"
			f.History[1].Before[codexAuth] = &edited
		}, codexAuth},
		{"outside deletion", func(f *originalTrace) { f.History[2].Before[codexConfig] = nil }, codexConfig},
		{"invalid original", func(f *originalTrace) {
			text := "private-token\x00"
			f.History[3].Before[codexAuth] = &text
		}, codexAuth},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := originalCodex(t)
			tc.change(f)
			got, count, err := f.original(f.srv, "codex")
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private-token") ||
				got.ID != "" || got.Before != nil || got.After != nil || count != 0 {
				t.Fatalf("expected safe rejection containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestOriginalGatewayUsesCredentialFields(t *testing.T) {
	for _, agent := range []string{"codex", "claude", "gemini", "opencode"} {
		t.Run(agent, func(t *testing.T) {
			for _, local := range []bool{true, false} {
				f := newOriginalTrace(local)
				primary := profiles.Paths[agent][0]
				if agent == "opencode" && local {
					native := `{"providers":{}}`
					f.files[primary] = &native
				}
				f.deploy(t, agent, "gateway", "", "")
				f.deploy(t, agent, "direct", "", "")
				if _, count, err := f.original(f.srv, agent); err != nil || count != 2 {
					t.Fatalf("valid history: %v", err)
				}
				// Preserve byte continuity while changing the credential in
				// both snapshots. Merely checking for a prefix would miss this.
				token := f.History[0].Previous.Key.Token
				changed := strings.ReplaceAll(*f.History[1].After[primary], token, token+"changed")
				f.History[1].After[primary], f.History[0].Before[primary] = &changed, &changed
				if _, _, err := f.original(f.srv, agent); err == nil || !strings.Contains(err.Error(), "网关") || strings.Contains(err.Error(), token) {
					t.Fatalf("bad credential handling: %v", err)
				}
			}
		})
	}
}

func TestOriginalTrimBoundaryRemainsVisibleAfterMoreDeployments(t *testing.T) {
	for _, mode := range []string{"direct", "gateway"} {
		t.Run(mode, func(t *testing.T) {
			f := newOriginalTrace(true)
			f.deploy(t, "codex", mode, "", "")
			if _, err := f.trim(f.srv, 1); err != nil || f.History[0].Truncated {
				t.Fatal("keeping an intact chain marked it as truncated")
			}
			f.deploy(t, "codex", "direct", "", "")
			if _, err := f.trim(f.srv, 1); err != nil || len(f.History) != 1 || !f.History[0].Truncated ||
				f.History[0].Previous != nil || (f.History[0].RestoreGateway != nil) != (mode == "gateway") {
				t.Fatalf("incorrect trim boundary: %v", err)
			}
			f.deploy(t, "codex", "direct", "", "")
			if _, _, err := f.original(f.srv, "codex"); err != originalTrimmed {
				t.Fatal("a later deployment lost the trim boundary")
			}
		})
	}
}
