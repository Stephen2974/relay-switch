package profiles

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestInspectMissingAndMalformedFiles(t *testing.T) {
	for agent := range Paths {
		if got := Inspect(agent, nil); got != (Summary{}) {
			t.Fatalf("%s absent: %+v", agent, got)
		}
		for _, path := range PathsFor(Profile{Agent: agent, Mode: "gateway"}) {
			bad := map[string]*string{path: ptr("invalid ! syntax")}
			if got := Inspect(agent, bad); got != (Summary{Exists: true}) {
				t.Errorf("%s malformed: %+v", path, got)
			}
		}
	}
	if got := Inspect("unknown", nil); got != (Summary{}) {
		t.Fatal(got)
	}
	paths := Paths["gemini"]
	if got := Inspect("gemini", map[string]*string{
		paths[0]: ptr("GEMINI_MODEL=gemini-2.5-pro"), paths[1]: ptr(`{"duplicate":1,"duplicate":2}`),
	}); got != (Summary{Exists: true}) {
		t.Fatalf("partial result from malformed settings: %+v", got)
	}
}

func TestMalformedSectionsCannotBeOverwritten(t *testing.T) {
	for _, tc := range []struct {
		agent string
		index int
		raw   string
	}{
		{"codex", 0, `model_providers = "unexpected"`},
		{"claude", 0, `{"env":[]}`},
		{"gemini", 1, `{"security":true}`},
		{"gemini", 1, `{"security":{"auth":["login"]}}`},
		{"gemini", 1, `{"model":"unexpected"}`},
		{"opencode", 0, `{"providers":false}`},
		{"opencode", 0, `{"provider":null}`},
	} {
		files := map[string]*string{Paths[tc.agent][tc.index]: &tc.raw}
		if got := Inspect(tc.agent, files); got != (Summary{Exists: true}) {
			t.Errorf("%s structural error not reported: %+v", tc.agent, got)
		}
		if _, err := Render(Profile{Agent: tc.agent, Mode: "direct"}, files, upstream, modelID, credential); err == nil {
			t.Errorf("would overwrite a malformed %s section", tc.agent)
		}
	}
}

func TestCodexIndependentOfLogin(t *testing.T) {
	path, auth := Paths["codex"][0], Paths["codex"][1]
	for _, login := range []*string{nil, ptr("invalid"), ptr(`{"account":"hidden"}`), ptr(strings.Repeat("x", MaxFile+1))} {
		files := map[string]*string{auth: login}
		if got := Inspect("codex", files); got != (Summary{}) {
			t.Fatal("auth.json is not a model configuration")
		}
		files[path] = ptr(`model = "gpt-5.4"
model_provider = "openai"
model_reasoning_effort = "xhigh"
[model_providers.openai]
name = "hidden account"
base_url = "https://hidden.example.com/secret?token=hidden"
[mcp_servers.local]
command = "hidden-cmd"
[hooks]
Stop = [{hooks = [{command = "on-stop", type = "command"}]}]
`)
		want := Summary{Exists: true, Valid: true, Model: "gpt-5.4", Provider: "openai", Effort: "xhigh"}
		if got := Inspect("codex", files); got != want {
			t.Fatalf("unexpected metadata: %+v", got)
		}
		for _, mode := range []string{"direct", "gateway"} {
			result := deploy(t, Profile{Agent: "codex", Mode: mode}, files, gateway)
			if len(result) != 1 || result[path] == nil || files[auth] != login {
				t.Fatal("automatic mode touched the login file")
			}
			if got := Inspect("codex", result); got.Effort != "xhigh" || got.Provider != "relay" {
				t.Errorf("lost settings: %+v", got)
			}
			for _, text := range []string{"hidden-cmd", "on-stop", "hidden account"} {
				if !strings.Contains(*result[path], text) {
					t.Errorf("unrelated %s removed", text)
				}
			}
		}
	}
}

func TestCodexEffort(t *testing.T) {
	path := Paths["codex"][0]
	for _, mode := range []string{"direct", "gateway"} {
		for _, effort := range []string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"} {
			p := Profile{Agent: "codex", Mode: mode, Effort: effort, Config: `model_reasoning_effort = 'low'`}
			files := map[string]*string{path: ptr("model_reasoning_effort = 'medium' # preserve\r\n")}
			result := deploy(t, p, files, gateway)
			if !strings.Contains(*result[path], "# preserve\r\n") || Inspect("codex", result).Effort != effort {
				t.Errorf("failed %s effort %s", mode, effort)
			}
		}
		p := Profile{Agent: "codex", Mode: mode}
		if strings.Contains(*deploy(t, p, nil, gateway)[path], "model_reasoning_effort") {
			t.Fatal("wrote unspecified effort")
		}
	}
}

