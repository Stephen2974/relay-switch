package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	chat         = "chat"
	messages     = "anthropic"
	responses    = "openai"
	gemini       = "gemini"
	requestLimit = 32 << 20
	replyLimit   = 64 << 20
	readTimeout  = 180 * time.Second
)

type endpoint struct {
	client    string
	operation string
	alias     string
	list      bool
}

func parseEndpoint(method, path string) (endpoint, bool) {
	if method == http.MethodGet {
		switch path {
		case "/v1/models":
			return endpoint{client: responses, list: true}, true
		case "/v1beta/models":
			return endpoint{client: gemini, list: true}, true
		}
	}
	if method != http.MethodPost {
		return endpoint{}, false
	}
	switch path {
	case "/v1/chat/completions":
		return endpoint{client: chat}, true
	case "/v1/messages", "/v1/messages/count_tokens":
		return endpoint{client: messages, operation: strings.TrimPrefix(path, "/v1/messages")}, true
	case "/v1/responses", "/v1/responses/input_tokens", "/v1/responses/compact":
		return endpoint{client: responses, operation: strings.TrimPrefix(path, "/v1/responses")}, true
	}
	for _, prefix := range []string{"/v1beta/models/", "/v1/models/"} {
		if model, ok := strings.CutPrefix(path, prefix); ok {
			name, op, _ := strings.Cut(model, ":")
			if name != "" && (op == "generateContent" || op == "streamGenerateContent" || op == "countTokens") {
				return endpoint{client: gemini, operation: op, alias: name}, true
			}
		}
	}
	return endpoint{}, false
}

type problem struct {
	code    int
	message string
}

func (p problem) payload(client string) object {
	kind := map[int]string{
		400: "invalid_request_error", 401: "authentication_error", 403: "permission_error",
		404: "not_found_error", 413: "request_too_large", 429: "rate_limit_error",
	}[p.code]
	if kind == "" {
		kind = "api_error"
	}
	switch client {
	case messages:
		return object{"type": "error", "error": object{"message": p.message, "type": kind}}
	case gemini:
		return object{"error": object{"message": p.message, "code": p.code}}
	default:
		return object{"error": object{"message": p.message, "type": kind, "code": kind}}
	}
}

func writeJSON(w http.ResponseWriter, status int, payload object) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func fail(w http.ResponseWriter, client string, code int, reason string) {
	writeJSON(w, code, problem{code, reason}.payload(client))
}

var errSize = errors.New("body too large")
var errData = errors.New("invalid or nonportable data")

func readObject(r io.Reader, limit int64) (object, error) {
	raw, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, errSize
	}
	return parseObject(raw)
}

func parseObject(raw []byte) (object, error) {
	// UseNumber is important for opaque tool arguments (e.g. 64-bit IDs).
	var obj object
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if !utf8.Valid(raw) || decoder.Decode(&obj) != nil || obj == nil || decoder.Decode(new(any)) != io.EOF {
		return nil, errData
	}
	return obj, nil
}

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	ep, ok := parseEndpoint(r.Method, r.URL.Path)
	if !ok {
		fail(w, responses, 404, "不支持的网关操作")
		return
	}
	state := g.current()
	cfg := g.getConfig()
	token := credential(r, ep.client)
	if cfg == nil || state.ctx.Err() != nil {
		fail(w, ep.client, 503, "保险库已锁定")
		return
	}
	scope := scopeOf(cfg, token)
	if scope == "" {
		fail(w, ep.client, 401, "网关密钥无效")
		return
	}
	if ep.list {
		writeJSON(w, 200, cfg.models(ep, scope))
		return
	}
	body, err := readObject(r.Body, requestLimit)
	if errors.Is(err, errSize) {
		fail(w, ep.client, 413, "请求体超过 32 MiB")
		return
	}
	_, modelOK := body["model"].(string)
	stream, streamOK := body["stream"].(bool)
	if err != nil || (!modelOK && has(body, "model")) || (!streamOK && has(body, "stream")) {
		fail(w, ep.client, 400, "请求格式无效")
		return
	}
	if ep.client == gemini {
		stream = ep.operation == "streamGenerateContent"
	} else {
		ep.alias = text(body["model"])
	}
	// A slow upload cannot preserve access after a lock or revocation.
	cfg = g.getConfig()
	if cfg == nil || state.ctx.Err() != nil {
		fail(w, ep.client, 503, "保险库已锁定")
		return
	}
	if scopeOf(cfg, token) != scope {
		fail(w, ep.client, 401, "网关密钥无效")
		return
	}
	route, ok := cfg.route(scope, ep.alias)
	if !ok {
		fail(w, ep.client, 404, "找不到路由组")
		return
	}
	if ep.alias == "" {
		ep.alias = route.Name
	}
	choices := cfg.candidates(route, ep)
	if len(choices) == 0 {
		fail(w, ep.client, 400, "此操作需要路由组内有兼容协议的上游")
		return
	}
	var previous string
	if ep.client == responses && body["previous_response_id"] != nil {
		previous, ok = body["previous_response_id"].(string)
		if !ok || len(previous) > 512 {
			fail(w, ep.client, 400, "previous_response_id 无效")
			return
		}
	}
	choices, problem := state.reserve(route, ep, choices, token, previous)
	if problem != nil {
		fail(w, ep.client, problem.code, problem.message)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(state.ctx, cancel)
	defer stop()
	success := false
	defer func() { state.finish(success) }()
	call := invocation{state, route.Name, token, ep, stream, body}
	success = g.forward(w, r.WithContext(ctx), call, choices)
}

