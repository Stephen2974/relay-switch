package gateway

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"
)

const (
	scoped       = "route-secret"
	unrestricted = "all-secret"
	sampleText   = "回声\u2028换行"
)

func fixture(t *testing.T, protocol string) object {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + protocol + ".json")
	if err != nil {
		t.Fatal(err)
	}
	f, err := parseObject(raw)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func config(protocols ...string) *Config {
	cfg := &Config{
		Keys: []Key{{Token: scoped, RouteID: "1"}, {Token: unrestricted, RouteID: "*"}},
		Routes: []Route{
			{ID: "1", Name: "primary", Strategy: "priority"},
			{ID: "2", Name: "secondary", Strategy: "priority", Targets: []Target{{"p0", "sensitive"}}},
		},
	}
	for i, p := range protocols {
		id := fmt.Sprintf("p%d", i)
		cfg.Providers = append(cfg.Providers, Provider{
			ID: id, Name: fmt.Sprintf("Provider %d", i), Protocol: p,
			BaseURL: fmt.Sprintf("https://upstream%d.test", i), APIKey: fmt.Sprintf("private-%d", i),
		})
		cfg.Routes[0].Targets = append(cfg.Routes[0].Targets, Target{id, fmt.Sprintf("actual-%d", i)})
	}
	return cfg
}

type fakeTransport func(*http.Request) (*http.Response, error)

func (f fakeTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	return f(r)
}

func testGateway(t *testing.T, cfg *Config, transport fakeTransport) *Gateway {
	t.Helper()
	g := New(func() *Config { return cfg })
	g.client.Transport = transport
	t.Cleanup(g.Close)
	return g
}

func send(g http.Handler, path, token string, body string) *httptest.ResponseRecorder {
	method := "POST"
	if body == "" {
		method = "GET"
	}
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	return w
}

