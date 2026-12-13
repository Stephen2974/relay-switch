package control

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Stephen2974/relay-switch/internal/device"
	"github.com/Stephen2974/relay-switch/internal/gateway"
	"github.com/Stephen2974/relay-switch/internal/remote"
)

type input struct {
	RestoreAgent                                                                              string
	ID, Password, Host, ServerID, ProfileID, PreviewID, PresetID, Label, RouteID, Name, Agent string
	Port, Keep                                                                                int
	Enabled                                                                                   *bool
	Discard, All, IncludeAuth, Remember                                                       bool
	Quick                                                                                     *choice
}

// Response is returned through the native window's private Wails binding.
// There is no TCP listener for operations on the vault or agent files.
type Response struct {
	Status int            `json:"status"`
	Data   map[string]any `json:"data"`
}

func reply(data object, err error) Response {
	if err != nil {
		return Response{statusOf(err), object{"detail": err.Error()}}
	}
	if data == nil {
		data = object{"ok": true}
	}
	return Response{200, data}
}

func (s *Service) Call(ctx context.Context, path, raw string) Response {
	if len(raw) > 4<<20 {
		return reply(nil, problem{413, "请求超过 4 MiB。"})
	}
	body := []byte(raw)
	in := input{Port: 22}
	if !jsontext.Value(body).IsValid() || len(raw) == 0 || raw[0] != '{' || json.Unmarshal(body, &in) != nil {
		return reply(nil, invalid)
	}
	if path == "lock" {
		s.interruptLookup()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return reply(nil, problem{503, "应用正在退出。"})
	}
	if err := ctx.Err(); err != nil {
		return reply(nil, conflict("操作已取消。"))
	}
	switch path {
	case "workspaces/connect", "servers/check", "servers/probe", "providers/models", "inspect", "preview", "profiles/capture":
		var release func()
		ctx, release = s.lookupContext(ctx)
		defer release()
	}
	dir := filepath.Dir(s.path)
	switch path {
	case "state":
		out := s.state()
		out["rememberAvailable"] = device.Supported
		out["remembered"] = device.Saved(dir)
		return reply(out, nil)
	case "unlock":
		if n := utf8.RuneCountInString(in.Password); n < 8 || n > 1024 {
			return reply(nil, bad("主密码长度应为 8 到 1024 个字符。"))
		}
		if err := s.unlock(ctx, in.Password); err != nil {
			return reply(nil, err)
		}
		if in.Remember && device.Supported {
			if err := device.Remember(dir, in.Password); err != nil {
				return reply(object{"warning": "已解锁，但无法将密码保存到此设备。"}, nil)
			}
		} else if device.Supported {
			if err := device.Forget(dir); err != nil {
				return reply(object{"warning": "已解锁，但未能删除设备上保存的凭据。"}, nil)
			}
		}
		return reply(nil, nil)
	case "inspect":
		if s.data == nil {
			// Discovery before the first setup exposes no vault contents. Once a
			// vault exists, locking it must also hide live configuration metadata.
			if _, err := os.Lstat(s.path); !os.IsNotExist(err) {
				return reply(nil, problem{401, "请先解锁保险库。"})
			}
		}
		if in.ServerID != s.activeID {
			return reply(nil, wrongPlace)
		}
		s.scan(ctx)
		return reply(s.workspace(), nil)
	}
	if s.data == nil {
		return reply(nil, problem{401, "请先解锁保险库。"})
	}
	if path == "lock" {
		err := device.Forget(dir)
		s.lock()
		if err != nil && device.Supported {
			return reply(nil, bad("已锁定，但未能移除本机自动解锁凭据。"))
		}
		return reply(nil, nil)
	}
	if path == "device/forget" {
		return reply(nil, device.Forget(dir))
	}
	if s.data.Pending != nil && path != "recover" && path != "servers/save" && path != "servers/check" && path != "workspaces/connect" && path != "workspaces/local" {
		return reply(nil, pendingIssue)
	}
	return reply(s.action(ctx, path, in, body))
}

// AutoUnlock runs only once before the application opens its window. A stale
// device key must never cause silent creation of a replacement vault.
func (s *Service) AutoUnlock(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := os.Lstat(s.path); err != nil || !device.Supported || s.closed {
		return
	}
	password, err := device.Load(filepath.Dir(s.path))
	if err == nil && password != "" {
		_ = s.unlock(ctx, password)
	}
}

