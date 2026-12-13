//go:build cli

package gateway

// Optional real Gemini CLI check, tested with Node 24 and @google/gemini-cli
// 0.73.0. Install in a temporary folder using npm install --ignore-scripts
// --no-save --no-package-lock @google/gemini-cli@0.73.0. Set RELAY_GEMINI_JS
// to the absolute path of node_modules/@google/gemini-cli/bundle/gemini.js.
// Run go test -tags cli -run '^TestNativeGemini$' -count=1 -v ./internal/gateway

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Stephen2974/relay-switch/internal/profiles"
)

func TestNativeGemini(t *testing.T) {
	entry := os.Getenv("RELAY_GEMINI_JS")
	if entry == "" {
		t.Skip("set RELAY_GEMINI_JS to a temporary installation's bundle/gemini.js")
	}
	if !filepath.IsAbs(entry) || !strings.HasSuffix(filepath.ToSlash(entry), "/node_modules/@google/gemini-cli/bundle/gemini.js") {
		t.Fatal("expected absolute path to Gemini CLI bundle/gemini.js")
	}
	for _, tc := range []struct{ mode, suffix, version string }{
		{"gateway", "", "v1beta"},
		{"direct", "", "v1beta"},
		{"direct", "/v1beta", "v1beta"},
		{"direct", "/v1", "v1"},
		{"direct", "/v1alpha", "v1alpha"},
	} {
		t.Run(tc.mode+tc.suffix, func(t *testing.T) {
			runGemini(t, entry, tc.mode, tc.suffix, tc.version)
		})
	}
}