func upstreamReply(code int, body string) *http.Response {
	return &http.Response{
		StatusCode: code,
		Header:     http.Header{"Set-Cookie": {"secret=user"}, "X-Api-Key": {"private-0"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func sseFixture(protocol string, f object) string {
	var stream strings.Builder
	stream.WriteString(": keepalive\r\n\r\n")
	for _, v := range items(f["events"]) {
		if name := text(obj(v)["type"]); name != "" {
			fmt.Fprintf(&stream, "event: %s\r\n", name)
		}
		fmt.Fprintf(&stream, "data: %s\r\n\r\n", strings.ReplaceAll(compact(v), "\u005cu2028", "\u2028"))
	}
	if protocol == chat {
		stream.WriteString("data: [DONE]\r\n\r\n")
	}
	return stream.String()
}

func parseFrames(t *testing.T, body io.Reader) array {
	t.Helper()
	var frames array
	err := readEvents(body, func(_ string, data string) (bool, error) {
		if data == "[DONE]" {
			return true, nil
		}
		p, err := parseObject([]byte(data))
		frames = append(frames, p)
		return false, err
	})
	if err != nil {
		t.Fatal(err)
	}
	return frames
}

func TestProtocolMatrix(t *testing.T) {
	for _, client := range []string{chat, responses, messages, gemini} {
		for _, up := range []string{chat, responses, messages, gemini} {
			if (client == gemini) != (up == gemini) {
				continue
			}
			for _, stream := range []bool{false, true} {
				name := fmt.Sprintf("%s_to_%s/stream=%t", client, up, stream)
				t.Run(name, func(t *testing.T) {
					checkProtocol(t, client, up, stream)
				})
			}
		}
	}
}

func checkProtocol(t *testing.T, client, up string, stream bool) {
	f, provider := fixture(t, client), fixture(t, up)
	body, path := obj(f["request"]), text(f["path"])
	expectedPath := text(provider["path"])
	if client == gemini {
		if stream {
			path = strings.Replace(path, "generateContent", "streamGenerateContent", 1)
		}
		expectedPath = strings.Replace(path, "primary", "actual-0", 1)
		path += "?key=" + scoped
	} else {
		body["stream"] = stream
		if stream && client == chat {
			body["stream_options"] = object{"include_usage": true}
		}
	}
	calls := 0
	g := testGateway(t, config(up), func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Path != expectedPath {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if r.Header.Get("Cookie") != "" || r.Header.Get("X-Forwarded-For") != "" || strings.Contains(fmt.Sprint(r.Header, r.URL), scoped) {
			t.Error("leaked client headers")
		}
		if (r.Header.Get("Anthropic-Beta") != "") != (client == messages && up == messages) {
			t.Error("unexpected version forwarding")
		}
		switch up {
		case gemini:
			if r.Header.Get("X-Goog-Api-Key") != "private-0" || (r.URL.RawQuery == "alt=sse") != stream {
				t.Error("incorrect Gemini auth or query")
			}
		case messages:
			if r.Header.Get("X-Api-Key") != "private-0" || r.Header.Get("Anthropic-Version") != "2023-06-01" {
				t.Error("incorrect Anthropic auth")
			}
		default:
			if r.Header.Get("Authorization") != "Bearer private-0" {
				t.Error("incorrect bearer auth")
			}
		}
		payload, err := readObject(r.Body, requestLimit)
		if err != nil {
			t.Error(err)
		}
		if client == up {
			expected := clone(body)
			if client != gemini {
				expected["model"] = "actual-0"
			}
			if !reflect.DeepEqual(payload, expected) {
				t.Errorf("native request changed %s", compact(payload))
			}
		} else {
			checkHistory(t, payload, up, stream)
		}
		if stream {
			reply := upstreamReply(200, "")
			reply.Body = io.NopCloser(iotest.OneByteReader(strings.NewReader(sseFixture(up, provider))))
			return reply, nil
		}
		return upstreamReply(200, compact(provider["reply"])), nil
	})
	req := httptest.NewRequest("POST", path, strings.NewReader(compact(body)))
	req.Header.Set("Cookie", "do=not-send")
	req.Header.Set("X-Forwarded-For", "user")
	req.Header.Set("Anthropic-Beta", "sample-beta")
	if client != gemini {
		req.Header.Set("Authorization", "Bearer "+scoped)
	}
	w := httptest.NewRecorder()
	g.ServeHTTP(w, req)
	if w.Code != 200 || calls != 1 {
		t.Fatalf("status=%d calls=%d %s", w.Code, calls, w.Body)
	}
	if w.Header().Get("Set-Cookie") != "" || w.Header().Get("X-Api-Key") != "" {
		t.Fatal("leaked response credential")
	}
	if stream {
		if !w.Flushed || w.Header().Get("Content-Type") != "text/event-stream" {
			t.Fatal("not streaming")
		}
		raw := w.Body.String()
		frames := parseFrames(t, w.Body)
		if client == up {
			if !reflect.DeepEqual(frames, provider["events"]) {
				t.Fatalf("native event mismatch: %s", raw)
			}
		} else {
			checkStream(t, client, raw, frames)
		}
	} else {
		result, err := parseObject(w.Body.Bytes())
		if err != nil {
			t.Fatal(err)
		}
		if client == up {
			if !reflect.DeepEqual(result, provider["reply"]) {
				t.Error("native reply changed")
			}
		} else {
			if result["model"] != "primary" {
				t.Error("model alias not preserved")
			}
			checkReply(t, client, result)
		}
	}
	stats := g.Stats()
	if stats["requests"] != 1 || stats["active"] != 0 || stats["failures"] != 0 ||
		number(stats["inputTokens"]) != 12 || number(stats["outputTokens"]) != 3 ||
		strings.Contains(compact(stats), "private-") || strings.Contains(compact(stats), "example") {
		t.Errorf("incorrect counters or sensitive event: %v", stats)
	}
}

func checkHistory(t *testing.T, payload object, up string, stream bool) {
	t.Helper()
	for _, value := range []string{"instructions", "example", "result", "call_0", "actual-0"} {
		if !strings.Contains(compact(payload), value) {
			t.Errorf("missing %s", value)
		}
	}
	if flag(payload["stream"]) != stream || len(items(payload["tools"])) != 1 {
		t.Fatalf("invalid payload: %v", payload)
	}
	history := items(payload["messages"])
	if up == responses {
		history = items(payload["input"])
	}
	if len(history) < 3 {
		t.Fatalf("missing history %v", history)
	}
	last := obj(history[len(history)-1])
	tool := obj(items(payload["tools"])[0])
	switch up {
	case chat:
		if last["role"] != "tool" || last["tool_call_id"] != "call_0" || obj(tool["function"])["parameters"] == nil || payload["parallel_tool_calls"] != false {
			t.Error("bad chat conversion")
		}
	case responses:
		if last["type"] != "function_call_output" || last["call_id"] != "call_0" || tool["parameters"] == nil || payload["parallel_tool_calls"] != false {
			t.Error("bad Responses conversion")
		}
	case messages:
		if !strings.Contains(compact(last), "tool_result") || tool["input_schema"] == nil || obj(payload["tool_choice"])["disable_parallel_tool_use"] != true {
			t.Error("bad Anthropic conversion")
		}
	}
}

func checkReply(t *testing.T, client string, value object) {
	t.Helper()
	expected := obj(fixture(t, client)["reply"])
	switch client {
	case chat:
		if !reflect.DeepEqual(value["choices"], expected["choices"]) {
			t.Errorf("chat reply mismatch %s", compact(value))
		}
	case messages:
		if !reflect.DeepEqual(value["content"], expected["content"]) || value["stop_reason"] != "tool_use" {
			t.Errorf("bad message %s", compact(value))
		}
	case responses:
		output := items(value["output"])
		if len(output) != 2 || value["status"] != "completed" || obj(output[1])["arguments"] != `{"n":7}` || obj(output[1])["call_id"] != "call_1" || obj(items(obj(output[0])["content"])[0])["text"] != sampleText {
			t.Errorf("bad Responses result %s", compact(value))
		}
	}
}

func checkStream(t *testing.T, client, raw string, frames array) {
	t.Helper()
	if len(frames) < 4 || !strings.Contains(raw, "call_1") {
		t.Fatalf("invalid stream %s", raw)
	}
	last := obj(frames[len(frames)-1])
	switch client {
	case responses:
		for i, v := range frames {
			if number(obj(v)["sequence_number"]) != int64(i) {
				t.Errorf("lost sequence %d", i)
			}
		}
		if last["type"] != "response.completed" || !strings.Contains(raw, "response.output_text.delta") {
			t.Fatal(raw)
		}
		checkReply(t, client, obj(last["response"]))
	case messages:
		if obj(frames[0])["type"] != "message_start" || last["type"] != "message_stop" || !strings.Contains(raw, "input_json_delta") {
			t.Fatal(raw)
		}
		if obj(obj(frames[2])["delta"])["text"] != sampleText {
			t.Error("missing text delta")
		}
	case chat:
		if !strings.HasSuffix(raw, "data: [DONE]\n\n") || number(obj(last["usage"])["completion_tokens"]) != 3 {
			t.Fatal(raw)
		}
		firstText := obj(items(obj(frames[1])["choices"])[0])
		if obj(firstText["delta"])["content"] != sampleText {
			t.Error("missing text delta")
		}
	}
}

func TestAuthScopesAndModelList(t *testing.T) {
	cfg := config(chat)
	var seen []string
	g := testGateway(t, cfg, func(r *http.Request) (*http.Response, error) {
		body, _ := readObject(r.Body, requestLimit)
		seen = append(seen, text(body["model"]))
		return upstreamReply(200, "{}"), nil
	})
	for _, token := range []string{"", "bad"} {
		if send(g, "/v1/models", token, "").Code != 401 || send(g, "/v1/chat/completions", token, "{}").Code != 401 {
			t.Error("expected rejection")
		}
	}
	conflict := httptest.NewRequest("GET", "/v1/models", nil)
	conflict.Header.Set("X-Api-Key", scoped)
	conflict.Header.Set("Authorization", "Bearer "+unrestricted)
	rec := httptest.NewRecorder()
	g.ServeHTTP(rec, conflict)
	if rec.Code != 401 {
		t.Fatal("conflicting keys accepted")
	}
	for token, n := range map[string]int{scoped: 1, unrestricted: 2} {
		w := send(g, "/v1/models", token, "")
		result, _ := parseObject(w.Body.Bytes())
		if len(items(result["data"])) != n {
			t.Fatal(w.Body)
		}
	}
	if send(g, "/v1/chat/completions", unrestricted, `{"model":"unknown"}`).Code != 404 {
		t.Error("unknown model")
	}
	send(g, "/v1/chat/completions", scoped, `{"model":"secondary"}`)
	send(g, "/v1/chat/completions", unrestricted, `{"model":"group/secondary"}`)
	if !slices.Equal(seen, []string{"actual-0", "sensitive"}) {
		t.Fatalf("routing mismatch %v", seen)
	}
	cfg.Keys = cfg.Keys[:1]
	if send(g, "/v1/models", unrestricted, "").Code != 401 {
		t.Error("revoked key")
	}
	g.getConfig = func() *Config { return nil }
	g.Reset()
	if send(g, "/v1/models", scoped, "").Code != 503 || len(g.Stats()["events"].([]object)) != 0 {
		t.Error("reset did not clear access")
	}
}

func TestFallbackBeforeFirstEvent(t *testing.T) {
	for _, code := range []int{301, 401, 402, 403, 404, 408, 429, 502, 504, 0, -1} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			var calls []string
			f := fixture(t, chat)
			g := testGateway(t, config(chat, chat), func(req *http.Request) (*http.Response, error) {
				calls = append(calls, req.URL.Host)
				if req.URL.Host == "upstream0.test" {
					switch code {
					case 0:
						return nil, context.DeadlineExceeded
					case -1:
						return upstreamReply(200, "event: error\ndata: {\"error\":\"private-0\"}\n\n"), nil
					}
					res := upstreamReply(code, "private-0")
					res.Header.Set("Location", "https://untrusted.test/")
					res.Header.Set("Retry-After", "30")
					return res, nil
				}
				if req.Header.Get("Authorization") != "Bearer private-1" {
					t.Error("leaked key")
				}
				return upstreamReply(200, sseFixture(chat, f)), nil
			})
			for range 2 {
				w := send(g, "/v1/chat/completions", scoped, `{"stream":true}`)
				if w.Code != 200 || strings.Contains(w.Body.String(), "private-") {
					t.Fatal(w.Body)
				}
			}
			stats := g.Stats()
			if !slices.Equal(calls, []string{"upstream0.test", "upstream1.test", "upstream1.test"}) || stats["requests"] != 2 || stats["failures"] != 0 || len(stats["cooldowns"].([]object)) != 1 || len(stats["events"].([]object)) != 3 {
				t.Fatalf("bad retry %v %v", calls, stats)
			}
		})
	}
}

func TestFailureSanitizationAndCooldown(t *testing.T) {
	for _, code := range []int{400, 429, 502} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			calls := 0
			g := testGateway(t, config(chat, chat), func(req *http.Request) (*http.Response, error) {
				calls++
				return upstreamReply(code, "sensitive upstream details"), nil
			})
			w := send(g, "/v1/chat/completions", scoped, "{}")
			if w.Code != code || strings.Contains(w.Body.String(), "sensitive") {
				t.Fatal(w.Body)
			}
			if code == 400 {
				if calls != 1 || len(g.Stats()["cooldowns"].([]object)) != 0 {
					t.Error("invalid client error retried")
				}
			} else {
				w = send(g, "/v1/chat/completions", scoped, "{}")
				if w.Code != 503 || w.Header().Get("Retry-After") == "" || calls != 2 {
					t.Error("failed to cool down")
				}
			}
		})
	}
}