func TestClaudePartialTiersAndPreservedSettings(t *testing.T) {
	path := Paths["claude"][0]
	p := Profile{Agent: "claude", Mode: "direct", Haiku: "claude-haiku-4-5", Opus: "vendor/claude-opus-4-6[1m]"}
	old := map[string]*string{path: ptr(`{
		"hooks":{"Stop":[{"hooks":[{"type":"command","command":"preserved"}]}]},
		"mcpServers":{"personal":{"command":"internal"}},
		"permissions":{"ask":["Bash(*)"]},
		"env":{"ANTHROPIC_DEFAULT_SONNET_MODEL":"old","EXISTING":"preserved"}
	}`)}
	result := deploy(t, p, old, "https://api.anthropic.com/v1")
	want := Summary{Exists: true, Valid: true, Provider: "anthropic", Model: modelID,
		Haiku: p.Haiku, Sonnet: modelID, Opus: p.Opus}
	if got := Inspect("claude", result); got != want {
		t.Fatalf("partial tier defaults: %+v", got)
	}
	before, after := jsonDoc(t, old[path]), jsonDoc(t, result[path])
	for _, k := range []string{"hooks", "permissions", "mcpServers"} {
		if !reflect.DeepEqual(before[k], after[k]) {
			t.Errorf("lost %s", k)
		}
	}
	p.Sonnet = "claude-sonnet-4-5@20250929"
	want.Sonnet = p.Sonnet
	if got := Inspect("claude", deploy(t, p, result, "https://api.anthropic.com")); got != want {
		t.Fatal(got)
	}
}

func TestManagedOptionValidation(t *testing.T) {
	for _, p := range []Profile{
		{Agent: "codex", Mode: "direct", Effort: "turbo"},
		{Agent: "codex", Mode: "gateway", Effort: "HIGH"},
		{Agent: "codex", Mode: "custom", Config: "a=1", Effort: "high"},
		{Agent: "gemini", Mode: "gateway", Effort: "high"},
		{Agent: "claude", Mode: "direct", Effort: "medium"},
		{Agent: "opencode", Mode: "direct", Haiku: "haiku"},
		{Agent: "claude", Mode: "custom", Config: "{}", Sonnet: "sonnet"},
		{Agent: "claude", Mode: "gateway", Opus: "opus"},
		{Agent: "claude", Mode: "direct", Haiku: "contains a space"},
		{Agent: "claude", Mode: "direct", Sonnet: "x\n"},
		{Agent: "claude", Mode: "direct", Opus: "https://api.example.com"},
		{Agent: "claude", Mode: "direct", Haiku: strings.Repeat("a-", 101)},
	} {
		if Validate(p) == nil {
			t.Errorf("invalid option accepted: %+v", p)
		}
		if _, err := Render(p, nil, gateway, modelID, credential); err == nil {
			t.Error("invalid option reached Render")
		}
	}
}

func TestInspectRelayAndExistingModels(t *testing.T) {
	for agent := range Paths {
		files, err := Render(Profile{Agent: agent, Mode: "gateway"}, nil, gateway, modelID, "rly-fake")
		if err != nil {
			t.Fatal(err)
		}
		want := Summary{Exists: true, Valid: true, Provider: "relay", Model: modelID}
		if agent == "claude" {
			want.Haiku, want.Sonnet, want.Opus = modelID, modelID, modelID
		}
		if got := Inspect(agent, files); got != want {
			t.Errorf("%s gateway summary: %+v", agent, got)
		}
	}
	for _, tc := range []struct {
		agent, first, second, model, provider string
	}{
		{"codex", `model = "gpt-5.4"`, "", "gpt-5.4", ""},
		{"codex", `model_provider = "third_party"`, "", "", "third_party"},
		{"claude", `{"model":"opusplan"}`, "", "opusplan", ""},
		{"claude", `{"model":"opus","env":{"ANTHROPIC_MODEL":"sonnet","CLAUDE_CODE_USE_VERTEX":"1"}}`, "", "sonnet", "vertex"},
		{"claude", `{"env":{"ANTHROPIC_DEFAULT_MODEL":"haiku","ANTHROPIC_BASE_URL":"https://api.anthropic.com/v1?key=hidden"}}`, "", "haiku", "anthropic"},
		{"claude", `{"env":{"ANTHROPIC_BASE_URL":"http://[::1]:11434"}}`, "", "", "local"},
		{"claude", `{"env":{"ANTHROPIC_BASE_URL":"https://hidden-api.host.org/account?token=hidden"}}`, "", "", "custom"},
		{"claude", `{"env":{"ANTHROPIC_BASE_URL":"https://owner:password@api.anthropic.com"}}`, "", "", ""},
		{"opencode", `{"model":"relay/openai/gpt-5.4"}`, "", "openai/gpt-5.4", "relay"},
		{"opencode", `{"model":"ollama/qwen3:8b"}`, "", "qwen3:8b", "ollama"},
		{"opencode", `{"model":"standalone"}`, "", "standalone", ""},
		{"gemini", "", `{"model":{"name":"gemini-2.5-pro"}}`, "gemini-2.5-pro", ""},
		{"gemini", "GEMINI_MODEL=gemini-2.5-flash\nGOOGLE_GEMINI_BASE_URL=https://generativelanguage.googleapis.com",
			`{"model":{"name":"other"}}`, "gemini-2.5-flash", "gemini"},
	} {
		files := map[string]*string{}
		if tc.first != "" {
			files[Paths[tc.agent][0]] = &tc.first
		}
		if tc.second != "" {
			files[Paths[tc.agent][1]] = &tc.second
		}
		want := Summary{Exists: true, Valid: true, Model: tc.model, Provider: tc.provider}
		if got := Inspect(tc.agent, files); got != want {
			t.Errorf("unexpected summary for %s: got %+v, want %+v", tc.agent, got, want)
		}
	}
}

