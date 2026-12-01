package engine

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/commonfabric/bay/internal/manifest"
)

// PaneAddressOption is the tmux option on a pane that recovery made and has
// not saved yet. It holds the pane's paneAddress.
const PaneAddressOption = "@bay-address"

// paneAddress says which surface a pane is for. A surface number is used again
// after its surface is closed, so the address also has the session and pane
// that the manifest held for the surface when recovery read it. The address
// holds while the manifest still has both, which ends with the first save.
type paneAddress struct {
	Dock    string `json:"dock"`
	Bay     string `json:"bay"`
	Surface int    `json:"surface"`
	Session string `json:"session"`
	Pane    string `json:"pane"`
}

// ErrNoPaneAddress means that a pane has no address that holds.
var ErrNoPaneAddress = errors.New("the pane has no address that holds")

// setPaneAddress writes the address of s on the pane that recovery made for
// it. Without one, a conversation in the pane is recorded only once the pane
// is saved.
func (e *Engine) setPaneAddress(dockName string, bay *manifest.Bay, s *manifest.Surface, paneID string, read recordedPanes) {
	ids, known := read.ids[s]
	if !known || bay.ID == "" || s.ID == 0 || s.Type == manifest.SurfaceTypeShell {
		return
	}
	data, err := json.Marshal(paneAddress{Dock: dockName, Bay: bay.ID, Surface: s.ID, Session: read.sessionID, Pane: ids.pane})
	if err != nil {
		return
	}
	_ = e.Tmux.SetPaneOption(paneID, PaneAddressOption, string(data))
}

// clearPaneAddresses removes the addresses of saved panes.
func (e *Engine) clearPaneAddresses(created map[*manifest.Surface]bool) {
	for s := range created {
		if s.Tmux != nil && s.Tmux.PaneID != "" && s.Type != manifest.SurfaceTypeShell {
			_ = e.Tmux.SetPaneOption(s.Tmux.PaneID, PaneAddressOption, "")
		}
	}
}

// RecordSessionByAddress is RecordSession for a pane that recovery made and
// has not saved yet. It returns ErrNoPaneAddress when the pane has no address
// that holds.
func (e *Engine) RecordSessionByAddress(paneID string, session manifest.AgentSession) error {
	return e.updateSessionByAddress(paneID, func(s *manifest.Surface) bool {
		s.Session = &session
		return true
	})
}

// EndSessionByAddress is EndSession for such a pane.
func (e *Engine) EndSessionByAddress(paneID, id string) error {
	return e.updateSessionByAddress(paneID, func(s *manifest.Surface) bool {
		if s.Session == nil || s.Session.ID != id {
			return false
		}
		s.Session = nil
		return true
	})
}

func (e *Engine) updateSessionByAddress(paneID string, fn func(*manifest.Surface) bool) error {
	value, err := e.Tmux.GetPaneOption(paneID, PaneAddressOption)
	if err != nil || value == "" {
		return ErrNoPaneAddress
	}
	var a paneAddress
	if err := json.Unmarshal([]byte(value), &a); err != nil {
		return fmt.Errorf("%w: %q: %v", ErrNoPaneAddress, value, err)
	}
	return manifest.LockedUpdateMaybeWithin(e.manifestPath, sessionLockWait, func(m *manifest.Manifest) (bool, error) {
		dock := m.FindDock(a.Dock)
		if dock == nil || dock.SessionID != a.Session {
			return false, ErrNoPaneAddress
		}
		bay := dock.FindBayByID(a.Bay)
		if bay == nil {
			return false, ErrNoPaneAddress
		}
		s := bay.FindSurfaceByID(a.Surface)
		if s == nil || s.Tmux == nil || s.Tmux.PaneID != a.Pane {
			return false, ErrNoPaneAddress
		}
		return fn(s), nil
	})
}
