//go:build cli

package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Stephen2974/relay-switch/internal/profiles"
)

// Never inherit user config, available agents, provider keys or proxy credentials.
// Disable project discovery, shared services, plugins and model catalog updates.
func openCodeCommand(t *testing.T, binary, home string, args ...string) *exec.Cmd {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.WaitDelay = 3 * time.Second
	cmd.Dir = filepath.Join(home, "work")
	if err := os.MkdirAll(cmd.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	cmd.Env = []string{
		"NO_COLOR=1", "CI=1", "DO_NOT_TRACK=1", "GIT_CONFIG_NOSYSTEM=1",
		"HTTP_PROXY=http://127.0.0.1:1", "HTTPS_PROXY=http://127.0.0.1:1", "ALL_PROXY=http://127.0.0.1:1",
		"NO_PROXY=127.0.0.1,localhost", "NPM_CONFIG_REGISTRY=http://127.0.0.1:1",
		"OPENCODE_MODELS_URL=http://127.0.0.1:1", "OPENCODE_DISABLE_PROJECT_CONFIG=1",
		"OPENCODE_DISABLE_AUTOUPDATE=1", "OPENCODE_DISABLE_MODELS_FETCH=1", "OPENCODE_DISABLE_LSP_DOWNLOAD=1",
		"OPENCODE_DISABLE_CLAUDE_CODE=1", "OPENCODE_DISABLE_DEFAULT_PLUGINS=1", "OPENCODE_DISABLE_EXTERNAL_SKILLS=1",
		"OPENCODE_DISABLE_SHARE=1", "OPENCODE_DISABLE_TERMINAL_TITLE=1",
	}
	for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "PROGRAMDATA", "TEMP", "TMP", "TMPDIR", "OPENCODE_TEST_HOME", "GIT_CEILING_DIRECTORIES", "XDG_RUNTIME_DIR"} {
		cmd.Env = append(cmd.Env, key+"="+home)
	}
	for _, key := range []string{"CONFIG", "STATE", "DATA", "CACHE"} {
		cmd.Env = append(cmd.Env, "XDG_"+key+"_HOME="+filepath.Join(home, "."+strings.ToLower(key)))
	}
	if runtime.GOOS == "windows" {
		for _, key := range []string{"SystemRoot", "WINDIR", "COMSPEC", "PATHEXT"} {
			if val, ok := os.LookupEnv(key); ok {
				cmd.Env = append(cmd.Env, key+"="+val)
			}
		}
		vol := filepath.VolumeName(home)
		cmd.Env = append(cmd.Env, "HOMEDRIVE="+vol, "HOMEPATH="+strings.TrimPrefix(home, vol), "PATH="+filepath.Join(os.Getenv("SystemRoot"), "System32"))
	} else {
		cmd.Env = append(cmd.Env, "PATH=/usr/bin:/bin")
	}
	return cmd
}

// Set RELAY_OPENCODE_BIN to an official native OpenCode executable and run
// go test -tags=cli ./internal/gateway -run TestNativeAgentOpenCode -count=1 -v.
// Both generations must load fresh and existing V1 profiles. Only V2 understands
// the plural "providers" setting in an existing V2 configuration.
func TestNativeAgentOpenCode(t *testing.T) {
	binary := os.Getenv("RELAY_OPENCODE_BIN")
	if binary == "" {
		t.Skip("set RELAY_OPENCODE_BIN")
	}
	if !filepath.IsAbs(binary) || (runtime.GOOS == "windows" && !strings.EqualFold(filepath.Ext(binary), ".exe")) {
		t.Fatal("expected absolute path to the native OpenCode executable")
	}
	version, err := openCodeCommand(t, binary, t.TempDir(), "--version").Output()
	if err != nil {
		t.Fatalf("OpenCode --version: %v", err)
	}
	v := strings.TrimPrefix(strings.TrimSpace(string(version)), "opencode v")
	v1 := strings.HasPrefix(v, "1.")
	if !v1 && !strings.HasPrefix(v, "2.") {
		t.Fatal("expected OpenCode 1.x or 2.x")
	}
	t.Log("OpenCode", v)
	type layout struct{ name, initial string }
	layouts := []layout{{"fresh", ""}, {"v1", `{"provider":{}}`}}
	runFlag := "--pure"
	if !v1 {
		layouts = append(layouts, layout{"v2", `{"providers":{}}`})
		runFlag = "--standalone"
	}
	for _, file := range layouts {
		for _, mode := range []string{"direct", "gateway"} {
			t.Run(file.name+"/"+mode, func(t *testing.T) {
				checkOpenCodeProfile(t, binary, runFlag, mode, file.initial)
			})
		}
	}
}

func checkOpenCodeProfile(t *testing.T, binary, runFlag, mode, initial string) {
	t.Helper()
	var requests atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := readObject(r.Body, requestLimit)
		if err != nil || r.Method != "POST" || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer private-0" || data["model"] != "actual-0" {
			t.Error("incorrect model, endpoint or credential")
			http.Error(w, "unexpected request", 400)
			return
		}
		requests.Add(1)
		message := object{"role": "assistant", "content": cliAnswer}
		if !flag(data["stream"]) {
			writeJSON(w, 200, object{"id": "chatcmpl-relay", "object": "chat.completion", "model": "actual-0", "created": 1234, "choices": array{object{"index": 0, "message": message, "finish_reason": "stop"}}})
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		events := array{
			object{"id": "chatcmpl-relay", "object": "chat.completion.chunk", "model": "actual-0", "created": 1234, "choices": array{object{"index": 0, "delta": message, "finish_reason": nil}}},
			object{"id": "chatcmpl-relay", "object": "chat.completion.chunk", "model": "actual-0", "created": 1234, "choices": array{object{"index": 0, "delta": object{}, "finish_reason": "stop"}}},
		}
		_, _ = w.Write([]byte(sseFixture(chat, object{"events": events})))
	}))
	defer upstream.Close()
	base, model, key := upstream.URL+"/v1", "actual-0", "private-0"
	if mode == "gateway" {
		cfg := config(chat)
		cfg.Providers[0].BaseURL = upstream.URL
		// Resolve by model alias so a missing or wrong model cannot pass
		// solely because the key was pinned to this route.
		cfg.Keys = []Key{{Token: newID("rly"), RouteID: "*"}}
		g := New(func() *Config { return cfg })
		defer g.Close()
		server := httptest.NewServer(g)
		defer server.Close()
		base, model, key = server.URL, "primary", cfg.Keys[0].Token
	}
	profile := profiles.Profile{Agent: "opencode", Mode: mode}
	path := profiles.PathsFor(profile)[0]
	before := map[string]*string{}
	if initial != "" {
		before[path] = &initial
	}
	files, err := profiles.Render(profile, before, base, model, key)
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	target := filepath.Join(home, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(*files[path]), 0600); err != nil {
		t.Fatal(err)
	}
	// No CLI --model or --config override: the rendered file must be discovered.
	cmd := openCodeCommand(t, binary, home, "run", runFlag, "--title", "Relay QA", "--format", "json", "Reply with OK. Do not call tools.")
	out, err := cmd.Output()
	if err != nil || requests.Load() == 0 || !strings.Contains(string(out), cliAnswer) {
		t.Fatalf("OpenCode failed to return loopback answer: %v, matching requests: %d", err, requests.Load())
	}
	t.Logf("verified %d request(s) to /v1/chat/completions", requests.Load())
}