func (s *Service) action(ctx context.Context, path string, in input, body []byte) (object, error) {
	switch path {
	case "workspaces/connect":
		return nil, s.connect(ctx, in.ServerID)
	case "workspaces/local":
		s.disconnect()
		s.scan(ctx)
		return nil, nil
	case "profiles/capture":
		return s.capture(ctx, in)
	case "servers/probe":
		if !validHost(in.Host, in.Port) {
			return nil, invalid
		}
		fingerprint, err := remote.Probe(ctx, in.Host, in.Port)
		if err != nil {
			return nil, conflict(err.Error())
		}
		return object{"fingerprint": fingerprint}, nil
	case "servers/check":
		srv := s.data.server(in.ID)
		if srv == nil || srv.Local {
			return nil, missing
		}
		delete(s.checked, srv.ID)
		if err := remote.Check(ctx, srv.Server); err != nil {
			return nil, conflict(err.Error())
		}
		s.checked[srv.ID] = true
		return nil, nil
	case "servers/tunnel":
		if in.Enabled == nil {
			return nil, invalid
		}
		return nil, s.tunnel(ctx, in.ID, *in.Enabled)
	case "providers/models":
		provider := s.data.provider(in.ID)
		if provider == nil {
			return nil, missing
		}
		models, err := discover(ctx, *provider)
		return object{"models": models}, err
	case "profiles/read":
		profile := s.data.profile(in.ID)
		if profile == nil {
			return nil, missing
		}
		return object{"config": profile.Config, "authConfig": profile.AuthConfig}, nil
	case "keys/create":
		if !validName(in.Label) {
			return nil, invalid
		}
		if in.RouteID != "*" && s.data.route(in.RouteID) == nil {
			return nil, missing
		}
		next := s.data.clone()
		k := gateway.Key{ID: id(), Token: "rly-" + secret(), RouteID: in.RouteID, Label: in.Label, Created: now()}
		next.Keys = append(next.Keys, k)
		if err := s.commit(next); err != nil {
			return nil, err
		}
		return object{"token": k.Token}, nil
	case "preview":
		return s.preview(ctx, in)
	case "switch":
		return nil, s.deploy(ctx, in.PreviewID)
	case "rollback":
		return nil, s.rollback(ctx, in.ID, in.All)
	case "history/trim":
		return s.trimHistory(in.ServerID, in.Keep)
	case "recover":
		return nil, s.recover(ctx, in.Discard)
	}
	if section, ok := strings.CutSuffix(path, "/save"); ok {
		return s.save(section, body)
	}
	if section, ok := strings.CutSuffix(path, "/delete"); ok {
		return nil, s.remove(section, in.ID)
	}
	return nil, missing
}

// Only an explicit user action issues a GET to the configured provider. Never
// allow discovery to relay cookies, follow redirects, or read arbitrary URLs.
func discover(ctx context.Context, p gateway.Provider) ([]string, error) {
	if err := validateProvider(&p, p); err != nil {
		return nil, err
	}
	base := strings.TrimRight(p.BaseURL, "/")
	suffix := "/models"
	switch p.Protocol {
	case "gemini":
		if !strings.HasSuffix(base, "/v1") && !strings.HasSuffix(base, "/v1beta") && !strings.HasSuffix(base, "/v1alpha") {
			base += "/v1beta"
		}
		suffix += "?pageSize=1000"
	case "anthropic":
		if !strings.HasSuffix(base, "/v1") {
			base += "/v1"
		}
		suffix += "?limit=1000"
	default:
		if strings.Count(base, "/") == 2 {
			base += "/v1"
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+suffix, nil)
	if err != nil {
		return nil, invalid
	}
	switch p.Protocol {
	case "gemini":
		req.Header.Set("X-Goog-Api-Key", p.APIKey)
	case "anthropic":
		req.Header.Set("X-Api-Key", p.APIKey)
		req.Header.Set("Anthropic-Version", "2023-06-01")
	default:
		req.Header.Set("Authorization", "Bearer "+p.APIKey)
	}
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 12 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return nil, bad("无法获取模型，请检查基础地址和网络或手动填写。")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, bad(fmt.Sprintf("模型列表请求返回 HTTP %d，可手动填写模型 ID。", res.StatusCode))
	}
	var payload struct {
		Data   []struct{ ID string }
		Models []struct{ Name string }
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil || json.Unmarshal(b, &payload) != nil {
		return nil, bad("无法解析供应商模型列表，请手动填写。")
	}
	ids := []string{}
	seen := map[string]bool{}
	add := func(v string) {
		if modelPattern.MatchString(v) && !seen[v] && len(ids) < 1000 {
			ids = append(ids, v)
			seen[v] = true
		}
	}
	for _, m := range payload.Data {
		add(m.ID)
	}
	for _, m := range payload.Models {
		add(strings.TrimPrefix(m.Name, "models/"))
	}
	return ids, nil
}