func TestPartialStreamIsNeverReplayed(t *testing.T) {
	calls := 0
	g := testGateway(t, config(chat, chat), func(req *http.Request) (*http.Response, error) {
		calls++
		return upstreamReply(200, "data: {\"choices\":[{\"delta\":{\"content\":\"started\"}}]}\n\nevent: error\ndata: {\"error\":\"private-0\"}\n\n"), nil
	})
	w := send(g, "/v1/chat/completions", scoped, `{"stream":true}`)
	body := w.Body.String()
	if calls != 1 || w.Code != 200 || !strings.Contains(body, "started") || !strings.Contains(body, "error") || strings.Contains(body, "private") || g.Stats()["failures"] != 1 {
		t.Fatal(body)
	}
}

func TestRoundRobinConcurrent(t *testing.T) {
	cfg := config(chat, chat)
	cfg.Routes[0].Strategy = "round_robin"
	var a, b atomic.Int64
	g := testGateway(t, cfg, func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "upstream0.test" {
			a.Add(1)
		} else {
			b.Add(1)
		}
		return upstreamReply(200, "{}"), nil
	})
	var group sync.WaitGroup
	for range 120 {
		group.Add(1)
		go func() {
			defer group.Done()
			if send(g, "/v1/chat/completions", scoped, "{}").Code != 200 {
				t.Error("failed concurrent request")
			}
			g.Stats()
		}()
	}
	group.Wait()
	if a.Load() != 60 || b.Load() != 60 || g.Stats()["active"] != 0 || len(g.Stats()["events"].([]object)) != 100 {
		t.Error("incorrect rotation or event bound")
	}
}

