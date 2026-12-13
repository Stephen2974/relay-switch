package control

import (
	"context"
	"errors"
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
	mu                      sync.Mutex
	closed                  bool
	lookupMu                sync.Mutex
	cancelLookup            context.CancelFunc
	data                    *database
	file                    *vault.File
	path                    string
	home, localID, activeID string
	ssh                     *remote.Session
	summaries               map[string]status
	gatewayOffline          bool
	attempts                []time.Time
	checked                 map[string]bool
	previews                map[string]preview
	jobs                    map[string]restoreJob
	tunnels                 *remote.Tunnels
	port                    int
	config                  atomic.Pointer[gateway.Config]
	Gateway                 *gateway.Gateway
}

func New(dir, home string, gatewayPort int) *Service {
	identity := localIdentity(home)
	s := &Service{
		path:    filepath.Join(dir, "relay.vault"),
		localID: identity, activeID: identity, home: home, summaries: map[string]status{}, checked: map[string]bool{}, previews: map[string]preview{},
		jobs: map[string]restoreJob{}, tunnels: remote.NewTunnels(gatewayPort), port: gatewayPort,
	}
	s.Gateway = gateway.New(s.config.Load)
	return s
}

func (s *Service) Close() {
	s.interruptLookup()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	s.lock()
	s.Gateway.Close()
}

// A lock request from the system tray and a normal shutdown must not wait for
// a stalled SSH handshake or model-list request. Never interrupt a file commit.
func (s *Service) interruptLookup() {
	s.lookupMu.Lock()
	defer s.lookupMu.Unlock()
	if s.cancelLookup != nil {
		s.cancelLookup()
	}
}

// Called with s.mu held, so only one cancellable lookup can exist at a time.
func (s *Service) lookupContext(ctx context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	s.lookupMu.Lock()
	s.cancelLookup = cancel
	s.lookupMu.Unlock()
	return ctx, func() {
		cancel()
		s.lookupMu.Lock()
		s.cancelLookup = nil
		s.lookupMu.Unlock()
	}
}

func (s *Service) lock() {
	s.config.Store(nil)
	s.Gateway.Reset()
	s.stopTunnels()
	s.disconnect()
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

func (s *Service) stopTunnels() {
	for sid := range s.jobs {
		s.cancelRestore(sid)
	}
	s.tunnels.Close()
}

func (s *Service) unlock(ctx context.Context, password string) error {
	if s.file != nil {
		return conflict("保险库已解锁。")
	}
	now := time.Now()
	for len(s.attempts) > 0 && now.Sub(s.attempts[0]) > 30*time.Second {
		s.attempts = s.attempts[1:]
	}
	if len(s.attempts) >= 6 {
		return problem{429, "尝试次数过多，请在 30 秒后重试。"}
	}
	data := empty()
	f, err := vault.Open(s.path, password, data)
	if err != nil {
		if errors.Is(err, vault.ErrAuth) {
			s.attempts = append(s.attempts, now)
			return problem{401, err.Error()}
		}
		return err
	}
	for i, v := range data.Servers {
		if v.Bindings == nil {
			data.Servers[i].Bindings = map[string]binding{}
		}
	}
	s.addLocal(data)
	s.attempts = nil
	s.file, s.data = f, data
	s.config.Store(data.gatewayConfig(s.localID, s.port))
	if !s.gatewayOffline {
		for _, srv := range data.Servers {
			if !srv.Local && srv.Enabled {
				s.restore(srv.Server)
			}
		}
	}
	s.scan(ctx)
	return nil
}

// SetGatewayAvailable decouples the desktop lifecycle from an optional
// loopback listener. A port conflict must not prevent ordinary local switches.
func (s *Service) SetGatewayAvailable(available bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.gatewayOffline = !available
	if !available {
		// Never forward remote credentials to whoever binds the released
		// port next. Keep Enabled in the vault for a successful retry.
		s.stopTunnels()
		return
	}
	if s.data != nil {
		for _, v := range s.data.Servers {
			if !v.Local && v.Enabled {
				s.restore(v.Server)
			}
		}
	}
}

func (s *Service) commit(next *database) error {
	if err := s.file.Commit(next); err != nil {
		return err
	}
	s.data = next
	s.config.Store(next.gatewayConfig(s.localID, s.port))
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
		if ref == s.activeID && s.ssh != nil {
			// Editing a host invalidates the SSH session. Remain in the offline
			// workspace; switching the write destination implicitly would be unsafe.
			s.ssh.Close()
			s.ssh = nil
			clear(s.summaries)
		}
		delete(s.checked, ref)
		s.cancelRestore(ref)
		s.tunnels.Stop(ref)
		if v := next.server(ref); v.Enabled && !s.gatewayOffline {
			s.restore(v.Server)
		}
	}
	return object{"ok": true, "id": ref}, nil
}

