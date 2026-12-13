package control

import (
	"context"
	"crypto/subtle"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Stephen2974/relay-switch/internal/gateway"
	"github.com/Stephen2974/relay-switch/internal/remote"
	"github.com/Stephen2974/relay-switch/internal/vault"
)

type object = map[string]any

type restoreJob struct {
	stop context.CancelFunc
	done chan struct{}
}

// Service serializes management writes and publishes immutable gateway snapshots.
// Inference never waits for an SSH operation or a vault write.
type Service struct {
	mu       sync.Mutex
	data     *database
	file     *vault.File
	path     string
	sessions map[string]string
	attempts []time.Time
	checked  map[string]bool
	previews map[string]preview
	jobs     map[string]restoreJob
	tunnels  *remote.Tunnels
	port     int
	config   atomic.Pointer[gateway.Config]
	Gateway  *gateway.Gateway
}

func New(dir string, gatewayPort int) *Service {
	s := &Service{
		path:     filepath.Join(dir, "relay.vault"),
		sessions: map[string]string{}, checked: map[string]bool{}, previews: map[string]preview{},
		jobs: map[string]restoreJob{}, tunnels: remote.NewTunnels(gatewayPort), port: gatewayPort,
	}
	s.Gateway = gateway.New(s.config.Load)
	return s
}

func (s *Service) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lock()
	s.Gateway.Close()
}

func (s *Service) lock() {
	s.config.Store(nil)
	s.Gateway.Reset()
	for sid := range s.jobs {
		s.cancelRestore(sid)
	}
	s.tunnels.Close()
	clear(s.sessions)
	clear(s.checked)
	clear(s.previews)
	if s.file != nil {
		s.file.Close()
	}
	s.file = nil
	s.data = nil
}

func (s *Service) restore(v remote.Server) {
	s.cancelRestore(v.ID)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	job := restoreJob{cancel, make(chan struct{})}
	s.jobs[v.ID] = job
	go func() {
		defer close(job.done)
		defer cancel()
		_ = s.tunnels.Start(ctx, v)
	}()
}

func (s *Service) cancelRestore(sid string) {
	if job, ok := s.jobs[sid]; ok {
		job.stop()
		<-job.done
		delete(s.jobs, sid)
	}
}

func (s *Service) unlock(password, cookie string) (string, string, error) {
	now := time.Now()
	for len(s.attempts) > 0 && now.Sub(s.attempts[0]) > 30*time.Second {
		s.attempts = s.attempts[1:]
	}
	if len(s.attempts) >= 6 {
		return "", "", problem{429, "尝试次数过多，请在 30 秒后重试。"}
	}
	if s.file == nil {
		data := empty()
		f, err := vault.Open(s.path, password, data)
		if err != nil {
			if err == vault.ErrAuth {
				s.attempts = append(s.attempts, now)
				return "", "", problem{401, err.Error()}
			}
			return "", "", err
		}
		for i, v := range data.Servers {
			if v.Bindings == nil {
				data.Servers[i].Bindings = map[string]binding{}
			}
		}
		s.file, s.data = f, data
		s.config.Store(data.gatewayConfig())
		for _, srv := range data.Servers {
			if srv.Enabled {
				s.restore(srv.Server)
			}
		}
	} else if !s.file.Check(password) {
		s.attempts = append(s.attempts, now)
		return "", "", problem{401, vault.ErrAuth.Error()}
	}
	s.attempts = nil
	known := false
	for _, v := range s.sessions {
		if cookie == v {
			known = true
			break
		}
	}
	if !known {
		cookie = secret()
	}
	if len(s.sessions) >= 32 {
		for sid := range s.sessions {
			delete(s.sessions, sid)
			break
		}
	}
	sid := secret()
	s.sessions[sid] = cookie
	return sid, cookie, nil
}

func (s *Service) valid(session, cookie string) bool {
	want, ok := s.sessions[session]
	return ok && s.data != nil && subtle.ConstantTimeCompare([]byte(want), []byte(cookie)) == 1
}

func (s *Service) commit(next *database) error {
	if err := s.file.Commit(next); err != nil {
		return err
	}
	s.data = next
	s.config.Store(next.gatewayConfig())
	clear(s.previews)
	return nil
}