type invocation struct {
	state        *runtimeState
	route, token string
	ep           endpoint
	stream       bool
	body         object
}

type outcome struct {
	usage     usage
	status    int
	retry     int // cooldown seconds, zero for a non-retryable request
	committed bool
}

func (g *Gateway) forward(w http.ResponseWriter, r *http.Request, call invocation, choices []upstream) bool {
	client := call.ep.client
	var last, wait int
	incompatible := false
	for _, u := range choices {
		if r.Context().Err() != nil || call.state.ctx.Err() != nil || scopeOf(g.getConfig(), call.token) == "" {
			fail(w, client, 401, "网关已锁定或密钥已撤销")
			return false
		}
		if remaining := call.state.cooldown(Target{u.ID, u.model}); remaining > 0 {
			if wait == 0 || remaining < wait {
				wait = remaining
			}
			continue
		}
		b := bridge{client: client, upstream: u.Protocol, custom: make(map[string]bool)}
		req, err := outgoing(r, call, u, &b)
		if err != nil {
			incompatible = true
			continue
		}
		start := time.Now()
		result := g.attempt(w, req, call, u, &b)
		call.state.record(call.route, u, start, result)
		if result.committed {
			return result.status < 400
		}
		if call.state.ctx.Err() != nil {
			fail(w, client, 503, "保险库已锁定")
			return false
		}
		if r.Context().Err() != nil {
			return false
		}
		last = result.status
		if result.retry == 0 {
			fail(w, client, last, fmt.Sprintf("上游拒绝请求（HTTP %d），请检查模型参数", last))
			return false
		}
		if wait == 0 || result.retry < wait {
			wait = result.retry
		}
	}
	if last == 0 && incompatible {
		fail(w, client, 400, "无法转换此请求，请检查格式或使用原生协议路由")
		return false
	}
	w.Header().Set("Retry-After", strconv.Itoa(wait))
	if last == 0 {
		fail(w, client, 503, "路由组正在冷却，请稍后重试")
		return false
	}
	code := 502
	if last == 429 || last == 503 || last == 504 {
		code = last
	}
	fail(w, client, code, fmt.Sprintf("没有可用上游，最后一次响应为 HTTP %d", last))
	return false
}

var anthropicHeader = regexp.MustCompile(`^[A-Za-z0-9,._ -]+$`)

func targetURL(u upstream, operation string) (string, error) {
	base := strings.TrimRight(u.BaseURL, "/")
	parsed, err := url.Parse(base)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.ForceQuery {
		return "", errData
	}
	local := strings.EqualFold(parsed.Hostname(), "localhost") || net.ParseIP(parsed.Hostname()).IsLoopback()
	if parsed.Scheme != "https" && !(parsed.Scheme == "http" && local) {
		return "", errData
	}
	if u.Protocol == gemini {
		if !strings.HasSuffix(base, "/v1") && !strings.HasSuffix(base, "/v1beta") && !strings.HasSuffix(base, "/v1alpha") {
			base += "/v1beta"
		}
		suffix := "/models/" + url.PathEscape(strings.TrimPrefix(u.model, "models/")) + ":" + operation
		if operation == "streamGenerateContent" {
			suffix += "?alt=sse"
		}
		return base + suffix, nil
	}
	if parsed.Path == "" || (u.Protocol == messages && !strings.HasSuffix(base, "/v1")) {
		base += "/v1"
	}
	path := map[string]string{chat: "/chat/completions", responses: "/responses", messages: "/messages"}[u.Protocol]
	if path == "" {
		return "", errData
	}
	return base + path + operation, nil
}

