package engine

import (
	"fmt"

	"github.com/commonfabric/bay/internal/manifest"
)

// RecordSession stores the conversation that an agent reports in a pane,
// replacing the one before it.
func (e *Engine) RecordSession(dockName, bayID, surface string, session manifest.AgentSession) error {
	return e.updateSession(dockName, bayID, surface, func(s *manifest.Surface) bool {
		s.Session = &session
		return true
	})
}

// EndSession removes a pane's conversation. It leaves one with another ID,
// which a later start reported.
func (e *Engine) EndSession(dockName, bayID, surface, id string) error {
	return e.updateSession(dockName, bayID, surface, func(s *manifest.Surface) bool {
		if s.Session == nil || s.Session.ID != id {
			return false
		}
		s.Session = nil
		return true
	})
}

func (e *Engine) updateSession(dockName, bayID, surface string, fn func(*manifest.Surface) bool) error {
	return e.withManifestMaybe(func(m *manifest.Manifest) (bool, error) {
		dock := m.FindDock(dockName)
		if dock == nil {
			return false, fmt.Errorf("unknown dock %q", dockName)
		}
		bay := dock.FindBayByID(bayID)
		if bay == nil {
			return false, fmt.Errorf("bay %q not found in dock %q", bayID, dockName)
		}
		s := bay.FindSurface(surface)
		if s == nil {
			return false, fmt.Errorf("surface %q not found in bay %s:%s", surface, dockName, bayID)
		}
		return fn(s), nil
	})
}