func (s *Service) save(section string, body []byte) (object, error) {
	next := s.data.clone()
	ref, err := next.save(section, body)
	if err != nil {
		return nil, err
	}
	if err = s.commit(next); err != nil {
		return nil, err
	}
	if section == "servers" {
		delete(s.checked, ref)
		s.cancelRestore(ref)
		s.tunnels.Stop(ref)
		if v := next.server(ref); v.Enabled {
			s.restore(v.Server)
		}
	}
	return object{"ok": true, "id": ref}, nil
}

func (s *Service) remove(section, ref string) error {
	next := s.data.clone()
	if err := next.remove(section, ref); err != nil {
		return err
	}
	if err := s.commit(next); err != nil {
		return err
	}
	if section == "servers" {
		s.cancelRestore(ref)
		s.tunnels.Stop(ref)
		delete(s.checked, ref)
	}
	return nil
}

func (s *Service) tunnel(ctx context.Context, ref string, enable bool) error {
	next := s.data.clone()
	v := next.server(ref)
	if v == nil {
		return missing
	}
	s.cancelRestore(ref)
	if enable {
		if err := s.tunnels.Start(ctx, v.Server); err != nil {
			return err
		}
	}
	previous := v.Enabled
	v.Enabled = enable
	if err := s.commit(next); err != nil {
		if enable && !previous {
			s.tunnels.Stop(ref)
		}
		return err
	}
	if !enable {
		s.tunnels.Stop(ref)
	}
	return nil
}

// Explicit projection avoids exposing raw settings, secrets or recovery data.
func (s *Service) state(authorized bool) object {
	_, err := os.Stat(s.path)
	out := object{
		"initialized": !os.IsNotExist(err), "unlocked": authorized, "gatewayPort": s.port,
		"servers": []object{}, "providers": []object{}, "keys": []object{}, "routes": []object{},
		"profiles": []object{}, "history": []object{}, "pending": nil,
		"stats": object{"requests": 0, "failures": 0, "active": 0, "inputTokens": 0, "outputTokens": 0,
			"events": []object{}, "cooldowns": []object{}},
	}
	if !authorized {
		return out
	}
	out["stats"] = s.Gateway.Stats()
	d := s.data
	add := func(k string, row object) { out[k] = append(out[k].([]object), row) }
	for _, v := range d.Servers {
		active := map[string]string{}
		for agent, b := range v.Bindings {
			active[agent] = b.ProfileID
		}
		status := s.tunnels.Status(v.ID)
		add("servers", object{
			"id": v.ID, "name": v.Name, "host": v.Host, "port": v.Port, "username": v.Username,
			"auth": v.Auth, "keyPath": v.KeyPath, "fingerprint": v.Fingerprint, "tunnelPort": v.TunnelPort,
			"tunnel": status, "connected": s.checked[v.ID] || status == "online", "active": active,
			"hasPassword": v.Password != "", "hasPassphrase": v.Passphrase != "",
		})
	}
	for _, v := range d.Profiles {
		add("profiles", object{"id": v.ID, "name": v.Name, "agent": v.Agent, "mode": v.Mode,
			"providerId": v.ProviderID, "model": v.Model, "routeId": v.RouteID,
			"hasConfig": v.Config != "", "hasAuthConfig": v.AuthConfig != ""})
	}
	for _, v := range d.Providers {
		add("providers", object{"id": v.ID, "name": v.Name, "protocol": v.Protocol, "baseUrl": v.BaseURL, "hasKey": v.APIKey != ""})
	}
	if d.Routes != nil {
		out["routes"] = d.Routes
	}
	for _, v := range d.Keys {
		add("keys", object{"id": v.ID, "label": v.Label, "routeId": v.RouteID, "created": v.Created})
	}
	for _, e := range d.History {
		add("history", object{"id": e.ID, "serverId": e.ServerID, "serverName": e.ServerName, "profileId": e.ProfileID,
			"profileName": e.ProfileName, "agent": e.Agent, "time": e.Time, "action": e.Action,
			"paths": e.Paths, "canRollback": d.canRollback(e)})
	}
	if e := d.Pending; e != nil {
		name := e.ServerName
		if srv := d.server(e.ServerID); srv != nil {
			name = srv.Name
		}
		out["pending"] = object{"serverId": e.ServerID, "serverName": name, "profileName": e.ProfileName, "agent": e.Agent, "paths": e.Paths}
	}
	return out
}