func TestResponsesAffinity(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprint(stream), func(t *testing.T) {
			cfg := config(responses, responses)
			cfg.Routes[0].Strategy = "round_robin"
			f := fixture(t, responses)
			var calls []string
			g := testGateway(t, cfg, func(r *http.Request) (*http.Response, error) {
				calls = append(calls, r.URL.Host)
				body, _ := readObject(r.Body, requestLimit)
				if flag(body["stream"]) {
					return upstreamReply(200, sseFixture(responses, f)), nil
				}
				return upstreamReply(200, compact(f["reply"])), nil
			})
			path := "/v1/responses"
			first := compact(object{"model": "primary", "input": "one", "stream": stream})
			next := `{"model":"primary","previous_response_id":"resp_123","input":"two"}`
			if send(g, path, scoped, first).Code != 200 || send(g, path, scoped, next).Code != 200 {
				t.Error("follow-up failed")
			}
			if send(g, path, unrestricted, next).Code != 409 {
				t.Error("credential scope crossed")
			}
			cfg.Providers[0].APIKey = "changed-account"
			if send(g, path, scoped, next).Code != 409 {
				t.Error("provider identity changed")
			}
			if !slices.Equal(calls, []string{"upstream0.test", "upstream0.test"}) {
				t.Fatal(calls)
			}
			g.Reset()
			if len(g.current().pins) != 0 {
				t.Error("pin retained after lock")
			}
		})
	}
}

