// Package gateway serves only the inference API. It has no access to the
// management endpoints, the encrypted vault, or SSH credentials.
package gateway

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"math"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

type Config struct {
	Providers []Provider `json:"providers"`
	Routes    []Route    `json:"routes"`
	Keys      []Key      `json:"keys"`
}

type Provider struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	BaseURL  string `json:"baseUrl"`
	APIKey   string `json:"apiKey"`
}

type Route struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Strategy string   `json:"strategy"`
	Targets  []Target `json:"targets"`
}

type Target struct {
	ProviderID string `json:"providerId"`
	Model      string `json:"model"`
}

type Key struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	RouteID string `json:"routeId"`
	Token   string `json:"token"`
	Created string `json:"created"`
}

type Gateway struct {
	getConfig func() *Config
	client    *http.Client
	mu        sync.Mutex
	state     *runtimeState
}

// A lock or reset cancels outstanding calls and swaps in a fresh state.
// Late completions operate only on their original, no longer visible state.
type runtimeState struct {
	ctx                        context.Context
	cancel                     context.CancelFunc
	mu                         sync.Mutex
	requests, active, failures int
	inputTokens, outputTokens  int64
	events                     []object
	cursor                     map[rotation]int
	cooldowns                  map[Target]time.Time
	pins                       map[digest]digest
	pinOrder                   []digest
}

type rotation struct{ route, client, operation string }
type digest = [sha256.Size]byte

func hash(fields ...string) digest {
	data, _ := json.Marshal(fields)
	return sha256.Sum256(data)
}

// New takes a function returning an immutable snapshot, or nil when locked.
func New(getConfig func() *Config) *Gateway {
	dialer := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		DialContext: dialer.DialContext, ForceAttemptHTTP2: true,
		TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 180 * time.Second,
		IdleConnTimeout: 90 * time.Second, MaxIdleConns: 64, MaxIdleConnsPerHost: 8,
		DisableCompression: true, // never consult env proxies or auto-decompress large bodies
	}
	g := &Gateway{
		getConfig: getConfig,
		client: &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
	}
	g.Reset()
	return g
}

func (g *Gateway) current() *runtimeState {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.state
}

func (g *Gateway) Reset() {
	ctx, cancel := context.WithCancel(context.Background())
	g.mu.Lock()
	if g.state != nil {
		g.state.cancel()
	}
	g.state = &runtimeState{
		ctx: ctx, cancel: cancel, cursor: make(map[rotation]int),
		cooldowns: make(map[Target]time.Time), pins: make(map[digest]digest),
	}
	g.mu.Unlock()
	g.client.CloseIdleConnections()
}

func (g *Gateway) Close() {
	g.Reset()
	g.current().cancel()
}

func (g *Gateway) Stats() map[string]any {
	s := g.current()
	s.mu.Lock()
	defer s.mu.Unlock()
	cooldowns := []object{}
	now := time.Now()
	for target, until := range s.cooldowns {
		if !now.Before(until) {
			delete(s.cooldowns, target)
			continue
		}
		cooldowns = append(cooldowns, object{"providerId": target.ProviderID, "model": target.Model,
			"seconds": int(math.Ceil(until.Sub(now).Seconds()))})
	}
	events := make([]object, len(s.events))
	for i, e := range s.events {
		events[len(events)-i-1] = clone(e)
	}
	return object{
		"requests": s.requests, "active": s.active, "failures": s.failures,
		"inputTokens": s.inputTokens, "outputTokens": s.outputTokens,
		"events": events, "cooldowns": cooldowns,
	}
}

type upstream struct {
	Provider
	model string
}

func (u upstream) identity() digest {
	return hash(u.ID, u.BaseURL, u.APIKey, u.model)
}

func (s *runtimeState) remember(token string, u upstream, response object) {
	id := text(response["id"])
	if u.Protocol != responses || id == "" || len(id) > 512 {
		return
	}
	key := hash(token, id)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.pins[key]; ok {
		s.pinOrder = slices.DeleteFunc(s.pinOrder, func(k digest) bool { return k == key })
	}
	if len(s.pinOrder) >= 1024 {
		delete(s.pins, s.pinOrder[0])
		s.pinOrder = s.pinOrder[1:]
	}
	s.pinOrder = append(s.pinOrder, key)
	s.pins[key] = u.identity()
}

