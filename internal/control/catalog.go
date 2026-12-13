// Package control owns the management API and the persisted deployment history.
// All records are private by default. Only the state projection goes to the UI.
package control

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Stephen2974/relay-switch/internal/gateway"
	"github.com/Stephen2974/relay-switch/internal/profiles"
	"github.com/Stephen2974/relay-switch/internal/remote"
)

type server struct {
	remote.Server
	Local    bool               `json:"local,omitempty"`
	Bindings map[string]binding `json:"bindings"`
	Enabled  bool               `json:"enabled"`
	Deployed bool               `json:"deployed"`
}
type binding struct {
	ProfileID    string       `json:"profileId"`
	DeploymentID string       `json:"deploymentId"`
	Key          *gateway.Key `json:"key"`
	Revision     string       `json:"revision,omitempty"`
	LocalPort    int          `json:"localPort,omitempty"`
}

// A remote Agent always uses the server's tunnel port. Local Agent files
// instead contain the listener port in effect at the time of deployment.
func (b binding) portMismatch(local bool, port int) bool {
	return local && b.Key != nil && b.LocalPort != port
}

type eventInfo struct {
	BatchID     string   `json:"batchId,omitempty"`
	ID          string   `json:"id"`
	ServerID    string   `json:"serverId"`
	ServerName  string   `json:"serverName"`
	ProfileID   string   `json:"profileId"`
	ProfileName string   `json:"profileName"`
	Agent       string   `json:"agent"`
	Time        string   `json:"time"`
	Action      string   `json:"action"`
	Paths       []string `json:"paths"`
}
type event struct {
	eventInfo
	Before   map[string]*string `json:"before,omitempty"`
	After    map[string]*string `json:"after,omitempty"`
	Previous *binding           `json:"previous"`
	// An explicit trim may have dropped the actual pre-Relay baseline.
	Truncated bool `json:"truncated,omitempty"`
	// A manually truncated chain may still have to reactivate a managed
	// credential in Before. This terminal binding has no prior deployment.
	RestoreGateway *binding `json:"restoreGateway,omitempty"`
}

func (e event) restoreBinding() *binding {
	if e.Previous != nil {
		return e.Previous
	}
	return e.RestoreGateway
}

type database struct {
	Presets   []preset           `json:"presets"`
	Servers   []server           `json:"servers"`
	Profiles  []profiles.Profile `json:"profiles"`
	Providers []gateway.Provider `json:"providers"`
	Routes    []gateway.Route    `json:"routes"`
	Keys      []gateway.Key      `json:"keys"`
	History   []event            `json:"history"`
	Pending   *event             `json:"pending"`
}

func empty() *database {
	return &database{Servers: []server{}, Profiles: []profiles.Profile{}, Providers: []gateway.Provider{}, Routes: []gateway.Route{}, Keys: []gateway.Key{}, History: []event{}}
}

// Snapshots used by the inference server remain immutable. Nested targets, keys,
// backup file contents and previous bindings are immutable after insertion.
func (d *database) clone() *database {
	next := *d
	next.Presets = slices.Clone(d.Presets)
	next.Servers = slices.Clone(d.Servers)
	for i, s := range d.Servers {
		next.Servers[i].Bindings = maps.Clone(s.Bindings)
	}
	next.Profiles = slices.Clone(d.Profiles)
	next.Providers = slices.Clone(d.Providers)
	next.Routes = slices.Clone(d.Routes)
	next.Keys = slices.Clone(d.Keys)
	next.History = slices.Clone(d.History)
	return &next
}

type problem struct {
	status  int
	message string
}

func (p problem) Error() string { return p.message }
func bad(msg string) error      { return problem{400, msg} }
func conflict(msg string) error { return problem{409, msg} }