func TestNativeOnlyEndpoints(t *testing.T) {
	for path, protocol := range map[string]string{"/v1/messages/count_tokens": messages, "/v1/responses/input_tokens": responses, "/v1/responses/compact": responses} {
		t.Run(path, func(t *testing.T) {
			cfg := config(chat, protocol)
			cfg.Providers[1].BaseURL += "/v1/"
			g := testGateway(t, cfg, func(req *http.Request) (*http.Response, error) {
				body, _ := readObject(req.Body, requestLimit)
				if req.URL.String() != "https://upstream1.test"+path || body["model"] != "actual-1" {
					t.Error(req.URL)
				}
				return upstreamReply(200, `{"input_tokens":15}`), nil
			})
			if send(g, path, scoped, "{}").Code != 200 {
				t.Error("native endpoint error")
			}
		})
	}
}

func TestGeminiCountAndList(t *testing.T) {
	cfg := config(gemini)
	cfg.Providers[0].BaseURL += "/v1beta"
	g := testGateway(t, cfg, func(req *http.Request) (*http.Response, error) {
		body, _ := readObject(req.Body, requestLimit)
		if req.URL.String() != "https://upstream0.test/v1beta/models/actual-0:countTokens" || obj(body["generateContentRequest"])["model"] != "models/actual-0" {
			t.Error(req.URL)
		}
		return upstreamReply(200, `{"totalTokens":10}`), nil
	})
	w := send(g, "/v1beta/models?key="+scoped, "", "")
	if !strings.Contains(w.Body.String(), "models/primary") || strings.Contains(w.Body.String(), "secondary") {
		t.Fatal(w.Body)
	}
	w = send(g, "/v1beta/models/unknown:countTokens", scoped, `{"generateContentRequest":{"model":"models/unknown"}}`)
	if w.Code != 200 || send(g, "/v1/chat/completions", scoped, "{}").Code != 400 {
		t.Fatal(w.Body)
	}
}

