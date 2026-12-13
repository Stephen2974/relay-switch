//go:build sdk

// Package sdk_test checks the public model APIs with the official TypeScript
// SDKs, using only ephemeral IPv4 loopback servers and synthetic credentials.
package sdk_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Stephen2974/relay-switch/internal/gateway"
)

type fixture struct {
	Path   string
	Reply  json.RawMessage
	Events []json.RawMessage
}

func localServer(t *testing.T, handler http.Handler) string {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(func() {
		server.CloseClientConnections()
		server.Close()
	})
	return server.URL
}

func provider(t *testing.T, protocol string) gateway.Provider {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "internal", "gateway", "testdata", protocol+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var f fixture
	if err = json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	p := gateway.Provider{ID: protocol, Name: protocol, Protocol: protocol, APIKey: "fixture-" + protocol + "-key"}
	var plain, streamed atomic.Int32
	t.Cleanup(func() {
		if plain.Load() != 2 || streamed.Load() != 2 {
			t.Errorf("%s received %d JSON and %d streaming requests, want 2 each", protocol, plain.Load(), streamed.Load())
		}
	})
	p.BaseURL = localServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != f.Path {
			t.Errorf("wrong upstream endpoint %s %s", r.Method, r.URL.Path)
			w.WriteHeader(400)
			return
		}
		header, want := "Authorization", "Bearer "+p.APIKey
		if protocol == "anthropic" {
			header, want = "X-Api-Key", p.APIKey
		}
		if r.Header.Get(header) != want || strings.Contains(fmt.Sprint(r.Header), "fixture-client-key") {
			t.Error("upstream credential mismatch")
			w.WriteHeader(401)
			return
		}
		var body struct {
			Model  string
			Stream bool
			Tools  []struct {
				Name     string
				Function struct{ Name string }
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Model != "actual-0" || len(body.Tools) != 1 {
			t.Error("expected one tool and a rewritten model")
			w.WriteHeader(400)
			return
		}
		name := body.Tools[0].Name
		if protocol == "chat" {
			name = body.Tools[0].Function.Name
		}
		if name != "test" {
			t.Error("wrong tool name")
			w.WriteHeader(400)
			return
		}
		if !body.Stream {
			plain.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(f.Reply)
			return
		}
		streamed.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		for _, frame := range f.Events {
			var event struct{ Type string }
			if err := json.Unmarshal(frame, &event); err != nil {
				t.Error(err)
				return
			}
			if event.Type != "" {
				fmt.Fprintf(w, "event: %s\n", event.Type)
			}
			compact, _ := json.Marshal(frame)
			fmt.Fprintf(w, "data: %s\n\n", compact)
			w.(http.Flusher).Flush()
		}
		if protocol == "chat" {
			fmt.Fprint(w, "data: [DONE]\n\n")
		}
	}))
	return p
}

func TestOfficialSDKs(t *testing.T) {
	if _, err := os.Stat(filepath.Join("node_modules", "openai", "package.json")); err != nil {
		t.Fatal("Run npm --prefix tests/sdk ci --ignore-scripts from the repository root first")
	}
	config := &gateway.Config{Keys: []gateway.Key{{Token: "fixture-client-key", RouteID: "*"}}}
	for _, protocol := range []string{"chat", "openai", "anthropic"} {
		config.Providers = append(config.Providers, provider(t, protocol))
		config.Routes = append(config.Routes, gateway.Route{
			ID: protocol, Name: protocol, Strategy: "priority",
			Targets: []gateway.Target{{ProviderID: protocol, Model: "actual-0"}},
		})
	}
	gw := gateway.New(func() *gateway.Config { return config })
	url := localServer(t, gw)
	t.Cleanup(gw.Close)

	// Direct execution lets CommandContext stop Node on timeout. Neither npm nor
	// a shell gets a chance to leave a child process behind.
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "check.ts", url)
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = []string{"NODE_ENV=test", "NO_PROXY=127.0.0.1"}
	for _, key := range []string{"PATH", "SystemRoot", "WINDIR", "PATHEXT", "TMP", "TEMP", "TMPDIR"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	out, err := cmd.CombinedOutput()
	t.Logf("\n%s", out)
	if ctx.Err() != nil {
		t.Fatal(ctx.Err())
	}
	if err != nil {
		t.Fatal(err)
	}
	stats := gw.Stats()
	if stats["requests"] != 12 || stats["failures"] != 0 || stats["active"] != 0 {
		t.Errorf("unexpected gateway counters: %v", stats)
	}
}
