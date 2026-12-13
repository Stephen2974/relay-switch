package profiles

import (
	"strings"
	"testing"
)

func TestSwitchDoesNotCarryProviderHeaders(t *testing.T) {
	for _, tc := range []struct{ agent, raw string }{
		{"claude", `{"env":{"ANTHROPIC_CUSTOM_HEADERS":"X-Previous: stale-header\nAuthorization: Bearer old","anthropic_custom_headers":"stale-header","anthropic_api_key":"stale-header","KEEP":"unrelated"}}`},
		{"claude", `{"env":{"anthropic_base_url":"https://stale-header.invalid","anthropic_model":"stale-header","anthropic_default_haiku_model":"stale-header","anthropic_default_sonnet_model":"stale-header","anthropic_default_opus_model":"stale-header","KEEP":"unrelated"}}`},
		{"gemini", "export GEMINI_CLI_CUSTOM_HEADERS='X-Previous: stale-header\nAuthorization: Bearer old'\ngemini_cli_custom_headers=stale-header\nKEEP=unrelated\n"},
		{"codex", "[model_providers.relay]\nhttp_headers = { Authorization = 'stale-header' }\nenv_http_headers = { Authorization = 'stale-header' }\n[model_providers.other]\nname='unrelated'\n"},
		{"opencode", `{"providers":{"relay":{"settings":{"headers":{"Authorization":"stale-header"}}},"other":{"name":"unrelated"}}}`},
		{"opencode", `{"provider":{"relay":{"options":{"headers":{"Authorization":"stale-header"}}},"other":{"name":"unrelated"}}}`},
	} {
		path := Paths[tc.agent][0]
		for _, mode := range []string{"direct", "gateway"} {
			for _, source := range []string{"existing", "overlay", "both"} {
				t.Run(tc.agent+"/"+mode+"/"+source, func(t *testing.T) {
					before := map[string]*string{}
					p := Profile{Agent: tc.agent, Mode: mode}
					if source != "overlay" {
						before[path] = &tc.raw
					}
					if source != "existing" {
						p.Config = tc.raw
					}
					file := deploy(t, p, before, gateway)[path]
					if strings.Contains(*file, "stale-header") || !strings.Contains(*file, "unrelated") {
						t.Fatal("old provider headers survived or unrelated settings were removed")
					}
					if tc.agent == "claude" {
						env := jsonDoc(t, file)["env"].(object)
						inactive := "ANTHROPIC_AUTH_TOKEN"
						if mode == "gateway" {
							inactive = "ANTHROPIC_API_KEY"
						}
						if env["ANTHROPIC_CUSTOM_HEADERS"] != "" || env[inactive] != "" {
							t.Fatal("omitted values leave shell credentials active")
						}
					}
				})
			}
		}
		custom := Profile{Agent: tc.agent, Mode: "custom", Config: tc.raw}
		if file := deploy(t, custom, nil, gateway)[path]; *file != tc.raw {
			t.Fatalf("%s custom file was rewritten", tc.agent)
		}
	}
}
