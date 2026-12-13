package control

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/Stephen2974/relay-switch/internal/gateway"
	"github.com/Stephen2974/relay-switch/internal/profiles"
	"github.com/Stephen2974/relay-switch/internal/remote"
)

type preview struct {
	change  event
	key     *gateway.Key
	expires time.Time
	owner   string
}

func sameText(a, b *string) bool { return a == b || a != nil && b != nil && *a == *b }

func (s *Service) preview(ctx context.Context, owner, serverID, profileID string) (object, error) {
	srv, p := s.data.server(serverID), s.data.profile(profileID)
	if srv == nil || p == nil {
		return nil, missing
	}
	paths := profiles.PathsFor(*p)
	delete(s.checked, serverID)
	before, err := remote.ReadFiles(ctx, srv.Server, paths)
	if err != nil {
		return nil, conflict(err.Error())
	}
	s.checked[serverID] = true

	var key *gateway.Key
	var base, model, credential string
	warnings := []string{}
	switch p.Mode {
	case "gateway":
		route := s.data.route(p.RouteID)
		if route == nil || len(route.Targets) == 0 {
			return nil, missing
		}
		base = "http://127.0.0.1:" + strconv.Itoa(srv.TunnelPort)
		model = route.Name
		if p.Agent == "gemini" {
			model = route.Targets[0].Model
		}
		credential = "rly-" + secret()
		key = &gateway.Key{RouteID: route.ID, Label: srv.Name + " · " + p.Agent, Token: credential}
		warnings = append(warnings, "将启动 SSH 反向隧道。请保持本机 Relay 运行且保险库解锁。")
		if p.Config != "" || p.AuthConfig != "" {
			warnings = append(warnings, "额外配置中未受管理的密钥、钩子和命令也会写入远端，请逐项核对原文。")
		}
	case "direct":
		provider := s.data.provider(p.ProviderID)
		if provider == nil {
			return nil, missing
		}
		base, model, credential = provider.BaseURL, p.Model, provider.APIKey
		warnings = append(warnings, "直连会将供应商 API Key 写入远端文件，请确认你信任此服务器。")
	case "custom":
		warnings = append(warnings, "自定义文件将完整替换对应文件。请确认来源可信，检查密钥、钩子与命令。")
	}
	if p.Mode != "custom" {
		switch p.Agent {
		case "claude":
			warnings = append(warnings, "会替换 Claude 模型档位和认证字段，并移除冲突的 apiKeyHelper 与云平台选择。")
		case "opencode":
			warnings = append(warnings, "默认生成 OpenCode V2 设置。已有 provider 字段时沿用 V1 格式。")
		}
	}
	after, err := profiles.Render(*p, before, base, model, credential)
	if err != nil {
		return nil, err
	}
	files := []object{}
	for _, k := range paths {
		files = append(files, object{"path": k, "before": profiles.PreviewText(k, before[k]),
			"after": profiles.PreviewText(k, after[k]), "changed": !sameText(before[k], after[k])})
	}
	// The plan is short-lived and never comes back from the browser as trusted input.
	var oldest string
	for k, plan := range s.previews {
		if time.Now().After(plan.expires) {
			delete(s.previews, k)
			continue
		}
		if oldest == "" || plan.expires.Before(s.previews[oldest].expires) {
			oldest = k
		}
	}
	if len(s.previews) >= 12 {
		delete(s.previews, oldest)
	}
	ref := secret()
	e := event{eventInfo: eventInfo{ID: id(), ServerID: serverID, ServerName: srv.Name, ProfileID: profileID,
		ProfileName: p.Name, Agent: p.Agent, Action: "deploy", Paths: paths}, Before: before, After: after}
	if b, ok := srv.Bindings[p.Agent]; ok {
		e.Previous = &b
	}
	s.previews[ref] = preview{change: e, key: key, owner: owner, expires: time.Now().Add(5 * time.Minute)}
	return object{"previewId": ref, "warnings": warnings, "files": files}, nil
}