func runGemini(t *testing.T, entry, mode, suffix, version string) {
	prefix := "/" + version + "/models/"
	// The desktop writes the first target's model for Gemini. Simulate
	// throttling that target so the gateway must also rewrite the model.
	cfg := config(gemini, gemini)
	cfg.Routes[0].Targets[0].Model = "gemini-2.5-pro"
	cfg.Routes[0].Targets[1].Model = "gemini-2.5-flash"
	model, token := cfg.Routes[0].Targets[0].Model, newID("rly")
	if mode == "direct" {
		model, token = cfg.Routes[0].Targets[1].Model, "private-1"
	}
	cfg.Keys = []Key{{Token: token, RouteID: "1"}}
	var throttled, streamed atomic.Bool
	reply := func(r *http.Request) (*http.Response, error) {
		if mode == "gateway" && strings.HasPrefix(r.URL.Path, "/v1beta/models/gemini-2.5-pro:") {
			if r.Header.Get("X-Goog-Api-Key") != "private-0" {
				t.Error("incorrect first provider credential")
			}
			throttled.Store(true)
			return upstreamReply(429, "{}"), nil
		}
		body, err := readObject(r.Body, requestLimit)
		if err != nil || r.Header.Get("X-Goog-Api-Key") != "private-1" {
			t.Error("incorrect Gemini request or provider credential")
			return upstreamReply(400, "{}"), nil
		}
		switch r.URL.Path {
		case prefix + "gemini-2.5-flash:countTokens":
			return upstreamReply(200, `{"totalTokens":8}`), nil
		case prefix + "gemini-2.5-flash:streamGenerateContent":
			if r.URL.Query().Get("alt") != "sse" || len(items(body["contents"])) == 0 {
				t.Error("missing Gemini SSE or input")
			}
			streamed.Store(true)
		case prefix + "gemini-2.5-flash:generateContent":
		default:
			t.Errorf("unexpected Gemini provider path %q", r.URL.Path)
			return upstreamReply(400, "{}"), nil
		}
		raw := fmt.Sprintf(`{"candidates":[{"content":{"role":"model","parts":[{"text":%q}]},"finishReason":"STOP","index":0}],"usageMetadata":{"promptTokenCount":8,"candidatesTokenCount":2,"totalTokenCount":10}}`, cliAnswer)
		if r.URL.Query().Get("alt") == "sse" {
			raw = "data: " + raw + "\n\n"
		}
		return upstreamReply(200, raw), nil
	}
	g := testGateway(t, cfg, reply)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Logf("Gemini CLI %s %s", r.Method, r.URL.Path)
		if r.Header.Get("X-Goog-Api-Key") != token || r.Header.Get("X-Old-Provider") != "" ||
			r.Header.Get("Authorization") != "" || !strings.HasPrefix(r.URL.Path, prefix+model+":") {
			t.Error("Gemini CLI used stale endpoint, credentials, headers or model")
		}
		if mode == "gateway" {
			g.ServeHTTP(w, r)
			return
		}
		resp, _ := reply(r)
		defer resp.Body.Close()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("alt") == "sse" {
			w.Header().Set("Content-Type", "text/event-stream")
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer server.Close()

	// Pass no CLI or process-level model, endpoint, key, or auth settings.
	// The only source of these values must be the rendered user files.
	home := t.TempDir()
	work := filepath.Join(home, "empty")
	for _, dir := range []string{filepath.Join(home, ".gemini"), filepath.Join(work, ".git")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	old := "GEMINI_CLI_CUSTOM_HEADERS='X-Old-Provider: stale'\nGEMINI_API_KEY=stale\nGEMINI_MODEL=old\nGOOGLE_GEMINI_BASE_URL=" + server.URL + "/old\n"
	old += "GOOGLE_GENAI_API_VERSION=stale\n"
	p := profiles.Profile{Agent: "gemini", Mode: mode,
		Config:     "GOOGLE_GENAI_API_VERSION=overlay\n",
		AuthConfig: `{"privacy":{"usageStatisticsEnabled":false},"telemetry":{"enabled":false},"general":{"enableAutoUpdate":false}}`}
	files, err := profiles.Render(p, map[string]*string{".gemini/.env": &old}, server.URL+suffix, model, token)
	if err != nil {
		t.Fatal(err)
	}
	for name, contents := range files {
		if err := os.WriteFile(filepath.Join(home, name), []byte(*contents), 0600); err != nil {
			t.Fatal(err)
		}
	}

	// Only the httptest endpoint may receive TCP connections. Deny child
	// processes, native addons and filesystem access outside this fixture
	// and the CLI installation using Node's permission model.
	guard := filepath.Join(home, "guard.cjs")
	js := fmt.Sprintf(`
const net = require('node:net');
const fs = require('node:fs');
// The JS fallback would lstat every parent of a fixture path up to /.
fs.realpath = Object.assign(fs.realpath.native, {native: fs.realpath.native});
fs.realpathSync = Object.assign(fs.realpathSync.native, {native: fs.realpathSync.native});
// Treat discovery probes outside the sandbox as absent, e.g. PowerShell
// on Windows and unrelated project folders above the temporary home.
const exists = fs.existsSync;
fs.existsSync = function (path) {
  try { return exists(path); }
  catch (e) { if (e.code === 'ERR_ACCESS_DENIED') return false; throw e; }
};
require('node:module').syncBuiltinESMExports();
const original = net.Socket.prototype.connect;
net.Socket.prototype.connect = function (...args) {
  const options = Array.isArray(args[0]) ? args[0][0] : args[0];
  if (options.host !== '127.0.0.1' || Number(options.port) !== %s) {
    throw new Error('Gemini CLI fixture forbids other destinations');
  }
  return original.apply(this, args);
};
`, strings.TrimPrefix(server.URL, "http://127.0.0.1:"))
	if err := os.WriteFile(guard, []byte(js), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "--permission", "--allow-fs-read="+home, "--allow-fs-write="+home,
		"--allow-fs-read="+filepath.Dir(filepath.Dir(filepath.Dir(entry))), "--require", guard, entry, "-p", "Reply OK without tools.")
	cmd.WaitDelay = 3 * time.Second
	cmd.Dir = work
	cmd.Env = append(cliEnvironment(home), "GEMINI_CLI_NO_RELAUNCH=1", "GEMINI_CLI_TRUST_WORKSPACE=true",
		"GEMINI_CLI_SYSTEM_SETTINGS_PATH="+filepath.Join(home, "system.json"),
		"GEMINI_CLI_SYSTEM_DEFAULTS_PATH="+filepath.Join(home, "defaults.json"),
		"GEMINI_FORCE_FILE_STORAGE=true", "GEMINI_FORCE_ENCRYPTED_FILE_STORAGE=true",
		"XDG_CONFIG_HOME="+home, "XDG_CACHE_HOME="+home, "XDG_STATE_HOME="+home, "XDG_DATA_HOME="+home,
		"ProgramData="+home, "CI=1", "PATH="+home)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), cliAnswer) || !streamed.Load() || (mode == "gateway" && !throttled.Load()) {
		t.Fatalf("Gemini CLI did not stream fixture answer: %v\n%.2400s", err, out)
	}
	for name, contents := range files {
		current, err := os.ReadFile(filepath.Join(home, name))
		if err != nil || string(current) != *contents {
			t.Errorf("Gemini CLI changed %s, invalidating the deployment baseline", name)
		}
	}
}
