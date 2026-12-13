//go:build cli

package gateway

// Optional end-to-end smoke test. Set RELAY_CODEX_BIN and/or RELAY_CLAUDE_BIN
// to native executable paths, then run go test -tags=cli ./internal/gateway
// -run TestNativeAgent -count=1 -v. Only a local synthetic model is used.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Stephen2974/relay-switch/internal/profiles"
)

const cliAnswer = "RELAY_CLI_CHECK_OK"

func cliEnvironment(home string) []string {
	// No user credentials, client configuration, or external proxy settings.
	env := []string{}
	for _, key := range []string{"SystemRoot", "WINDIR", "COMSPEC", "PATHEXT", "PATH"} {
		if v, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+v)
		}
	}
	for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TEMP", "TMP", "TMPDIR"} {
		env = append(env, key+"="+home)
	}
	return append(env, "CODEX_HOME="+filepath.Join(home, ".codex"), "CLAUDE_CONFIG_DIR="+filepath.Join(home, ".claude"),
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1",
		"HTTP_PROXY=http://127.0.0.1:1", "HTTPS_PROXY=http://127.0.0.1:1",
		"NO_PROXY=127.0.0.1,localhost", "GIT_CONFIG_NOSYSTEM=1")
}

func TestNativeAgent(t *testing.T) {
	for _, tc := range []struct{ agent, mode string }{
		{"codex", "gateway"}, {"claude", "gateway"}, {"claude", "direct"},
	} {
		agent, mode := tc.agent, tc.mode
		t.Run(agent+"/"+mode, func(t *testing.T) {
			key := "RELAY_" + strings.ToUpper(agent) + "_BIN"
			binary := os.Getenv(key)
			if binary == "" {
				t.Skip("set " + key)
			}
			if !filepath.IsAbs(binary) {
				t.Fatal("native executable path must be absolute")
			}
			switch strings.ToLower(filepath.Ext(binary)) {
			case ".cmd", ".bat", ".ps1":
				t.Fatal("shell wrappers not supported")
			}
			cfg := config(chat)
			cfg.Keys = []Key{{Token: newID("rly"), RouteID: "1"}}
			g := testGateway(t, cfg, func(req *http.Request) (*http.Response, error) {
				data, err := readObject(req.Body, requestLimit)
				if err != nil || req.URL.Path != "/v1/chat/completions" || req.Header.Get("Authorization") != "Bearer private-0" || data["model"] != "actual-0" {
					t.Error("route or credential mismatch")
					return upstreamReply(400, "{}"), nil
				}
				item := object{"role": "assistant", "content": cliAnswer}
				if !flag(data["stream"]) {
					return upstreamReply(200, compact(object{"choices": array{object{"message": item, "finish_reason": "stop"}}})), nil
				}
				events := array{
					object{"choices": array{object{"index": 0, "delta": item}}},
					object{"choices": array{object{"index": 0, "delta": object{}, "finish_reason": "stop"}}},
					object{"choices": array{}, "usage": object{"prompt_tokens": 7, "completion_tokens": 5}},
				}
				return upstreamReply(200, sseFixture(chat, object{"events": events})), nil
			})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				// Check the actual outgoing agent request before the gateway
				// strips client headers. The direct case authenticates via x-api-key.
				if agent == "claude" && (strings.HasPrefix(r.URL.Path, "/old/") ||
					r.Header.Get("X-Old-Provider") != "" ||
					r.Header.Get("X-Shell-Provider") != "" ||
					(mode == "gateway" && r.Header.Get("X-Api-Key") != "") ||
					(mode == "direct" && r.Header.Get("Authorization") != "")) {
					t.Error("Claude used a stale provider URL or credentials")
				}
				g.ServeHTTP(w, r)
			}))
			defer server.Close()
			home := t.TempDir()
			work := filepath.Join(home, "empty")
			if err := os.Mkdir(work, 0700); err != nil {
				t.Fatal(err)
			}
			profile := profiles.Profile{Agent: agent, Mode: mode}
			path := profiles.Paths[agent][0]
			target := filepath.Join(home, filepath.FromSlash(path))
			prompt := "Reply with OK. Do not call any tools."
			args := []string{"--restricted", "--settings", target, "--tools", "", "--no-session-persistence", "-p", prompt}
			if agent == "codex" {
				profile.Config = "analytics.enabled = false\notel.metrics_exporter = \"none\"\ncheck_for_update_on_startup = false\n"
				args = []string{"exec", "--skip-git-repo-check", "--sandbox", "read-only", "--ephemeral", prompt}
			} else {
				profile.Config = `{"env":{"ANTHROPIC_CUSTOM_HEADERS":"X-Old-Provider: stale","anthropic_base_url":"` + server.URL + `/old"}}`
			}
			files, err := profiles.Render(profile, nil, server.URL, "primary", cfg.Keys[0].Token)
			if err != nil {
				t.Fatal(err)
			}
			if err = os.MkdirAll(filepath.Dir(target), 0700); err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(target, []byte(*files[path]), 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, binary, args...)
			cmd.Env = cliEnvironment(home)
			if agent == "claude" {
				cmd.Env = append(cmd.Env, "ANTHROPIC_CUSTOM_HEADERS=X-Shell-Provider: stale")
				if mode == "direct" {
					cmd.Env = append(cmd.Env, "ANTHROPIC_AUTH_TOKEN=stale")
				} else {
					cmd.Env = append(cmd.Env, "ANTHROPIC_API_KEY=stale")
				}
			}
			cmd.Dir = work
			cmd.WaitDelay = 3 * time.Second
			out, err := cmd.Output()
			if err != nil || !strings.Contains(string(out), cliAnswer) {
				t.Fatalf("agent failed to return fixture answer: %v, metrics %v", err, g.Stats())
			}
			if g.Stats()["requests"] == 0 || g.Stats()["failures"] != 0 {
				t.Fatal(g.Stats())
			}
		})
	}
}