func outgoing(in *http.Request, call invocation, u upstream, b *bridge) (*http.Request, error) {
	path, err := targetURL(u, call.ep.operation)
	if err != nil {
		return nil, err
	}
	body, err := b.request(call.body, u.model)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	// Rebuild, never clone, headers. In particular do not forward the gateway
	// key, session cookies, client-specific forwarding headers or query params.
	req, err := http.NewRequestWithContext(in.Context(), http.MethodPost, path, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Accept-Encoding", "identity")
	switch u.Protocol {
	case gemini:
		if u.APIKey != "" {
			req.Header.Set("X-Goog-Api-Key", u.APIKey)
		}
	case messages:
		if u.APIKey != "" {
			req.Header.Set("X-Api-Key", u.APIKey)
		}
		req.Header.Set("Anthropic-Version", "2023-06-01")
		if call.ep.client == messages {
			if in.URL.Query().Get("beta") == "true" {
				req.URL.RawQuery = "beta=true"
			}
			for _, name := range []string{"Anthropic-Version", "Anthropic-Beta"} {
				v := in.Header.Get(name)
				if len(v) <= 2048 && anthropicHeader.MatchString(v) {
					req.Header.Set(name, v)
				}
			}
		}
	default:
		if u.APIKey != "" {
			req.Header.Set("Authorization", "Bearer "+u.APIKey)
		}
	}
	return req, nil
}

func statusOutcome(res *http.Response) outcome {
	code := res.StatusCode
	if code < 400 {
		return outcome{status: 502, retry: 10}
	}
	delay := 0
	switch {
	case code == 401 || code == 402 || code == 403 || code == 404 || code == 408 || code == 409 || code == 429:
		delay = 30
	case code >= 500:
		delay = 10
	}
	if delay > 0 {
		value := res.Header.Get("Retry-After")
		if seconds, err := strconv.Atoi(value); err == nil {
			delay = min(300, max(1, seconds))
		} else if until, err := http.ParseTime(value); err == nil {
			delay = min(300, max(1, int(time.Until(until).Seconds())))
		}
	}
	return outcome{status: code, retry: delay}
}

// Renew the upstream inactivity timer per read, not per whole generation.
type idleReader struct {
	io.Reader
	timer *time.Timer
}

func (r idleReader) Read(buf []byte) (int, error) {
	n, err := r.Reader.Read(buf)
	if n > 0 {
		r.timer.Reset(readTimeout)
	}
	return n, err
}

func (g *Gateway) attempt(w http.ResponseWriter, req *http.Request, call invocation, u upstream, b *bridge) (out outcome) {
	out = outcome{status: 502, retry: 5}
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	timer := time.AfterFunc(readTimeout, cancel)
	defer timer.Stop()
	res, err := g.client.Do(req.WithContext(ctx))
	if err != nil {
		var netErr net.Error
		if req.Context().Err() != nil {
			out.status, out.retry = 499, 0
		} else if ctx.Err() != nil || (errors.As(err, &netErr) && netErr.Timeout()) {
			out.status = 504
		}
		return out
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return statusOutcome(res)
	}
	reader := idleReader{res.Body, timer}
	if call.stream {
		return streamReply(ctx, w, reader, call, u, b)
	}
	data, err := readObject(reader, replyLimit)
	if err != nil || data["error"] != nil || ctx.Err() != nil {
		if ctx.Err() != nil {
			out.status = 504
		}
		return out
	}
	out.usage.read(data)
	if b.client != b.upstream {
		reply := newReply(b, call.ep.alias, &out.usage)
		data, err = reply.translate(data)
		if err != nil {
			return out
		}
	} else if b.client == responses {
		call.state.remember(call.token, u, data)
	}
	if call.state.ctx.Err() != nil || ctx.Err() != nil {
		return out
	}
	out.status, out.retry, out.committed = res.StatusCode, 0, true
	writeJSON(w, res.StatusCode, data)
	return out
}