func (s *runtimeState) reserve(route Route, ep endpoint, choices []upstream, token, previous string) ([]upstream, *problem) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if previous != "" {
		// A stateful Responses follow-up must not leak its ID to a different
		// account, even on failover or after editing a provider.
		pinned, known := s.pins[hash(token, previous)]
		choices = slices.DeleteFunc(choices, func(u upstream) bool {
			return u.Protocol != responses || (known && pinned != u.identity())
		})
		if !known && len(choices) == 0 {
			return nil, &problem{400, "previous_response_id 需要原生 Responses 上游"}
		}
		if len(choices) != 1 {
			return nil, &problem{409, "无法确定原会话的上游，请改用完整对话历史"}
		}
	} else if route.Strategy == "round_robin" {
		key := rotation{route.ID, ep.client, ep.operation}
		index := s.cursor[key] % len(choices)
		s.cursor[key] = index + 1
		choices = append(choices[index:], choices[:index]...)
	}
	s.requests++
	s.active++
	return choices, nil
}

func (s *runtimeState) finish(success bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.active--
	if !success {
		s.failures++
	}
}

func (s *runtimeState) cooldown(target Target) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if until, ok := s.cooldowns[target]; ok {
		if d := time.Until(until); d > 0 {
			return int(math.Ceil(d.Seconds()))
		}
		delete(s.cooldowns, target)
	}
	return 0
}

func (s *runtimeState) record(route string, u upstream, start time.Time, out outcome) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.events) >= 100 {
		s.events = s.events[1:]
	}
	s.events = append(s.events, object{
		"time":  time.Now().UTC().Format(time.RFC3339Nano),
		"route": route, "provider": u.Name, "model": u.model,
		"latencyMs": time.Since(start).Round(time.Millisecond).Milliseconds(), "status": out.status,
	})
	s.inputTokens += out.usage.input
	s.outputTokens += out.usage.output
	if out.retry > 0 {
		s.cooldowns[Target{u.ID, u.model}] = time.Now().Add(time.Duration(out.retry) * time.Second)
	}
}

// Reject conflicting credentials instead of guessing which one to use.
func credential(r *http.Request, client string) string {
	tokens := append([]string{}, r.Header.Values("X-Api-Key")...)
	tokens = append(tokens, r.Header.Values("X-Goog-Api-Key")...)
	if client == gemini {
		tokens = append(tokens, r.URL.Query()["key"]...)
	}
	for _, header := range r.Header.Values("Authorization") {
		scheme, value, ok := strings.Cut(header, " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") {
			return ""
		}
		tokens = append(tokens, strings.TrimSpace(value))
	}
	if len(tokens) == 0 {
		return ""
	}
	for _, t := range tokens[1:] {
		if t != tokens[0] {
			return ""
		}
	}
	return tokens[0]
}

func scopeOf(cfg *Config, token string) string {
	if cfg == nil || token == "" {
		return ""
	}
	scope := ""
	for _, k := range cfg.Keys {
		if subtle.ConstantTimeCompare([]byte(k.Token), []byte(token)) == 1 {
			scope = k.RouteID
		}
	}
	return scope
}

func (cfg *Config) route(scope, alias string) (Route, bool) {
	for _, r := range cfg.Routes {
		if (scope == "*" && (r.Name == alias || "group/"+r.Name == alias)) || (scope != "*" && scope == r.ID) {
			return r, true
		}
	}
	return Route{}, false
}

func (cfg *Config) candidates(route Route, ep endpoint) []upstream {
	providers := make(map[string]Provider, len(cfg.Providers))
	for _, p := range cfg.Providers {
		providers[p.ID] = p
	}
	var choices []upstream
	for _, target := range route.Targets {
		p, ok := providers[target.ProviderID]
		if !ok || (p.Protocol == gemini) != (ep.client == gemini) {
			continue
		}
		if ep.operation != "" && p.Protocol != ep.client {
			continue
		}
		choices = append(choices, upstream{p, target.Model})
	}
	return choices
}

func (cfg *Config) models(ep endpoint, scope string) object {
	list := []object{}
	for _, r := range cfg.Routes {
		if (scope != "*" && scope != r.ID) || len(cfg.candidates(r, ep)) == 0 {
			continue
		}
		if ep.client == gemini {
			list = append(list, object{"name": "models/" + r.Name, "displayName": r.Name,
				"supportedGenerationMethods": []string{"countTokens", "generateContent", "streamGenerateContent"}})
		} else {
			list = append(list, object{"id": r.Name, "object": "model", "created": 0, "owned_by": "relay"})
		}
	}
	if ep.client == gemini {
		return object{"models": list}
	}
	return object{"object": "list", "data": list}
}
