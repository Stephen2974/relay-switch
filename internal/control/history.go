package control

import (
	"slices"
	"strings"
)

var unsafeHistory = conflict("备份链不完整或无法核对原网关密钥，未修改备份及配置。")

// A terminal gateway binding is a credential needed by the retained snapshot,
// not permission to follow a deleted history ID or to silently issue a new key.
func (e event) safeGatewayRestore() bool {
	b := e.restoreBinding()
	if e.RestoreGateway != nil && (e.Previous != nil || b.DeploymentID != "" || b.Key == nil) {
		return false
	}
	if b == nil || b.Key == nil {
		return true
	}
	if b.Key.Token == "" || b.Key.RouteID == "" || b.ProfileID == "" {
		return false
	}
	for _, path := range e.Paths {
		if text := e.Before[path]; text != nil && strings.Contains(*text, b.Key.Token) {
			return true
		}
	}
	return false
}

func (s *Service) trimHistory(ref string, keep int) (object, error) {
	if _, err := s.target(ref); err != nil {
		return nil, err
	}
	switch keep {
	case 1, 5, 10, 25:
	default:
		return nil, problem{422, "每个 Agent 可保留 1、5、10 或 25 次备份。"}
	}
	next := s.data.clone()
	count, err := next.trim(next.server(ref), keep)
	if err != nil {
		return nil, err
	}
	removed := len(s.data.History) - len(next.History)
	if removed != 0 {
		if err := next.validate(); err != nil {
			return nil, err
		}
		if err := s.commit(next); err != nil {
			return nil, err
		}
	}
	return object{"ok": true, "removed": removed, "historyCount": count}, nil
}

// trim is called only by an explicit history/trim request, on a private clone.
// Follow each live binding's undo chain. The newest N rows by date can include
// already reverted deployments, so chronological pruning would lose backups.
func (d *database) trim(srv *server, keep int) (int, error) {
	events := map[string]*event{}
	for i := range d.History {
		e := &d.History[i]
		if e.ServerID == srv.ID {
			if e.ID == "" || events[e.ID] != nil {
				return 0, unsafeHistory
			}
			events[e.ID] = e
		}
	}
	retain := map[string]bool{}
	for agent, current := range srv.Bindings {
		for n := 1; current.DeploymentID != ""; n++ {
			e := events[current.DeploymentID]
			if e == nil || retain[e.ID] || e.Action != "deploy" || e.Agent != agent || e.ProfileID != current.ProfileID ||
				len(e.Paths) == 0 || len(e.Before) != len(e.Paths) || len(e.After) != len(e.Paths) || !e.safeGatewayRestore() {
				return 0, unsafeHistory
			}
			for _, name := range e.Paths {
				_, before := e.Before[name]
				_, after := e.After[name]
				if !before || !after {
					return 0, unsafeHistory
				}
			}
			retain[e.ID] = true
			if e.Previous == nil {
				break
			}
			current = *e.Previous
			if n == keep {
				// Before and After remain byte-exact, including explicit auth
				// files. Plain files no longer require an older profile to exist.
				e.Previous = nil
				// This is still a valid single undo, but no longer proves
				// what existed before Relay first touched this Agent.
				e.Truncated = true
				if current.Key != nil {
					terminal := current
					terminal.DeploymentID = ""
					e.RestoreGateway = &terminal
					if !e.safeGatewayRestore() {
						return 0, unsafeHistory
					}
				}
				break
			}
		}
	}

	// Different Agents may have crossed a preset's boundary at different
	// times. Do not present a partial batch as a full preset rollback.
	split := map[string]bool{}
	d.History = slices.DeleteFunc(d.History, func(e event) bool {
		if e.ServerID != srv.ID || retain[e.ID] {
			return false
		}
		if e.BatchID != "" {
			split[e.BatchID] = true
		}
		return true
	})
	for i := range d.History {
		e := &d.History[i]
		if e.ServerID == srv.ID && split[e.BatchID] {
			e.BatchID = ""
		}
	}
	return len(retain), nil
}