func TestInspectSuppressesSensitiveData(t *testing.T) {
	for _, value := range []string{
		"sk-ant-test", "sk-proj-anything", "vendor/rly-leak", "ghp_abcd", "AIza-example", "hf_example",
		"eyJheader.payload.signature", "AKIAEXAMPLE", "user@example.org", "user:password", "arn:aws:bedrock:x",
		"secret", "my-api-key", "credential-keep-private", "tenant-123456789012", "abcd1234-abcd-1234-abcd-123456789abc",
		"$" + "{API_KEY}", "https://example.org/account?token=abc", "abc#token", "x%40example.org", "../config",
		"abc def", "line\nbreak", "bearer-abc", "0123456789abcdef0123456789abcdef", "provider//x",
	} {
		for _, agent := range []string{"claude", "opencode"} {
			cfg := object{"model": value, "env": object{"ANTHROPIC_MODEL": value, "ANTHROPIC_DEFAULT_SONNET_MODEL": value}}
			raw, _ := formatJSON(cfg)
			files := map[string]*string{Paths[agent][0]: raw}
			if got := Inspect(agent, files); got != (Summary{Exists: true, Valid: true}) {
				t.Errorf("identifier leaked %q in %s", value, agent)
			}
		}
	}
	files := map[string]*string{Paths["codex"][0]: ptr(`model_provider = "sk-test"
model = "plausible-model"
model_reasoning_effort = "confidential"
[model_providers.other]
experimental_bearer_token = "plausible-model"`)}
	if got := Inspect("codex", files); got != (Summary{Exists: true, Valid: true}) {
		t.Fatalf("unexpected sensitive data: %+v", got)
	}
	files = map[string]*string{Paths["gemini"][0]: ptr("GEMINI_API_KEY=plausible-model"),
		Paths["gemini"][1]: ptr(`{"model":{"name":"plausible-model"}}`)}
	if got := Inspect("gemini", files); got.Model != "" {
		t.Fatal("copied credential accepted as model")
	}
}

func TestSummaryAndOptionJSON(t *testing.T) {
	data, err := json.Marshal(Summary{})
	var summary object
	if err != nil || json.Unmarshal(data, &summary) != nil || !reflect.DeepEqual(summary, object{
		"model": "", "provider": "", "effort": "", "haiku": "", "sonnet": "", "opus": "", "exists": false, "valid": false,
	}) {
		t.Fatal("unexpected fields in summary")
	}
	data, _ = json.Marshal(Profile{Effort: "low", Haiku: "a", Sonnet: "b", Opus: "c"})
	var profile object
	if json.Unmarshal(data, &profile) != nil || profile["effort"] != "low" || profile["haiku"] != "a" ||
		profile["sonnet"] != "b" || profile["opus"] != "c" {
		t.Fatal("profile options did not round-trip")
	}
}

func TestPreviewSensitiveModelFields(t *testing.T) {
	raw := `{"model":"sk-proj-abc","model_provider":"me@example.org","model_reasoning_effort":"confidential",
	"selectedType":"gemini-api-key","env":{"ANTHROPIC_DEFAULT_SONNET_MODEL":"claude-sonnet-4-6[1m]"}}`
	doc := jsonDoc(t, PreviewText("settings.json", &raw))
	if doc["model"] != "••••" || doc["model_provider"] != "••••" || doc["model_reasoning_effort"] != "••••" ||
		doc["selectedType"] != "gemini-api-key" || lookup(doc, []string{"env", "ANTHROPIC_DEFAULT_SONNET_MODEL"}) != "claude-sonnet-4-6[1m]" {
		t.Fatal("incorrect preview redaction")
	}
}