func TestRejectInvalidDataAndNonportableRequests(t *testing.T) {
	g := testGateway(t, config(chat), func(req *http.Request) (*http.Response, error) {
		t.Fatal("unexpected upstream call")
		return nil, nil
	})
	for _, raw := range []string{"[]", "null", `{"model":[]}`, "{", "{}", "{} {}",
		`{"input":"hi","previous_response_id":"sensitive"}`,
		`{"input":[{"type":"unknown"}]}`,
		`{"input":"hi","tool_choice":"required","tools":[{"type":"web_search"}]}`} {
		w := send(g, "/v1/responses", scoped, raw)
		if w.Code != 400 || strings.Contains(w.Body.String(), "sensitive") {
			t.Errorf("%q failed %d %s", raw, w.Code, w.Body)
		}
	}
}

func TestResetCancelsActiveRequest(t *testing.T) {
	pending := make(chan struct{})
	g := testGateway(t, config(responses), func(req *http.Request) (*http.Response, error) {
		close(pending)
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	done := make(chan int, 1)
	go func() { done <- send(g, "/v1/responses", scoped, `{"input":"test"}`).Code }()
	select {
	case <-pending:
	case <-time.After(3 * time.Second):
		t.Fatal("request not active")
	}
	if g.Stats()["active"] != 1 {
		t.Fatal(g.Stats())
	}
	g.Reset()
	select {
	case code := <-done:
		if code != 503 || len(g.Stats()["events"].([]object)) != 0 || g.Stats()["active"] != 0 {
			t.Error(code, g.Stats())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("reset failed to interrupt request")
	}
}

func TestTextDeltaBeforeUpstreamFinishes(t *testing.T) {
	ack := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-ack:
		case <-time.After(3 * time.Second):
			t.Error("gateway buffered the stream")
		}
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer up.Close()
	cfg := config(chat)
	cfg.Providers[0].BaseURL = up.URL
	g := New(func() *Config { return cfg })
	defer g.Close()
	api := httptest.NewServer(g)
	defer api.Close()
	req, _ := http.NewRequest("POST", api.URL+"/v1/responses", strings.NewReader(`{"input":"test","stream":true}`))
	req.Header.Set("Authorization", "Bearer "+scoped)
	res, err := api.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	scan := bufio.NewScanner(res.Body)
	for scan.Scan() {
		if scan.Text() == "event: response.output_text.delta" {
			close(ack)
		}
	}
	if err := scan.Err(); err != nil {
		t.Fatal(err)
	}
	if g.Stats()["failures"] != 0 {
		t.Error(g.Stats())
	}
}

func TestLargeIdentifiersAreNotRounded(t *testing.T) {
	g := testGateway(t, config(chat), func(req *http.Request) (*http.Response, error) {
		blob, _ := io.ReadAll(req.Body)
		if !strings.Contains(string(blob), "18446744073709551615") {
			t.Fatalf("number changed %s", blob)
		}
		return upstreamReply(200, string(blob)), nil
	})
	w := send(g, "/v1/chat/completions", scoped, `{"sample":18446744073709551615}`)
	if !json.Valid(w.Body.Bytes()) || !strings.Contains(w.Body.String(), "18446744073709551615") {
		t.Fatal(w.Body)
	}
}