func (s *Service) remove(section, ref string) error {
	if section == "servers" && ref == s.activeID {
		return conflict("请先返回本机，再删除当前服务器。")
	}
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
	if v == nil || v.Local {
		return missing
	}
	if enable && s.gatewayOffline {
		return conflict("网关端口不可用。")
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
func (s *Service) state() object {
	authorized := s.data != nil
	info, err := os.Lstat(s.path)
	out := object{
		"workspace": s.workspace(), "gatewayOnline": !s.gatewayOffline, "presets": []preset{},
		"initialized": !os.IsNotExist(err), "unlocked": authorized, "gatewayPort": s.port,
		"vaultBytes": int64(0), "historyCount": 0,
		"servers": []object{}, "providers": []object{}, "keys": []object{}, "routes": []object{},
		"profiles": []object{}, "history": []object{}, "pending": nil,
		"stats": object{"requests": 0, "failures": 0, "active": 0, "inputTokens": 0, "outputTokens": 0,
			"events": []object{}, "cooldowns": []object{}},
	}
	if !authorized {
		return out
	}
	if err == nil && info.Mode().IsRegular() {
		out["vaultBytes"] = info.Size()
	}
	out["stats"] = s.Gateway.Stats()
	d := s.data
	if d.Presets != nil {
		out["presets"] = d.Presets
	}
	add := func(k string, row object) { out[k] = append(out[k].([]object), row) }
	for _, v := range d.Servers {
		if v.Local {
			continue
		}
		active := map[string]string{}
		for agent, b := range v.Bindings {
			active[agent] = b.ProfileID
		}
		status := s.tunnels.Status(v.ID)
		add("servers", object{
			"id": v.ID, "name": v.Name, "host": v.Host, "port": v.Port, "username": v.Username,
			"auth": v.Auth, "keyPath": v.KeyPath, "fingerprint": v.Fingerprint, "tunnelPort": v.TunnelPort,
			"tunnel": status, "connected": v.ID == s.activeID && s.online(), "active": active,
			"hasPassword": v.Password != "", "hasPassphrase": v.Passphrase != "",
		})
	}
	for _, v := range d.Profiles {
		add("profiles", object{"id": v.ID, "name": v.Name, "agent": v.Agent, "mode": v.Mode,
			"providerId": v.ProviderID, "model": v.Model, "routeId": v.RouteID,
			"effort": v.Effort, "haiku": v.Haiku, "sonnet": v.Sonnet, "opus": v.Opus, "hasConfig": v.Config != "", "hasAuthConfig": v.AuthConfig != ""})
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
	historyCount := 0
	for _, e := range d.History {
		if e.ServerID == s.activeID {
			historyCount++
		}
		if v := d.server(e.ServerID); v != nil && v.Local && e.ServerID != s.localID {
			continue
		}
		canRollback := d.canRollback(e) && e.safeGatewayRestore()
		if prior := e.restoreBinding(); prior != nil && prior.Key != nil {
			canRollback = canRollback && !s.gatewayOffline && !prior.portMismatch(e.ServerID == s.localID, s.port)
		}
		add("history", object{"id": e.ID, "serverId": e.ServerID, "serverName": e.ServerName, "profileId": e.ProfileID,
			"profileName": e.ProfileName, "agent": e.Agent, "time": e.Time, "action": e.Action,
			"batchId": e.BatchID, "paths": e.Paths, "canRollback": canRollback})
	}
	out["historyCount"] = historyCount
	if e := d.Pending; e != nil {
		name := e.ServerName
		if srv := d.server(e.ServerID); srv != nil {
			name = srv.Name
		}
		out["pending"] = object{"serverId": e.ServerID, "serverName": name, "profileName": e.ProfileName, "agent": e.Agent, "paths": e.Paths}
	}
	return out
}
