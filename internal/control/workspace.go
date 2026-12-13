package control

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/Stephen2974/relay-switch/internal/localfs"
	"github.com/Stephen2974/relay-switch/internal/profiles"
	"github.com/Stephen2974/relay-switch/internal/remote"
)

type preset struct {
	ID    string            `json:"id"`
	Name  string            `json:"name"`
	Picks map[string]string `json:"picks"`
}

func (d *database) preset(id string) *preset {
	return lookup(d.Presets, func(p preset) bool { return p.ID == id })
}

var agentOrder = []string{"claude", "codex", "gemini", "opencode"}
var offline = conflict("SSH 已断开。请重新连接，或明确切换回本机。")
var wrongPlace = conflict("目标已改变，请在当前工作区重新选择配置。")

// Local bindings and backup chains are scoped to the computer and home
// directory. Copying a vault must never redirect restores to a different user.
func localIdentity(home string) string {
	host, _ := os.Hostname()
	dir := filepath.Clean(home)
	if runtime.GOOS == "windows" {
		dir = strings.ToLower(dir)
	}
	hash := sha256.Sum256([]byte(host + "\x00" + dir))
	return "local-" + hex.EncodeToString(hash[:16])
}

func (s *Service) addLocal(d *database) {
	if d.server(s.localID) == nil {
		d.Servers = append(d.Servers, server{Server: remote.Server{ID: s.localID, Name: "本机"}, Local: true, Bindings: map[string]binding{}})
	}
}

// The desktop has one active configuration context. A dropped transport leaves
// that context offline until a deliberate reconnect or return to this computer.
// Forwarding is a separate lifetime: it can outlive the management connection.
func (s *Service) connect(ctx context.Context, ref string) error {
	v := s.data.server(ref)
	if v == nil || v.Local {
		return missing
	}
	if p := s.data.Pending; p != nil && p.ServerID != ref {
		return pendingIssue
	}
	client, err := remote.Connect(ctx, v.Server)
	if err != nil {
		return conflict(err.Error())
	}
	// Read the new home before releasing the previous session. A cancellation
	// during discovery must leave the original workspace and its files intact.
	oldID, oldClient, summaries := s.activeID, s.ssh, s.summaries
	s.activeID, s.ssh, s.summaries = ref, client, map[string]status{}
	s.scan(ctx)
	if ctx.Err() != nil || !client.Online() {
		client.Close()
		s.activeID, s.ssh, s.summaries = oldID, oldClient, summaries
		if ctx.Err() != nil {
			return conflict("连接已取消。")
		}
		return offline
	}
	if oldClient != nil {
		oldClient.Close()
	}
	clear(s.previews)
	delete(s.checked, oldID)
	s.checked[ref] = true
	return nil
}

func (s *Service) disconnect() {
	if s.ssh != nil {
		s.ssh.Close()
		s.ssh = nil
	}
	delete(s.checked, s.activeID)
	s.activeID = s.localID
	clear(s.previews)
	clear(s.summaries)
}

func (s *Service) online() bool {
	return s.activeID == s.localID || s.ssh != nil && s.ssh.Online()
}

func (s *Service) target(ref string) (*server, error) {
	if ref == "" || ref != s.activeID {
		return nil, wrongPlace
	}
	v := s.data.server(ref)
	if v == nil || v.Local != (ref == s.localID) {
		return nil, missing
	}
	if !s.online() {
		return nil, offline
	}
	return v, nil
}

func (s *Service) read(ctx context.Context, ref string, paths []string) (map[string]*string, error) {
	if ref != s.activeID || ref == "" {
		return nil, wrongPlace
	}
	if ref == s.localID {
		return localfs.ReadFiles(ctx, s.home, paths)
	}
	if !s.online() {
		return nil, offline
	}
	return s.ssh.ReadFiles(ctx, paths)
}

func (s *Service) write(ctx context.Context, ref string, before, after map[string]*string) error {
	if _, err := s.target(ref); err != nil {
		return err
	}
	if ref == s.localID {
		return localfs.WriteFiles(ctx, s.home, before, after)
	}
	return s.ssh.WriteFiles(ctx, before, after)
}

type status struct {
	profiles.Summary
	Error        string `json:"error,omitempty"`
	Modified     bool   `json:"modified"`
	Outdated     bool   `json:"outdated"`
	PortMismatch bool   `json:"portMismatch,omitempty"`
	ProfileID    string `json:"profileId,omitempty"`
}

func (s *Service) bindingStatus(st *status, b binding) {
	st.ProfileID = b.ProfileID
	st.PortMismatch = b.portMismatch(s.activeID == s.localID, s.port)
	st.Outdated = st.PortMismatch
	if p := s.data.profile(b.ProfileID); p != nil && b.Revision != "" {
		st.Outdated = st.Outdated || b.Revision != revision(s.data, *p)
	}
}

