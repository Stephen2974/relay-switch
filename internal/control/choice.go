package control

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/Stephen2974/relay-switch/internal/gateway"
	"github.com/Stephen2974/relay-switch/internal/profiles"
)

// A one-off selection in the model picker becomes a reusable record only when
// the corresponding file transaction commits. Cancelling leaves no catalogue
// entries, keys, routes or files behind.
type choice struct {
	Agent      string `json:"agent"`
	ProviderID string `json:"providerId"`
	Model      string `json:"model"`
	RouteID    string `json:"routeId"`
	Gateway    bool   `json:"gateway"`
	Effort     string `json:"effort"`
}

func (d *database) autoRoute(t gateway.Target) (string, error) {
	for _, r := range d.Routes {
		if len(r.Targets) == 1 && r.Targets[0] == t && strings.HasPrefix(r.Name, "relay-") {
			return r.ID, nil
		}
	}
	label := strings.Trim(aliasCharacters(t.Model), "-._")
	if len(label) > 36 {
		label = label[:36]
	}
	if label == "" {
		label = "model"
	}
	r := gateway.Route{Name: "relay-" + label + "-" + id()[:6], Strategy: "priority", Targets: []gateway.Target{t}}
	raw, _ := json.Marshal(r)
	return d.save("routes", raw)
}

func aliasCharacters(v string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '.' || r == '_' {
			return r
		}
		return '-'
	}, v)
}

func (d *database) quick(c choice) (*profiles.Profile, bool, error) {
	if !slices.Contains(agentOrder, c.Agent) {
		return nil, false, invalid
	}
	p := profiles.Profile{Agent: c.Agent, Effort: c.Effort}
	if c.RouteID != "" {
		r := d.route(c.RouteID)
		if r == nil || c.ProviderID != "" || c.Model != "" {
			return nil, false, invalid
		}
		p.Mode, p.RouteID, p.Name = "gateway", r.ID, r.Name
	} else {
		u := d.provider(c.ProviderID)
		model := strings.TrimSpace(c.Model)
		if u == nil || !validAgentModel(c.Agent, model) {
			return nil, false, invalid
		}
		if c.Gateway && !modelPattern.MatchString(model) {
			return nil, false, bad("网关上游需要实际模型 ID，请移除 Claude Code 的 [1m] 后缀。")
		}
		if (u.Protocol == "gemini") != (p.Agent == "gemini") {
			return nil, false, bad("Gemini 需要使用原生协议。")
		}
		p.Name = u.Name + " · " + model
		if c.Gateway {
			ref, err := d.autoRoute(gateway.Target{ProviderID: u.ID, Model: model})
			if err != nil {
				return nil, false, err
			}
			p.Mode, p.RouteID = "gateway", ref
		} else {
			if u.Protocol != profiles.Protocols[c.Agent] {
				return nil, false, bad("当前 Agent 需要通过网关使用此协议。")
			}
			p.Mode, p.ProviderID, p.Model = "direct", u.ID, model
		}
	}
	for i, v := range d.Profiles {
		candidate := p
		candidate.ID, candidate.Name = v.ID, v.Name
		if candidate == v {
			return &d.Profiles[i], false, nil
		}
	}
	name := []rune(p.Name)
	if len(name) > 72 {
		name = name[:72]
	}
	for n := 1; ; n++ {
		p.Name = string(name)
		if n > 1 {
			p.Name += fmt.Sprintf(" (%d)", n)
		}
		if !slices.ContainsFunc(d.Profiles, func(v profiles.Profile) bool { return v.Agent == p.Agent && strings.EqualFold(v.Name, p.Name) }) {
			break
		}
	}
	raw, _ := json.Marshal(p)
	ref, err := d.save("profiles", raw)
	return d.profile(ref), true, err
}

func (d *database) selections(in input) ([]profiles.Profile, string, bool, error) {
	if in.Quick != nil && in.PresetID == "" && in.ProfileID == "" {
		p, newProfile, err := d.quick(*in.Quick)
		if err != nil {
			return nil, "", false, err
		}
		return []profiles.Profile{*p}, p.Name, newProfile, nil
	}
	if in.PresetID != "" && in.ProfileID == "" && in.Quick == nil {
		scheme := d.preset(in.PresetID)
		if scheme == nil {
			return nil, "", false, missing
		}
		var result []profiles.Profile
		for _, agent := range agentOrder {
			if ref, ok := scheme.Picks[agent]; ok {
				p := d.profile(ref)
				if p == nil || p.Agent != agent {
					return nil, "", false, missing
				}
				result = append(result, *p)
			}
		}
		if len(result) == 0 {
			return nil, "", false, invalid
		}
		return result, scheme.Name, false, nil
	}
	if p := d.profile(in.ProfileID); p != nil && in.PresetID == "" && in.Quick == nil {
		return []profiles.Profile{*p}, p.Name, false, nil
	}
	return nil, "", false, invalid
}
