package control

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Stephen2974/relay-switch/internal/profiles"
	"github.com/pelletier/go-toml/v2"
)

var originalTrimmed = conflict("较早的切换备份已被清理，无法确认接管前的原始文件。请在「记录」中查看仍可撤销的切换。")

// original plans a single conditional write without changing any bindings.
// Only follow the live chain: history also contains reverted deployments,
// unrelated workspaces and other members of the same preset.
func (d *database) original(srv *server, agent string) (event, int, error) {
	paths := profiles.Paths[agent]
	if len(paths) == 0 {
		return event{}, 0, bad("不支持此 Agent。")
	}
	if srv == nil || srv.ID == "" {
		return event{}, 0, wrongPlace
	}
	current, ok := srv.Bindings[agent]
	if !ok {
		return event{}, 0, conflict("当前工作区的此 Agent 没有生效的切换。")
	}
	index := make(map[string]*event, len(d.History))
	for i := range d.History {
		e := &d.History[i]
		if _, exists := index[e.ID]; exists {
			index[e.ID] = nil // Ambiguous IDs cannot identify a backup.
		} else {
			index[e.ID] = e
		}
	}
	restore := event{
		eventInfo: eventInfo{Action: "restore", Agent: agent, ServerID: srv.ID, ServerName: srv.Name},
		Before:    map[string]*string{}, After: map[string]*string{},
	}
	seen := map[string]bool{}
	for {
		if current.DeploymentID == "" {
			// A rollback to the surviving gateway at a trim boundary
			// may leave a binding with no corresponding deployment.
			return event{}, 0, originalTrimmed
		}
		e := index[current.DeploymentID]
		if e == nil {
			return event{}, 0, conflict("切换备份缺失或编号重复，无法追溯到接管前。")
		}
		if seen[e.ID] {
			return event{}, 0, conflict("切换备份存在循环引用，无法确认原始文件。")
		}
		if e.Truncated || e.RestoreGateway != nil {
			return event{}, 0, originalTrimmed
		}
		if e.Action != "deploy" || e.ServerID != srv.ID || e.Agent != agent ||
			e.ProfileID == "" || e.ProfileID != current.ProfileID {
			return event{}, 0, conflict("切换备份与工作区、Agent 或生效配置不匹配，无法退出接管。")
		}
		if err := restore.includeDeployment(e, paths); err != nil {
			return event{}, 0, err
		}
		p := d.profile(current.ProfileID)
		if p == nil || p.Agent != agent {
			return event{}, 0, conflict("切换备份对应的配置缺失或属于其他 Agent，无法退出接管。")
		}
		// Profiles may have been edited since deployment. Only a matching
		// revision describes the historical mode and optional files.
		if current.Revision != "" && current.Revision == revision(d, *p) {
			expected := profiles.PathsFor(*p)
			// Two-file snapshots may list the paths in either order. A
			// settings-only Gemini snapshot must identify the exact file.
			if len(e.Paths) != len(expected) || len(expected) == 1 && e.Paths[0] != expected[0] ||
				(p.Mode == "gateway") != (current.Key != nil) ||
				(current.Key != nil && p.RouteID != current.Key.RouteID) {
				return event{}, 0, conflict("切换备份与当时的配置文件或网关凭据不匹配。")
			}
		}
		if !d.originalCredential(srv, current, e) {
			return event{}, 0, conflict("无法核对切换备份中的网关密钥、路由或端口，无法退出接管。")
		}
		if len(seen) == 0 {
			restore.ProfileID, restore.ProfileName = e.ProfileID, e.ProfileName
		}
		seen[e.ID] = true
		if e.Previous == nil {
			break
		}
		current = *e.Previous
	}
	for _, path := range paths {
		if _, ok := restore.Before[path]; ok {
			restore.Paths = append(restore.Paths, path)
		}
	}
	restore.ID = id()
	return restore, len(seen), nil
}