func (s *Service) deploy(ctx context.Context, owner, ref string) error {
	plan, ok := s.previews[ref]
	if !ok || plan.owner != owner || time.Now().After(plan.expires) {
		return conflict("预览已过期或配置有变更，请重新预览。")
	}
	delete(s.previews, ref)
	next := s.data.clone()
	e := plan.change
	e.Time = now()
	srv := next.server(e.ServerID)
	if srv == nil {
		return missing
	}
	srv.Bindings[e.Agent] = binding{ProfileID: e.ProfileID, DeploymentID: e.ID, Key: plan.key}
	srv.Deployed = true
	return s.apply(ctx, next, srv, e)
}

func (d *database) canRollback(e event) bool {
	srv := d.server(e.ServerID)
	return e.Action == "deploy" && srv != nil && srv.Bindings[e.Agent].DeploymentID == e.ID
}

func (s *Service) rollback(ctx context.Context, ref string) error {
	next := s.data.clone()
	original := next.history(ref)
	if original == nil {
		return missing
	}
	if !next.canRollback(*original) {
		return conflict("只能回滚该服务器上此 Agent 最近一次生效的部署。")
	}
	srv := next.server(original.ServerID)
	if original.Previous == nil {
		delete(srv.Bindings, original.Agent)
	} else {
		srv.Bindings[original.Agent] = *original.Previous
	}
	if err := next.validate(); err != nil {
		return err
	}
	e := event{eventInfo: original.eventInfo, Before: original.After, After: original.Before}
	e.ServerName = srv.Name
	e.ID, e.Time, e.Action = id(), now(), "rollback"
	return s.apply(ctx, next, srv, e)
}

func (d *database) record(e event) error {
	if e.Action == "rollback" {
		e.Before = nil
		e.After = nil
		e.Previous = nil
	}
	d.History = append([]event{e}, d.History...)
	if len(d.History) <= 50 {
		return nil
	}
	// Global activity must not evict a different server's only undo point.
	keep := map[string]bool{}
	err := d.walk(func(_ *server, _ string, b binding) error { keep[b.DeploymentID] = true; return nil })
	if err != nil {
		return err
	}
	d.History = append(d.History[:50], slices.DeleteFunc(d.History[50:], func(e event) bool { return !keep[e.ID] })...)
	return nil
}

// Persist the encrypted journal before touching the server. Publish new credentials
// only after the SFTP transaction and read-back both succeed.
func (s *Service) apply(ctx context.Context, next *database, srv *server, e event) error {
	if err := next.record(e); err != nil {
		return err
	}
	current, err := remote.ReadFiles(ctx, srv.Server, e.Paths)
	if err != nil {
		return conflict(err.Error())
	}
	if !maps.EqualFunc(e.Before, current, sameText) {
		return conflict("远端配置已变化，未执行覆盖。请先核对远端文件。")
	}
	hadTunnel := srv.Enabled
	shouldStart := srv.Bindings[e.Agent].Key != nil
	if shouldStart {
		s.cancelRestore(srv.ID)
		if err := s.tunnels.Start(ctx, srv.Server); err != nil {
			return conflict(err.Error())
		}
		srv.Enabled = true
	} else {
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
	if err := remote.WriteFiles(ctx, srv.Server, e.Before, e.After); err != nil {
		restored, readErr := remote.ReadFiles(ctx, srv.Server, e.Paths)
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
	s.checked[srv.ID] = true
	if hadTunnel && !srv.Enabled {
		s.cancelRestore(srv.ID)
		s.tunnels.Stop(srv.ID)
	}
	return nil
}

func (s *Service) recover(ctx context.Context, discard bool) error {
	e := s.data.Pending
	if e == nil {
		return conflict("没有需要恢复的部署。")
	}
	if !discard {
		srv := s.data.server(e.ServerID)
		if srv == nil {
			return missing
		}
		current, err := remote.ReadFiles(ctx, srv.Server, e.Paths)
		if err != nil {
			return conflict(err.Error())
		}
		for k, v := range current {
			if !sameText(v, e.Before[k]) && !sameText(v, e.After[k]) {
				return conflict("有文件已被其他程序修改，不能自动覆盖。请先手动核对。")
			}
		}
		if err := remote.WriteFiles(ctx, srv.Server, current, e.Before); err != nil {
			return conflict(err.Error())
		}
	}
	next := s.data.clone()
	next.Pending = nil
	return s.commit(next)
}
