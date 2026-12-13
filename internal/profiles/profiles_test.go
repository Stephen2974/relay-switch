package profiles

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

const (
	credential = "credential-keep-private"
	modelID    = "my-model"
	gateway    = "http://127.0.0.1:17431"
	upstream   = "https://models.example.org"
)

func ptr(s string) *string { return &s }

func deploy(t *testing.T, p Profile, old map[string]*string, base string) map[string]*string {
	t.Helper()
	if err := Validate(p); err != nil {
		t.Fatal(err)
	}
	result, err := Render(p, old, base, modelID, credential)
	if err != nil {
		t.Fatal(err)
	}
	if len(result) != len(PathsFor(p)) {
		t.Fatal("unexpected file count")
	}
	twice, err := Render(p, result, base, modelID, credential)
	if err != nil || !reflect.DeepEqual(result, twice) {
		t.Fatalf("idempotency failure: %v", err)
	}
	for _, path := range PathsFor(p) {
		if result[path] == nil || strings.Contains(*PreviewText(path, result[path]), credential) {
			t.Fatalf("missing file or leaked credential: %s", path)
		}
	}
	return result
}

func TestCustomExactBytes(t *testing.T) {
	for _, tc := range []struct{ agent, config, auth string }{
		{"codex", "# partial file\r\nmodel = \"special\"\r\n", ""},
		{"codex", "model = \"special\"\n", `{"OPENAI_API_KEY":"credential-keep-private"}`},
		{"claude", "\ufeff{\"env\":{\"FOO\":\"custom\"}}\n", ""},
		{"opencode", "{\"model\":\"custom/v1\"}\n", ""},
		{"gemini", "GEMINI_API_KEY=\"credential-keep-private\"\r\n", ""},
		{"gemini", "PROMPT='a b'\n", `{"model":{"name":"custom"}}`},
	} {
		p := Profile{Agent: tc.agent, Mode: "custom", Config: tc.config, AuthConfig: tc.auth}
		paths := Paths[p.Agent]
		want := map[string]*string{paths[0]: &tc.config}
		if tc.auth != "" {
			want[paths[1]] = &tc.auth
		}
		old := map[string]*string{}
		for k := range want {
			old[k] = ptr("bad old config")
		}
		if !reflect.DeepEqual(deploy(t, p, old, gateway), want) {
			t.Fatalf("did not preserve %s", p.Agent)
		}
	}
}

func TestCodexPreservesCommentsAndUnrelatedKeys(t *testing.T) {
	path := Paths["codex"][0]
	for mode, base := range map[string]string{"direct": upstream, "gateway": gateway} {
		p := Profile{Agent: "codex", Mode: mode, Config: `model_reasoning_effort = "high"
[mcp_servers.extra]
command = "example"
`}
		old := `# keep this
model = "old" # model note
[projects."/home/work"]
trust_level = "trusted"
[model_providers.old]
name = "Existing" # stay put
[model_providers.relay]
env_key = "STALE"
`
		result := *deploy(t, p, map[string]*string{path: &old}, base)[path]
		for _, keep := range []string{"# keep this", "# model note", `name = "Existing" # stay put`} {
			if !strings.Contains(result, keep) {
				t.Errorf("missing %s in %s", keep, result)
			}
		}
		var doc object
		if err := toml.Unmarshal([]byte(result), &doc); err != nil {
			t.Fatal(err)
		}
		if doc["model"] != modelID || doc["model_provider"] != "relay" || doc["model_reasoning_effort"] != "high" ||
			lookup(doc, []string{"projects", "/home/work", "trust_level"}) != "trusted" ||
			lookup(doc, []string{"mcp_servers", "extra", "command"}) != "example" ||
			lookup(doc, []string{"model_providers", "old", "name"}) != "Existing" {
			t.Fatal("lost settings")
		}
		want := object{"name": "Relay", "base_url": base + "/v1", "wire_api": "responses", "experimental_bearer_token": credential}
		if !reflect.DeepEqual(lookup(doc, []string{"model_providers", "relay"}), want) {
			t.Fatal("incorrect relay fields")
		}
	}
}