func revision(d *database, p profiles.Profile) string {
	// Direct endpoints and secrets are copied into the agent's file. Changing
	// them requires a new switch. Most gateways write an alias. Gemini CLI
	// uses the first upstream model ID for its own capability selection.
	var dependency any
	if p.Mode == "direct" {
		dependency = d.provider(p.ProviderID)
	}
	if p.Mode == "gateway" {
		if r := d.route(p.RouteID); r != nil {
			dependency = r.Name
			if p.Agent == "gemini" && len(r.Targets) > 0 {
				dependency = r.Targets[0].Model
			}
		}
	}
	p.Name = ""
	raw, _ := json.Marshal([]any{p, dependency})
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

func (s *Service) scan(ctx context.Context) {
	clear(s.summaries)
	paths := map[string][]string{}
	all := []string{}
	for _, agent := range agentOrder {
		list := profiles.PathsFor(profiles.Profile{Agent: agent, Mode: "direct"})
		// Never open the Codex login file during routine discovery. An explicit
		// import or a preview of a custom profile may include it.
		all = append(all, list...)
		paths[agent] = list
	}
	files, err := s.read(ctx, s.activeID, all)
	for _, agent := range agentOrder {
		current, readErr := files, err
		if readErr != nil && s.online() && ctx.Err() == nil {
			current, readErr = s.read(ctx, s.activeID, paths[agent])
		}
		v := status{}
		if readErr != nil {
			v.Error = readErr.Error()
		} else {
			v.Summary = profiles.Inspect(agent, current)
			if s.data != nil {
				if host := s.data.server(s.activeID); host != nil {
					if b, ok := host.Bindings[agent]; ok {
						s.bindingStatus(&v, b)
						if e := s.data.history(b.DeploymentID); e != nil {
							for _, path := range paths[agent] {
								if saved, ok := e.After[path]; ok && !sameText(saved, current[path]) {
									v.Modified = true
								}
							}
						}
					}
				}
			}
		}
		s.summaries[agent] = v
	}
}

func (s *Service) workspace() object {
	local := s.activeID == s.localID
	name, endpoint, tunnel := "本机", s.home, "off"
	if !local && s.data != nil {
		if v := s.data.server(s.activeID); v != nil {
			name, endpoint, tunnel = v.Name, v.Username+"@"+net.JoinHostPort(v.Host, strconv.Itoa(v.Port)), s.tunnels.Status(v.ID)
		}
	}
	statuses := maps.Clone(s.summaries)
	if s.data != nil {
		if v := s.data.server(s.activeID); v != nil {
			for a, b := range v.Bindings {
				st := statuses[a]
				s.bindingStatus(&st, b)
				statuses[a] = st
			}
		}
	}
	return object{"id": s.activeID, "name": name, "local": local, "online": s.online(), "endpoint": endpoint, "tunnel": tunnel, "agents": statuses}
}

// Save a copy directly in the encrypted vault. The desktop never receives the
// unredacted contents unless the user chooses to edit a saved profile.
func (s *Service) capture(ctx context.Context, in input) (object, error) {
	srv, err := s.target(in.ServerID)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(agentOrder, in.Agent) || !validName(in.Name) {
		return nil, invalid
	}
	paths := profiles.PathsFor(profiles.Profile{Agent: in.Agent, Mode: "direct"})
	if in.Agent == "codex" && in.IncludeAuth {
		paths = slices.Clone(profiles.Paths["codex"])
	}
	files, err := s.read(ctx, srv.ID, paths)
	if err != nil {
		return nil, err
	}
	p := profiles.Profile{Name: in.Name, Agent: in.Agent, Mode: "custom"}
	if first := files[paths[0]]; first != nil {
		p.Config = *first
	}
	if len(paths) > 1 && files[paths[1]] != nil {
		p.AuthConfig = *files[paths[1]]
	}
	if p.Config == "" && !(p.Agent == "gemini" && p.AuthConfig != "") {
		return nil, bad("未找到主配置文件，请先创建配置。")
	}
	if in.IncludeAuth && in.Agent == "codex" && p.AuthConfig == "" {
		return nil, bad("未找到可导入的 auth.json。")
	}
	// A gateway deployment contains a device-specific access key. It would be
	// revoked during a later switch; save its actual managed profile instead.
	if strings.Contains(p.Config, "rly-") || strings.Contains(p.AuthConfig, "rly-") {
		for _, key := range s.data.gatewayConfig(s.localID, 0).Keys {
			if key.Token != "" && (strings.Contains(p.Config, key.Token) || strings.Contains(p.AuthConfig, key.Token)) {
				return nil, errors.New("当前文件使用 Relay 网关密钥。请复制原有网关配置，以便切换时签发新的密钥。")
			}
		}
	}
	raw, _ := json.Marshal(p)
	return s.save("profiles", raw)
}