var (
	missing            = problem{404, "找不到对应的记录，请刷新后重试。"}
	invalid            = problem{422, "请检查输入的名称、地址、端口和模型标识。"}
	pendingIssue       = problem{409, "请先处理中断的切换。"}
	hostPattern        = regexp.MustCompile(`^[a-zA-Z0-9._:-]{1,253}$`)
	fingerprintPattern = regexp.MustCompile(`^SHA256:[a-zA-Z0-9+/]{43}$`)
	aliasPattern       = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,64}$`)
	modelPattern       = regexp.MustCompile(`^[a-zA-Z0-9._:/@+-]{1,200}$`)
	geminiPattern      = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,200}$`)
)

func now() string { return time.Now().UTC().Format(time.RFC3339) }
func id() string  { b := make([]byte, 16); rand.Read(b); return hex.EncodeToString(b) }
func secret() string {
	b := make([]byte, 36)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
func validName(name string) bool {
	return strings.TrimSpace(name) != "" && utf8.RuneCountInString(name) <= 80 && strings.IndexFunc(name, unicode.IsControl) < 0
}
func validHost(host string, port int) bool {
	return hostPattern.MatchString(host) && port > 0 && port <= 65535
}

// [1m] is a Claude Code client hint, not an upstream model identifier.
func validAgentModel(agent, model string) bool {
	if agent == "claude" && len(model) <= 200 {
		model = strings.TrimSuffix(model, "[1m]")
	}
	return modelPattern.MatchString(model)
}

func lookup[T any](items []T, match func(T) bool) *T {
	for i, v := range items {
		if match(v) {
			return &items[i]
		}
	}
	return nil
}

func (d *database) server(id string) *server {
	return lookup(d.Servers, func(v server) bool { return v.ID == id })
}
func (d *database) profile(id string) *profiles.Profile {
	return lookup(d.Profiles, func(v profiles.Profile) bool { return v.ID == id })
}
func (d *database) provider(id string) *gateway.Provider {
	return lookup(d.Providers, func(v gateway.Provider) bool { return v.ID == id })
}
func (d *database) route(id string) *gateway.Route {
	return lookup(d.Routes, func(v gateway.Route) bool { return v.ID == id })
}
func (d *database) history(id string) *event {
	return lookup(d.History, func(v event) bool { return v.ID == id })
}

func (d *database) gatewayConfig(localID string, port int) *gateway.Config {
	cfg := &gateway.Config{Providers: d.Providers, Routes: d.Routes, Keys: slices.Clone(d.Keys)}
	for _, s := range d.Servers {
		if s.Local && s.ID != localID {
			continue
		}
		for _, b := range s.Bindings {
			// A stale local credential may be sent to a different program on
			// the old port. Never authorize it on the new listener. Port zero
			// is used only to detect managed credentials during import.
			if b.Key != nil && (port == 0 || !b.portMismatch(s.Local, port)) {
				cfg.Keys = append(cfg.Keys, *b.Key)
			}
		}
	}
	return cfg
}

// Live dependencies include the undo chain but not already reverted deployments.
func (d *database) walk(fn func(*server, string, binding) error) error {
	records := make(map[string]*event, len(d.History))
	for i, h := range d.History {
		records[h.ID] = &d.History[i]
	}
	for i, s := range d.Servers {
		for agent, b := range s.Bindings {
			for steps := 0; ; steps++ {
				if steps > len(records) {
					return conflict("回滚记录异常，请恢复保险库备份。")
				}
				if err := fn(&d.Servers[i], agent, b); err != nil {
					return err
				}
				h := records[b.DeploymentID]
				if b.DeploymentID == "" || h == nil || h.restoreBinding() == nil {
					break
				}
				b = *h.restoreBinding()
			}
		}
	}
	return nil
}

func (d *database) validate() error {
	for _, p := range d.Presets {
		if len(p.Picks) == 0 {
			return bad("请至少选择一个 Agent 的配置。")
		}
		for agent, id := range p.Picks {
			profile := d.profile(id)
			if profile == nil || profile.Agent != agent {
				return conflict("方案「" + p.Name + "」仍在使用此配置，请先调整方案。")
			}
		}
	}
	groups := map[string]bool{}
	for _, r := range d.Routes {
		if !aliasPattern.MatchString(r.Name) || len(r.Targets) == 0 || len(r.Targets) > 32 || (r.Strategy != "priority" && r.Strategy != "round_robin") {
			return invalid
		}
		for i, t := range r.Targets {
			p := d.provider(t.ProviderID)
			if p == nil {
				return conflict("路由组依赖此供应商。")
			}
			if !modelPattern.MatchString(t.Model) {
				return invalid
			}
			gemini := p.Protocol == "gemini"
			if gemini && !geminiPattern.MatchString(t.Model) {
				return bad("Gemini 模型名无需 models/ 前缀。")
			}
			if i > 0 && groups[r.ID] != gemini {
				return conflict("Gemini 原生路由不能混用其他协议。")
			}
			groups[r.ID] = gemini
		}
	}
	for _, p := range d.Profiles {
		switch p.Mode {
		case "direct":
			v := d.provider(p.ProviderID)
			if v == nil || v.Protocol != profiles.Protocols[p.Agent] || !validAgentModel(p.Agent, p.Model) {
				return conflict("直连配置需要同协议的供应商和模型名称。")
			}
		case "gateway":
			if g, ok := groups[p.RouteID]; !ok || g != (p.Agent == "gemini") {
				return conflict("请选择与 Agent 兼容的路由组。")
			}
		case "custom":
		default:
			return invalid
		}
	}
	for _, k := range d.Keys {
		if k.RouteID != "*" && d.route(k.RouteID) == nil {
			return conflict("请先撤销引用此路由组的网关密钥。")
		}
	}
	return d.walk(func(_ *server, agent string, b binding) error {
		if p := d.profile(b.ProfileID); p == nil || p.Agent != agent {
			return conflict("当前工作区或切换备份仍在使用此配置。")
		}
		if b.Key != nil {
			if g, ok := groups[b.Key.RouteID]; !ok || g != (agent == "gemini") {
				return conflict("当前工作区或切换备份仍在使用此路由。")
			}
		}
		return nil
	})
}

func sameIdentity(a, b remote.Server) bool {
	return strings.EqualFold(a.Host, b.Host) && a.Port == b.Port && a.Username == b.Username && a.Fingerprint == b.Fingerprint
}

func (d *database) saveServer(s remote.Server) error {
	s.Username = strings.TrimSpace(s.Username)
	s.Host = strings.TrimSpace(s.Host)
	if !validName(s.Username) || !validHost(s.Host, s.Port) || !fingerprintPattern.MatchString(s.Fingerprint) {
		return invalid
	}
	if s.TunnelPort < 1024 || s.TunnelPort > 65535 {
		return bad("隧道端口需在 1024–65535 之间。")
	}
	old := d.server(s.ID)
	if old == nil || old.Local {
		return missing
	}
	changed := !sameIdentity(old.Server, s)
	if d.Pending != nil && (d.Pending.ServerID != s.ID || changed || old.TunnelPort != s.TunnelPort || old.Name != s.Name) {
		return conflict("中断恢复期间只能修改目标服务器的认证信息。")
	}
	if changed && old.Deployed {
		return conflict("此服务器已有切换记录。请另行添加服务器，以免将备份恢复到其他主机。")
	}
	if old.TunnelPort != s.TunnelPort {
		err := d.walk(func(srv *server, _ string, b binding) error {
			if srv.ID == s.ID && b.Key != nil {
				return conflict("请先回滚使用网关的配置，再更换隧道端口。")
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	for _, other := range d.Servers {
		if other.ID != s.ID && sameIdentity(s, other.Server) {
			return conflict("这个 SSH 账号已经添加。")
		}
	}
	switch s.Auth {
	case "password":
		if !changed && s.Password == "" {
			s.Password = old.Password
		}
		if s.Password == "" {
			return bad("请填写 SSH 密码。变更主机或用户名后须重新填写。")
		}
		s.KeyPath = ""
		s.Passphrase = ""
	case "key":
		s.Password = ""
		if !changed && s.KeyPath == old.KeyPath && s.Passphrase == "" {
			s.Passphrase = old.Passphrase
		}
		if strings.TrimSpace(s.KeyPath) == "" || strings.HasPrefix(strings.ReplaceAll(s.KeyPath, `\`, "/"), "//") {
			return bad("请输入本机私钥路径。")
		}
	case "agent":
		s.Password = ""
		s.Passphrase = ""
		s.KeyPath = ""
	default:
		return invalid
	}
	if len(s.Password) > 4096 || len(s.Passphrase) > 4096 || len(s.KeyPath) > 2048 {
		return invalid
	}
	old.Server = s
	old.Enabled = old.Enabled && !changed
	return nil
}

func validateProvider(p *gateway.Provider, old gateway.Provider) error {
	p.BaseURL = strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	u, err := url.Parse(p.BaseURL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Port() == "0" || strings.ContainsAny(p.BaseURL, "?#\\") ||
		len(p.BaseURL) > 1024 || strings.IndexFunc(p.BaseURL, unicode.IsSpace) >= 0 ||
		!(u.Scheme == "https" || (u.Scheme == "http" && slices.Contains([]string{"localhost", "127.0.0.1", "::1"}, u.Hostname()))) {
		return bad("请输入不含账号及参数的 HTTPS 基础地址，本机回环地址可以使用 HTTP。")
	}
	p.APIKey = strings.TrimSpace(p.APIKey)
	if p.APIKey == "" && p.BaseURL == old.BaseURL {
		p.APIKey = old.APIKey
	}
	if p.APIKey == "" || len(p.APIKey) > 8192 || strings.IndexFunc(p.APIKey, func(r rune) bool { return r < '!' || r > '~' }) >= 0 {
		return bad("请填写有效 API Key。修改基础地址时需要重新输入。")
	}
	if !slices.Contains([]string{"openai", "chat", "anthropic", "gemini"}, p.Protocol) {
		return invalid
	}
	return nil
}

// save only decodes the public input type, never internal bindings or backups.
func (d *database) save(section string, body []byte) (string, error) {
	var meta struct{ ID, Name string }
	if json.Unmarshal(body, &meta) != nil {
		return "", invalid
	}
	meta.Name = strings.TrimSpace(meta.Name)
	if !validName(meta.Name) {
		return "", invalid
	}
	fresh := meta.ID == ""
	if fresh {
		meta.ID = id()
	}
	dup := func(ident, name string) bool { return ident != meta.ID && strings.EqualFold(name, meta.Name) }
	duplicate := conflict("名称已存在，请更换名称。")
	switch section {
	case "presets":
		var p preset
		if json.Unmarshal(body, &p) != nil {
			return "", invalid
		}
		for _, v := range d.Presets {
			if dup(v.ID, v.Name) {
				return "", duplicate
			}
		}
		if fresh {
			d.Presets = append(d.Presets, preset{ID: meta.ID})
		}
		old := d.preset(meta.ID)
		if old == nil {
			return "", missing
		}
		p.ID, p.Name = meta.ID, meta.Name
		*old = p
	case "servers":
		s := remote.Server{Port: 22, TunnelPort: 17431}
		if json.Unmarshal(body, &s) != nil {
			return "", invalid
		}
		for _, v := range d.Servers {
			if dup(v.ID, v.Name) {
				return "", duplicate
			}
		}
		if fresh {
			d.Servers = append(d.Servers, server{Server: remote.Server{ID: meta.ID}, Bindings: map[string]binding{}})
		}
		s.ID, s.Name = meta.ID, meta.Name
		if err := d.saveServer(s); err != nil {
			return "", err
		}
	case "providers":
		var p gateway.Provider
		if json.Unmarshal(body, &p) != nil {
			return "", invalid
		}
		for _, v := range d.Providers {
			if dup(v.ID, v.Name) {
				return "", duplicate
			}
		}
		if fresh {
			d.Providers = append(d.Providers, gateway.Provider{ID: meta.ID})
		}
		old := d.provider(meta.ID)
		if old == nil {
			return "", missing
		}
		p.ID, p.Name = meta.ID, meta.Name
		if err := validateProvider(&p, *old); err != nil {
			return "", err
		}
		*old = p
	case "profiles":
		var p profiles.Profile
		if json.Unmarshal(body, &p) != nil {
			return "", invalid
		}
		for _, v := range d.Profiles {
			if p.Agent == v.Agent && dup(v.ID, v.Name) {
				return "", duplicate
			}
		}
		if fresh {
			d.Profiles = append(d.Profiles, profiles.Profile{ID: meta.ID})
		}
		old := d.profile(meta.ID)
		if old == nil {
			return "", missing
		}
		if !fresh && old.Agent == p.Agent {
			var raw struct{ Config, AuthConfig *string }
			if json.Unmarshal(body, &raw) != nil {
				return "", invalid
			}
			if raw.Config == nil {
				p.Config = old.Config
			}
			if raw.AuthConfig == nil {
				p.AuthConfig = old.AuthConfig
			}
		}
		p.Name, p.ID = meta.Name, meta.ID
		if p.Mode != "direct" {
			p.ProviderID = ""
			p.Model = ""
		}
		if p.Mode != "gateway" {
			p.RouteID = ""
		}
		if err := profiles.Validate(p); err != nil {
			return "", err
		}
		*old = p
	case "routes":
		var r gateway.Route
		if json.Unmarshal(body, &r) != nil {
			return "", invalid
		}
		for _, v := range d.Routes {
			if dup(v.ID, v.Name) {
				return "", duplicate
			}
		}
		if fresh {
			d.Routes = append(d.Routes, gateway.Route{ID: meta.ID})
		}
		old := d.route(meta.ID)
		if old == nil {
			return "", missing
		}
		r.ID, r.Name = meta.ID, meta.Name
		*old = r
	default:
		return "", missing
	}
	return meta.ID, d.validate()
}

func (d *database) remove(section, ref string) error {
	if ref == "" {
		return missing
	}
	switch section {
	case "presets":
		if d.preset(ref) == nil {
			return missing
		}
		d.Presets = slices.DeleteFunc(d.Presets, func(p preset) bool { return p.ID == ref })
	case "servers":
		if srv := d.server(ref); srv == nil || srv.Local {
			return missing
		}
		d.Servers = slices.DeleteFunc(d.Servers, func(s server) bool { return s.ID == ref })
		d.History = slices.DeleteFunc(d.History, func(h event) bool { return h.ServerID == ref })
	case "profiles":
		if d.profile(ref) == nil {
			return missing
		}
		d.Profiles = slices.DeleteFunc(d.Profiles, func(p profiles.Profile) bool { return p.ID == ref })
	case "providers":
		if d.provider(ref) == nil {
			return missing
		}
		d.Providers = slices.DeleteFunc(d.Providers, func(p gateway.Provider) bool { return p.ID == ref })
	case "routes":
		if d.route(ref) == nil {
			return missing
		}
		d.Routes = slices.DeleteFunc(d.Routes, func(r gateway.Route) bool { return r.ID == ref })
	case "keys":
		n := len(d.Keys)
		d.Keys = slices.DeleteFunc(d.Keys, func(k gateway.Key) bool { return k.ID == ref })
		if len(d.Keys) == n {
			return missing
		}
	default:
		return missing
	}
	return d.validate()
}

func statusOf(err error) int {
	var p problem
	if errors.As(err, &p) {
		return p.status
	}
	return 400
}
