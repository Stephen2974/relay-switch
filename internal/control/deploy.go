package control

import (
	"context"
	"maps"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Stephen2974/relay-switch/internal/gateway"
	"github.com/Stephen2974/relay-switch/internal/profiles"
)

type preview struct {
	target  string
	next    *database
	changes []event
	expires time.Time
	name    string
}

var oldGatewayPort = conflict("备份使用的本机网关端口与当前端口不同。请用原端口启动 Relay，再执行恢复。")

func sameText(a, b *string) bool { return a == b || a != nil && b != nil && *a == *b }

func loopbackEndpoint(base string) bool {
	u, err := url.Parse(base)
	if err != nil {
		return false
	}
	host := strings.TrimSuffix(u.Hostname(), ".")
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

func (s *Service) preview(ctx context.Context, in input) (object, error) {
	if _, err := s.target(in.ServerID); err != nil {
		return nil, err
	}
	next := s.data.clone()
	srv := next.server(in.ServerID)
	if in.RestoreAgent != "" {
		if in.ProfileID != "" || in.PresetID != "" || in.Quick != nil {
			return nil, invalid
		}
		return s.previewOriginal(ctx, next, srv, in.RestoreAgent)
	}
	choices, title, created, err := next.selections(in)
	if err != nil {
		return nil, err
	}
	paths := []string{}
	for _, p := range choices {
		// A settings-only replacement would leave a revoked token in .env,
		// and that file would be absent from the backup needed for undo.
		if p.Agent == "gemini" && p.Mode == "custom" && p.Config == "" && srv.Bindings[p.Agent].Key != nil {
			return nil, conflict("Gemini CLI 正在使用网关。只替换 settings.json 会让 .env 中的密钥失效。请在网关配置中编辑额外设置，或先退出接管，再单独切换 settings.json。")
		}
		paths = append(paths, profiles.PathsFor(p)...)
	}
	current, err := s.read(ctx, srv.ID, paths)
	if err != nil {
		return nil, conflict(err.Error())
	}
	plan := preview{target: srv.ID, next: next, expires: time.Now().Add(5 * time.Minute), name: title}
	warnings := []string{}
	warn := func(msg string) {
		if !slices.Contains(warnings, msg) {
			warnings = append(warnings, msg)
		}
	}
	files := []object{}
	labels := []object{}
	batch := ""
	if len(choices) > 1 {
		batch = id()
	}
	quickSafe := srv.Local && len(choices) == 1 && !created && in.PresetID == ""
	for _, p := range choices {
		var key *gateway.Key
		var base, model, credential string
		switch p.Mode {
		case "gateway":
			if s.gatewayOffline {
				return nil, conflict("本机网关端口不可用，请先解决端口冲突。")
			}
			route := next.route(p.RouteID)
			if route == nil || len(route.Targets) == 0 {
				return nil, missing
			}
			port := srv.TunnelPort
			if srv.Local {
				port = s.port
				warn("通过本机网关转发请求。请保持 Relay 运行并解锁。")
			} else {
				warn("将建立 SSH 反向隧道。请保持本机 Relay 运行并解锁。")
			}
			base = "http://127.0.0.1:" + strconv.Itoa(port)
			model = route.Name
			if p.Agent == "gemini" {
				model = route.Targets[0].Model
			}
			credential = "rly-" + secret()
			key = &gateway.Key{RouteID: route.ID, Label: srv.Name + " · " + p.Agent, Token: credential}
		case "direct":
			provider := next.provider(p.ProviderID)
			if provider == nil {
				return nil, missing
			}
			base, model, credential = provider.BaseURL, p.Model, provider.APIKey
			if srv.Local {
				warn("直连会将供应商 API 密钥写入本机 Agent 配置。")
			} else {
				warn("直连会将供应商 API 密钥写入远端文件，请确认信任该主机。")
				if loopbackEndpoint(base) {
					warn("直连配置中的回环地址指向远端服务器。要访问本机模型，请改用网关路由。")
				}
			}
		case "custom":
			warn("自定义配置将完整替换所选文件。请检查来源、密钥、登录信息和命令。")
		}
		if p.Mode != "custom" {
			if p.Config != "" || p.AuthConfig != "" {
				warn("额外配置中未受管理的密钥、钩子和命令也会写入。请核对原文。")
			}
			switch p.Agent {
			case "claude":
				warn("将更新 Claude 模型档位和认证，清空自定义请求头，并移除冲突的 apiKeyHelper 与云平台选择。")
			case "gemini":
				warn("将清除 .env 中的自定义请求头，按所选地址设置 API 版本。若终端另有同名环境变量，请在启动 Gemini CLI 前检查。")
			case "opencode":
				warn("新文件使用 OpenCode V1 和 V2 均支持的 provider 字段。已有 providers 时沿用 V2 格式。")
			}
		}
		before := map[string]*string{}
		names := profiles.PathsFor(p)
		for _, k := range names {
			before[k] = current[k]
		}
		after, err := profiles.Render(p, before, base, model, credential)
		if err != nil {
			return nil, err
		}
		e := event{eventInfo: eventInfo{ID: id(), BatchID: batch, ServerID: srv.ID, ServerName: srv.Name, ProfileID: p.ID, ProfileName: p.Name, Agent: p.Agent, Action: "deploy", Paths: names}, Before: before, After: after}
		// Instant switching is reserved for a previously confirmed revision on
		// this device, with an unchanged baseline and no user-supplied file overlays.
		rev := revision(next, p)
		if p.Mode == "custom" || p.Config != "" || p.AuthConfig != "" || !next.approved(srv, p.ID, rev, s.port) {
			quickSafe = false
		}
		if b, ok := srv.Bindings[p.Agent]; ok {
			e.Previous = &b
			if b.portMismatch(srv.Local, s.port) {
				quickSafe = false
				warn("当前配置指向旧网关端口，旧密钥已停用。切换后如需恢复此备份，请用原端口启动 Relay。")
			}
			h := next.history(b.DeploymentID)
			if h == nil || !maps.EqualFunc(h.After, before, sameText) {
				quickSafe = false
				switch {
				case !e.safeGatewayRestore():
					warn("当前文件中无法核对原网关密钥。本次切换后将无法自动撤销，请先另存当前文件。")
				case h == nil:
					warn("无法核对上次切换的结果。请检查当前文件，切换前会备份现有内容。")
				case changedSince(h.After, before):
					warn("当前文件与上次切换的结果不同。请核对手动改动，切换前会备份现有内容。")
				default:
					warn("本次选择的文件范围与上次不同。请确认要替换的文件，未列出的文件将保持原样。")
				}
			}
		} else {
			quickSafe = false
		}
		b := binding{ProfileID: p.ID, DeploymentID: e.ID, Key: key, Revision: rev}
		if srv.Local && key != nil {
			b.LocalPort = s.port
		}
		srv.Bindings[p.Agent] = b
		plan.changes = append(plan.changes, e)
		labels = append(labels, object{"agent": p.Agent, "name": p.Name, "id": p.ID, "mode": p.Mode, "model": model})
		for _, k := range names {
			files = append(files, object{"agent": p.Agent, "path": k, "before": profiles.PreviewText(k, before[k]), "after": profiles.PreviewText(k, after[k]), "changed": !sameText(before[k], after[k])})
		}
	}
	srv.Deployed = true
	return object{"previewId": s.retain(plan), "name": title, "choices": labels, "files": files, "warnings": warnings, "quickSafe": quickSafe, "created": created, "createdRoute": len(next.Routes) > len(s.data.Routes)}, nil
}

// Optional files may be left untouched. Comparing just the overlapping
// paths avoids reporting a change when a login or settings file is omitted.
func changedSince(previous, current map[string]*string) bool {
	for path, now := range current {
		if old, ok := previous[path]; ok && !sameText(old, now) {
			return true
		}
	}
	return false
}

// Returning to unmanaged files always requires a fresh preview. File access
// is limited to the paths actually changed in this Agent's unbroken chain.
func (s *Service) previewOriginal(ctx context.Context, next *database, srv *server, agent string) (object, error) {
	e, count, err := next.original(srv, agent)
	if err != nil {
		return nil, err
	}
	current, err := s.read(ctx, srv.ID, e.Paths)
	if err != nil {
		return nil, conflict(err.Error())
	}
	if !maps.EqualFunc(e.Before, current, sameText) {
		return nil, conflict("当前文件已被其他程序修改，无法自动恢复。请先核对改动并另存需要保留的内容。")
	}
	warnings := []string{}
	if slices.Contains(e.Paths, ".codex/auth.json") {
		warnings = append(warnings, "曾切换过 Codex 登录文件，本次将同时恢复 auth.json。")
	}
	b := srv.Bindings[agent]
	p := next.profile(b.ProfileID)
	if p == nil || p.Agent != agent {
		return nil, unsafeHistory
	}
	if b.Key != nil {
		warnings = append(warnings, "当前 Agent 的专用网关密钥将失效。")
	}
	var files []object
	for _, k := range e.Paths {
		if e.After[k] == nil {
			warnings = append(warnings, "接管前不存在 ~/"+k+"，将删除此文件。")
		}
		files = append(files, object{"agent": agent, "path": k, "before": profiles.PreviewText(k, e.Before[k]), "after": profiles.PreviewText(k, e.After[k]), "changed": !sameText(e.Before[k], e.After[k])})
	}
	delete(srv.Bindings, agent)
	if err := next.validate(); err != nil {
		return nil, err
	}
	plan := preview{target: srv.ID, next: next, expires: time.Now().Add(5 * time.Minute), name: "恢复原配置", changes: []event{e}}
	return object{"previewId": s.retain(plan), "name": e.ProfileName, "restoreCount": count,
		"choices": []object{{"agent": agent, "name": e.ProfileName, "id": p.ID, "mode": p.Mode, "model": ""}},
		"files":   files, "warnings": warnings, "quickSafe": false, "created": false, "createdRoute": false}, nil
}

func (s *Service) retain(plan preview) string {
	var oldest string
	for k, v := range s.previews {
		if time.Now().After(v.expires) {
			delete(s.previews, k)
			continue
		}
		if oldest == "" || v.expires.Before(s.previews[oldest].expires) {
			oldest = k
		}
	}
	if len(s.previews) >= 5 {
		delete(s.previews, oldest)
	}
	ref := secret()
	s.previews[ref] = plan
	return ref
}

func (d *database) approved(srv *server, id, revision string, port int) bool {
	for _, v := range srv.Bindings {
		for n := 0; n <= len(d.History); n++ {
			if v.ProfileID == id && v.Revision == revision && !v.portMismatch(srv.Local, port) {
				return true
			}
			e := d.history(v.DeploymentID)
			if e == nil || e.Previous == nil {
				break
			}
			v = *e.Previous
		}
	}
	return false
}

func (s *Service) deploy(ctx context.Context, ref string) error {
	plan, ok := s.previews[ref]
	delete(s.previews, ref)
	if !ok || time.Now().After(plan.expires) {
		return conflict("预览已过期或配置有变更，请重新预览。")
	}
	if _, err := s.target(plan.target); err != nil {
		return err
	}
	return s.apply(ctx, plan.next, plan.target, plan.name, plan.changes)
}

func (d *database) canRollback(e event) bool {
	srv := d.server(e.ServerID)
	return e.Action == "deploy" && srv != nil && srv.Bindings[e.Agent].DeploymentID == e.ID
}

func (s *Service) rollback(ctx context.Context, ref string, all bool) error {
	next := s.data.clone()
	original := next.history(ref)
	if original == nil {
		return missing
	}
	if _, err := s.target(original.ServerID); err != nil {
		return err
	}
	srv := next.server(original.ServerID)
	changes := []event{}
	for _, prev := range next.History {
		if prev.ID != ref && !(all && original.BatchID != "" && prev.BatchID == original.BatchID && prev.Action == "deploy") {
			continue
		}
		if prev.ServerID != original.ServerID || !next.canRollback(prev) {
			return conflict("只能撤销当前工作区里每个 Agent 最近一次生效的切换。")
		}
		if !prev.safeGatewayRestore() {
			return unsafeHistory
		}
		prior := prev.restoreBinding()
		if prior == nil {
			delete(srv.Bindings, prev.Agent)
		} else {
			if prior.portMismatch(srv.Local, s.port) {
				return oldGatewayPort
			}
			srv.Bindings[prev.Agent] = *prior
		}
		e := event{eventInfo: prev.eventInfo, Before: prev.After, After: prev.Before}
		e.ServerName = srv.Name
		e.ID, e.Action, e.BatchID = id(), "rollback", ""
		changes = append(changes, e)
	}
	if err := next.validate(); err != nil {
		return err
	}
	return s.apply(ctx, next, srv.ID, "撤销切换", changes)
}

// All bindings already point at the new deployment IDs. Insert the whole
// batch before following those IDs, or pruning can orphan an older undo chain
// for an Agent whose new event has not yet reached History.
func (d *database) record(changes []event, stamp string) error {
	batch := make([]event, len(changes), len(changes)+len(d.History))
	for i, e := range changes {
		if e.Action == "rollback" || e.Action == "restore" {
			e.Before = nil
			e.After = nil
			e.Previous = nil
			e.RestoreGateway = nil
		}
		e.Time = stamp
		batch[len(changes)-1-i] = e
	}
	d.History = append(batch, d.History...)
	if len(d.History) <= 50 {
		return nil
	}
	keep := map[string]bool{}
	err := d.walk(func(_ *server, _ string, b binding) error { keep[b.DeploymentID] = true; return nil })
	if err != nil {
		return err
	}
	d.History = append(d.History[:50], slices.DeleteFunc(d.History[50:], func(e event) bool { return !keep[e.ID] })...)
	return nil
}

// Each agent owns distinct paths. A scheme therefore uses one journal, one
// conditional file transaction and one publication of gateway bindings.
func (s *Service) apply(ctx context.Context, next *database, target, name string, changes []event) error {
	if _, err := s.target(target); err != nil {
		return err
	}
	if len(changes) == 0 {
		return invalid
	}
	srv := next.server(target)
	e := event{eventInfo: changes[0].eventInfo, Before: map[string]*string{}, After: map[string]*string{}}
	e.Paths = nil
	e.Time = now()
	if len(changes) > 1 {
		e.ProfileName = name
		e.Agent = "group"
	}
	requiresGateway := false
	for _, c := range changes {
		if c.ServerID != target {
			return wrongPlace
		}
		for _, k := range c.Paths {
			if _, duplicate := e.Before[k]; duplicate {
				return invalid
			}
			e.Paths = append(e.Paths, k)
			e.Before[k] = c.Before[k]
			e.After[k] = c.After[k]
		}
		if srv.Bindings[c.Agent].Key != nil {
			requiresGateway = true
		}
	}
	if err := next.record(changes, e.Time); err != nil {
		return err
	}
	if requiresGateway && s.gatewayOffline {
		return conflict("本机网关端口不可用，请先解决端口冲突。")
	}
	current, err := s.read(ctx, srv.ID, e.Paths)
	if err != nil {
		return conflict(err.Error())
	}
	if !maps.EqualFunc(e.Before, current, sameText) {
		return conflict("配置已被改动，未执行覆盖。请重新核对当前文件。")
	}
	hadTunnel := srv.Enabled
	shouldStart := !srv.Local && requiresGateway
	if shouldStart {
		s.cancelRestore(srv.ID)
		if err := s.tunnels.Start(ctx, srv.Server); err != nil {
			return conflict(err.Error())
		}
		srv.Enabled = true
	} else if !srv.Local {
		hasKey := false
		for _, b := range srv.Bindings {
			if b.Key != nil {
				hasKey = true
			}
		}
		if !hasKey {
			srv.Enabled = false
		}
	}
	committed := false
	defer func() {
		if !committed && shouldStart && !hadTunnel {
			s.tunnels.Stop(srv.ID)
		}
	}()
	journal := *s.data
	journal.Pending = &e
	if err := s.commit(&journal); err != nil {
		return err
	}
	if err := s.write(ctx, srv.ID, e.Before, e.After); err != nil {
		restored, readErr := s.read(ctx, srv.ID, e.Paths)
		if readErr != nil || !maps.EqualFunc(e.Before, restored, sameText) {
			return conflict("写入中断，已保留加密备份。请检查并恢复。")
		}
		unchanged := journal
		unchanged.Pending = nil
		if cerr := s.commit(&unchanged); cerr != nil {
			return cerr
		}
		return conflict(err.Error())
	}
	if err := s.commit(next); err != nil {
		return err
	}
	committed = true
	if hadTunnel && !srv.Enabled {
		s.cancelRestore(srv.ID)
		s.tunnels.Stop(srv.ID)
	}
	s.scan(ctx)
	return nil
}

func (s *Service) recover(ctx context.Context, discard bool) error {
	e := s.data.Pending
	if e == nil {
		return conflict("没有需要恢复的切换。")
	}
	if !discard {
		srv, err := s.target(e.ServerID)
		if err != nil {
			return err
		}
		current, err := s.read(ctx, e.ServerID, e.Paths)
		if err != nil {
			return conflict(err.Error())
		}
		for k, v := range current {
			if !sameText(v, e.Before[k]) && !sameText(v, e.After[k]) {
				return conflict("文件已被其他程序修改，不能自动覆盖。请先手动核对。")
			}
			// A pending batch has no single Agent. Check precisely those
			// bindings whose files would be rewritten during recovery.
			if !sameText(v, e.Before[k]) {
				for agent, b := range srv.Bindings {
					if b.portMismatch(srv.Local, s.port) && slices.Contains(profiles.Paths[agent], k) {
						return oldGatewayPort
					}
				}
			}
		}
		if err := s.write(ctx, e.ServerID, current, e.Before); err != nil {
			return conflict(err.Error())
		}
	}
	next := s.data.clone()
	next.Pending = nil
	if err := s.commit(next); err != nil {
		return err
	}
	s.scan(ctx)
	return nil
}