// Walk backwards independently for each path. A deployment that skipped
// auth.json cannot hide an edit between two deployments that did write it.
func (restore *event) includeDeployment(e *event, paths []string) error {
	settingsOnly := e.Agent == "gemini" && len(e.Paths) == 1 && e.Paths[0] == paths[1]
	if (!settingsOnly && !slices.Contains(e.Paths, paths[0])) || len(e.Paths) != len(e.Before) || len(e.Paths) != len(e.After) {
		return conflict("切换备份缺少主配置或文件清单不完整，无法退出接管。")
	}
	for i, path := range e.Paths {
		if !slices.Contains(paths, path) || slices.Contains(e.Paths[:i], path) {
			return conflict("切换备份包含重复路径或不属于此 Agent 的文件，无法退出接管。")
		}
		before, ok := e.Before[path]
		after := e.After[path]
		if !ok || after == nil || !validSnapshotText(*after) || before != nil && !validSnapshotText(*before) {
			return conflict("~/" + path + " 的备份缺失或不是有效文本，无法退出接管。")
		}
		if next, exists := restore.After[path]; !exists {
			restore.Before[path] = after
		} else if !sameText(next, after) {
			return conflict("~/" + path + " 在两次切换之间被修改。为保留外部改动，请在「记录」中逐次核对和撤销。")
		}
		restore.After[path] = before
	}
	return nil
}

func validSnapshotText(text string) bool {
	return len(text) <= profiles.MaxFile && !strings.ContainsRune(text, 0) && utf8.ValidString(text)
}

// Check the actual credential field in the historical output. A matching
// substring in a comment, an unrelated provider or auth.json is insufficient.
func (d *database) originalCredential(srv *server, b binding, e *event) bool {
	k := b.Key
	if k == nil {
		return b.LocalPort == 0
	}
	if k.ID != "" || k.RouteID == "" || d.route(k.RouteID) == nil || !strings.HasPrefix(k.Token, "rly-") || len(k.Token) <= 4 {
		return false
	}
	port := srv.TunnelPort
	if srv.Local {
		port = b.LocalPort
	} else if b.LocalPort != 0 {
		return false
	}
	if port < 1 || port > 65535 || len(e.Paths) != len(profiles.PathsFor(profiles.Profile{Agent: e.Agent, Mode: "gateway"})) {
		return false
	}
	base := "http://127.0.0.1:" + strconv.Itoa(port)
	text := strings.TrimPrefix(*e.After[profiles.Paths[e.Agent][0]], "\ufeff")
	var doc object
	switch e.Agent {
	case "gemini":
		// renderEnv always writes the three managed variables last.
		lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
		n := len(lines)
		return n >= 3 && lines[n-3] == "GEMINI_API_KEY='"+k.Token+"'" &&
			lines[n-2] == "GOOGLE_GEMINI_BASE_URL='"+base+"'" && strings.HasPrefix(lines[n-1], "GEMINI_MODEL=")
	case "codex":
		if toml.Unmarshal([]byte(text), &doc) != nil || doc["model_provider"] != "relay" {
			return false
		}
		providers, _ := doc["model_providers"].(object)
		relay, _ := providers["relay"].(object)
		return relay["experimental_bearer_token"] == k.Token && relay["base_url"] == base+"/v1"
	case "claude", "opencode":
		if json.Unmarshal([]byte(text), &doc) != nil {
			return false
		}
		if e.Agent == "claude" {
			env, _ := doc["env"].(object)
			return env["ANTHROPIC_AUTH_TOKEN"] == k.Token && env["ANTHROPIC_BASE_URL"] == base
		}
		providers, v2 := doc["providers"].(object)
		settings := "settings"
		if !v2 {
			providers, _ = doc["provider"].(object)
			settings = "options"
		}
		relay, _ := providers["relay"].(object)
		options, _ := relay[settings].(object)
		return options["apiKey"] == k.Token && options["baseURL"] == base+"/v1"
	}
	return false
}
