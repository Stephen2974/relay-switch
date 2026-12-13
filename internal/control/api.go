package control

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Stephen2974/relay-switch/internal/gateway"
	"github.com/Stephen2974/relay-switch/internal/remote"
)

type input struct {
	ID        string
	Password  string
	Host      string
	Port      int
	Enabled   *bool
	ServerID  string
	ProfileID string
	PreviewID string
	Discard   bool
	Label     string
	RouteID   string
}

func reply(w http.ResponseWriter, data object, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err != nil {
		w.WriteHeader(statusOf(err))
		data = object{"detail": err.Error()}
	} else if data == nil {
		data = object{"ok": true}
	}
	_ = json.NewEncoder(w).Encode(data)
}

// Handler serves just the loopback control plane. The inference server never
// mounts this handler or forwards its cookies.
func (s *Service) Handler(port int, assets fs.FS) http.Handler {
	address := "127.0.0.1:" + strconv.Itoa(port)
	cookieName := "relay-browser-" + strconv.Itoa(port)
	var static http.Handler
	if assets != nil {
		static = http.FileServerFS(assets)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; form-action 'self'; base-uri 'none'; object-src 'none'")
		origin := r.Header.Get("Origin")
		if r.Host != address || (origin != "" && origin != "http://"+address) || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			reply(w, nil, problem{403, "仅允许本机同源访问。"})
			return
		}
		path, isAPI := strings.CutPrefix(r.URL.Path, "/api/")
		if !isAPI {
			if static == nil || (r.Method != "GET" && r.Method != "HEAD") ||
				!(r.URL.Path == "/" || r.URL.Path == "/relay.svg" || r.URL.Path == "/index.html" || strings.HasPrefix(r.URL.Path, "/assets/") && !strings.HasSuffix(r.URL.Path, "/")) {
				http.NotFound(w, r)
				return
			}
			switch {
			case strings.HasSuffix(r.URL.Path, ".svg"):
				h.Set("Content-Type", "image/svg+xml")
			case strings.HasSuffix(r.URL.Path, ".js"):
				h.Set("Content-Type", "text/javascript; charset=utf-8")
			case strings.HasSuffix(r.URL.Path, ".css"):
				h.Set("Content-Type", "text/css; charset=utf-8")
			}
			static.ServeHTTP(w, r)
			return
		}
		session := r.Header.Get("X-Relay-Session")
		cookie := ""
		if c, err := r.Cookie(cookieName); err == nil {
			cookie = c.Value
		}
		if r.Method == "GET" && path == "state" {
			s.mu.Lock()
			state := s.state(s.valid(session, cookie))
			s.mu.Unlock()
			reply(w, state, nil)
			return
		}
		if r.Method != "POST" {
			reply(w, nil, missing)
			return
		}
		mime, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";")
		if r.Header.Get("X-Relay") != "1" || mime != "application/json" {
			reply(w, nil, problem{403, "请求来源或格式无效。"})
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
		if err != nil {
			reply(w, nil, problem{413, "请求超过 4 MiB 或读取失败。"})
			return
		}
		in := input{Port: 22}
		if !jsontext.Value(body).IsValid() || json.Unmarshal(body, &in) != nil {
			reply(w, nil, invalid)
			return
		}
		data, err := func() (object, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if r.Context().Err() != nil {
				return nil, conflict("请求已取消。")
			}
			setCookie := func(value string, age int) {
				http.SetCookie(w, &http.Cookie{Name: cookieName, Value: value, Path: "/api", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: age})
			}
			if path == "unlock" {
				if n := utf8.RuneCountInString(in.Password); n < 8 || n > 1024 {
					return nil, bad("主密码长度应为 8 到 1024 个字符。")
				}
				token, browser, err := s.unlock(in.Password, cookie)
				if err != nil {
					return nil, err
				}
				setCookie(browser, 0)
				return object{"ok": true, "session": token}, nil
			}
			if !s.valid(session, cookie) {
				return nil, problem{401, "请先解锁保险库。"}
			}
			if path == "lock" {
				s.lock()
				setCookie("", -1)
				return nil, nil
			}
			if s.data.Pending != nil && path != "recover" && path != "servers/save" && path != "servers/check" {
				return nil, pendingIssue
			}
			return s.action(r.Context(), path, session, in, body)
		}()
		reply(w, data, err)
	})
}

func (s *Service) action(ctx context.Context, path, session string, in input, body []byte) (object, error) {
	switch path {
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
		if srv == nil {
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
		return s.preview(ctx, session, in.ServerID, in.ProfileID)
	case "deploy":
		return nil, s.deploy(ctx, session, in.PreviewID)
	case "rollback":
		return nil, s.rollback(ctx, in.ID)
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