func TestCodexTableShapes(t *testing.T) {
	for _, src := range []string{
		"# keep this", "model = 'old' # user config", "[model_providers]", "[model_providers.relay]",
		"[model_providers.old]\r\nname = 'existing'\r\n",
		"model_providers = { old = { name = 'unrelated' }, relay = { stale = 1 } }\n",
		"model_providers.relay = { stale = true }\n[unrelated]\nflag = true\n",
		"[[users]]\nname='A'\n[[users]]\nname='B'\n",
		"model_providers.relay.env_key = 'STALE'\n[model_providers.old]\nname='existing'\n",
		"[model_providers.relay.headers]\nold='stale'\n",
		"model=\"\"\"old\n[model_providers.fake]\n\"\"\"\n",
		"[model_providers]\nrelay = { old = true }\n",
	} {
		t.Run(src, func(t *testing.T) {
			path := Paths["codex"][0]
			p := Profile{Agent: "codex", Mode: "direct"}
			got := deploy(t, p, map[string]*string{path: &src}, upstream)
			if strings.Contains(*got[path], "STALE") {
				t.Error("stale key")
			}
			if _, err := Render(p, got, gateway, "other", "second"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func jsonDoc(t *testing.T, raw *string) object {
	t.Helper()
	var doc object
	if err := json.Unmarshal([]byte(*raw), &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestClaudeCredentialsAndTiers(t *testing.T) {
	path := Paths["claude"][0]
	for mode, k := range map[string]string{"direct": "ANTHROPIC_API_KEY", "gateway": "ANTHROPIC_AUTH_TOKEN"} {
		p := Profile{Agent: "claude", Mode: mode, Config: `{"env":{"OVERLAY":"ok"}}`}
		old := `{"apiKeyHelper":"stale","permissions":{"deny":["Bash(*)"]},"env":{"ANTHROPIC_AUTH_TOKEN":"stale",
        "ANTHROPIC_API_KEY":"stale","CLAUDE_CODE_OAUTH_TOKEN":"stale","CLAUDE_CODE_USE_VERTEX":"stale",
        "CLAUDE_CODE_USE_BEDROCK":"stale","CLAUDE_CODE_USE_FOUNDRY":"stale","EXISTING":"keep me"}}`
		result := deploy(t, p, map[string]*string{path: &old}, upstream+"/v1")
		doc := jsonDoc(t, result[path])
		if strings.Contains(*result[path], "stale") || doc["model"] != modelID || doc["permissions"] == nil {
			t.Fatal("incorrect managed keys")
		}
		env := doc["env"].(object)
		if env[k] != credential || env["ANTHROPIC_BASE_URL"] != upstream || env["ANTHROPIC_MODEL"] != modelID ||
			env["EXISTING"] != "keep me" || env["OVERLAY"] != "ok" {
			t.Fatal("incorrect Claude configuration")
		}
		for _, tier := range []string{"HAIKU", "SONNET", "OPUS"} {
			if env["ANTHROPIC_DEFAULT_"+tier+"_MODEL"] != modelID {
				t.Error(tier)
			}
		}
	}
}

func TestGeminiTwoFileOverlay(t *testing.T) {
	env, settings := Paths["gemini"][0], Paths["gemini"][1]
	for mode, base := range map[string]string{"direct": upstream, "gateway": gateway} {
		p := Profile{Agent: "gemini", Mode: mode, Config: "# overlay\nPROMPT=\"multiline\nvalue\"\nGEMINI_API_KEY=ignored\n",
			AuthConfig: `{"security":{"auth":{"other":true}}}`}
		old := map[string]*string{env: ptr("# keep this\nGEMINI_MODEL=old\nPROMPT=old\nexport EXTRA='a # b'\n"),
			settings: ptr(`{"security":{"auth":{"selectedType":"oauth-personal"}},"ui":{"show":true}}`)}
		result := deploy(t, p, old, base+"/v1beta")
		if !strings.Contains(*result[env], "# keep this") || strings.Count(*result[env], "PROMPT=") != 1 {
			t.Fatal("bad env merge")
		}
		values, err := parse(env, *result[env])
		want := object{"GEMINI_MODEL": modelID, "GEMINI_API_KEY": credential, "GOOGLE_GEMINI_BASE_URL": base,
			"PROMPT": "multiline\nvalue", "EXTRA": "a # b"}
		if err != nil || !reflect.DeepEqual(values, want) {
			t.Fatal("unexpected env fields")
		}
		doc := jsonDoc(t, result[settings])
		if lookup(doc, []string{"ui", "show"}) != true || lookup(doc, []string{"model", "name"}) != modelID ||
			!reflect.DeepEqual(lookup(doc, []string{"security", "auth"}), object{"selectedType": "gemini-api-key", "other": true}) {
			t.Fatal("bad settings merge")
		}
	}
}

func TestOpenCodeExistingFormat(t *testing.T) {
	path := Paths["opencode"][0]
	for mode, base := range map[string]string{"direct": upstream, "gateway": gateway} {
		for key, opts := range map[string]string{"provider": "options", "providers": "settings"} {
			p := Profile{Agent: "opencode", Mode: mode, Config: `{"theme":"test"}`}
			old := `{"` + key + `":{"unrelated":{"name":"Existing"}}}`
			result := deploy(t, p, map[string]*string{path: &old}, base+"/v1")
			doc := jsonDoc(t, result[path])
			if doc["theme"] != "test" || doc["model"] != "relay/"+modelID ||
				lookup(doc, []string{key, "unrelated", "name"}) != "Existing" ||
				lookup(doc, []string{key, "relay", "models", modelID, "name"}) != modelID ||
				lookup(doc, []string{key, "relay", opts, "apiKey"}) != credential ||
				lookup(doc, []string{key, "relay", opts, "baseURL"}) != base+"/v1" {
				t.Fatal("bad OpenCode merge")
			}
		}
	}
}

func TestOpenCodeFormatForFreshAccounts(t *testing.T) {
	path := Paths["opencode"][0]
	p := Profile{Agent: "opencode", Mode: "direct"}
	doc := jsonDoc(t, deploy(t, p, nil, gateway)[path])
	if lookup(doc, []string{"provider", "relay", "npm"}) != "@ai-sdk/openai-compatible" || doc["providers"] != nil {
		t.Fatal("fresh config should work in both client generations")
	}
	mixed := `{"provider":{},"providers":{}}`
	if _, err := Render(p, map[string]*string{path: &mixed}, gateway, modelID, credential); err == nil {
		t.Fatal("ambiguous OpenCode config must not be updated automatically")
	}
}

func TestEmptyHome(t *testing.T) {
	for agent := range Paths {
		deploy(t, Profile{Agent: agent, Mode: "gateway"}, nil, gateway)
	}
}

func TestInvalidProfiles(t *testing.T) {
	for _, tc := range []struct{ agent, mode, config, second string }{
		{"unknown", "custom", "{}", ""}, {"codex", "custom", "\n", ""},
		{"codex", "custom", "broken = [", ""}, {"codex", "custom", "a = 1\na = 2", ""},
		{"codex", "direct", "", "{}"}, {"claude", "custom", "[]", ""},
		{"claude", "custom", `{"env":{},"env":{}}`, ""}, {"claude", "custom", `{"k":[{"a":1,"a":2}]}`, ""},
		{"claude", "custom", `{"value":NaN}`, ""}, {"claude", "custom", "{}", "{}"},
		{"gemini", "custom", "NOT VALID=1", ""}, {"gemini", "custom", "TEST='missing", ""},
		{"gemini", "custom", "A=x\nA=y", ""}, {"gemini", "custom", "VALUE=\x00", ""},
		{"gemini", "custom", "X=" + strings.Repeat("字", 100000), ""}, {"gemini", "custom", "MODEL=name", "{bad}"},
	} {
		p := Profile{Agent: tc.agent, Mode: tc.mode, Config: tc.config, AuthConfig: tc.second}
		if Validate(p) == nil {
			t.Errorf("accepted invalid %s input", p.Agent)
		}
	}
}

func TestRejectMalformedExisting(t *testing.T) {
	for agent, src := range map[string]string{
		"codex": `model_providers = "invalid"`, "claude": `{"env":[]}`, "opencode": `{"providers":false}`,
		"gemini": "not a valid assignment",
	} {
		p := Profile{Agent: agent, Mode: "gateway"}
		if _, err := Render(p, map[string]*string{Paths[agent][0]: &src}, gateway, modelID, credential); err == nil {
			t.Error(agent)
		}
	}
}

func TestGeminiRejectsAmbiguousValues(t *testing.T) {
	for _, v := range []string{"a'b", "a\nb", "a$b", "a\\b"} {
		if _, err := Render(Profile{Agent: "gemini", Mode: "gateway"}, nil, gateway, modelID, v); err == nil {
			t.Error("accepted invalid token")
		}
	}
}

func TestPreviewHidesSecrets(t *testing.T) {
	for _, tc := range []struct{ path, text string }{
		{"config.toml", "timeout = 42 # private\nrate = 3.14 # private\n"},
		{"config.toml", `base_url = "https://:private@example.test/v1"`},
		{"config.toml", `base_url = "https://example.test/private?key=private"`},
		{"config.toml", `base_url = "https://user:private@example.test/v1"`},
		{"config.toml", "api_key = \"private\"\nargs = [\"private\"]"},
		{"settings.json", `{"nested":{"token":"private","value":"private"}}`},
		{"settings.json", "malformed-private"}, {".env", "A='private'\n# private\nPASSWORD=private\n"},
	} {
		if strings.Contains(*PreviewText(tc.path, &tc.text), "private") || PreviewText(tc.path, nil) != nil {
			t.Error(tc.path)
		}
	}
	text := "model = \"my-model\"\nbase_url = \"https://example.org/v1\"\nkey = \"private\"\n"
	var doc object
	if err := toml.Unmarshal([]byte(*PreviewText("config.toml", &text)), &doc); err != nil || doc["model"] != modelID ||
		doc["base_url"] != "https://example.org/v1" || doc["key"] == "private" {
		t.Fatal("bad preview")
	}
}
