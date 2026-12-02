package engine

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/tmux"
)

// paneAddress says which surface a pane is for. It also has the session and
// pane that the manifest held for the surface when recovery read it, and it
// holds only while the manifest has both. It also holds only for the recovery that
// wrote it, until another one starts in the session.
type paneAddress struct {
	Dock    string `json:"dock"`
	Bay     string `json:"bay"`
	Surface int    `json:"surface"`
	Session string `json:"session"`
	Pane    string `json:"pane"`
	Run     string `json:"run"`
}

// ErrNoPaneAddress means that a pane has no address that holds.
var ErrNoPaneAddress = errors.New("the pane has no address that holds")

// setPaneAddress writes the address of s on the pane that recovery made for
// it. Without one, a conversation in the pane is recorded only once the pane
// is saved.
func (e *Engine) setPaneAddress(dockName string, bay *manifest.Bay, s *manifest.Surface, paneID string, read recordedPanes) {
	ids, known := read.ids[s]
	if !known || read.run == "" || bay.ID == "" || s.ID == 0 || s.Type == manifest.SurfaceTypeShell {
		return
	}
	data, err := json.Marshal(paneAddress{Dock: dockName, Bay: bay.ID, Surface: s.ID, Session: read.sessionID, Pane: ids.pane, Run: read.run})
	if err != nil {
		return
	}
	_ = e.Tmux.SetPaneOption(paneID, tmux.PaneAddressOption, string(data))
}

// clearPaneAddresses removes the addresses of saved panes.
func (e *Engine) clearPaneAddresses(created map[*manifest.Surface]bool) {
	for s := range created {
		if s.Tmux != nil && s.Tmux.PaneID != "" && s.Type != manifest.SurfaceTypeShell {
			_ = e.Tmux.SetPaneOption(s.Tmux.PaneID, tmux.PaneAddressOption, "")
		}
	}
}

// beginRecovery names the recovery that starts in the dock's session, which
// ends the addresses of those before it, and then reads the conversations in
// the dock again. What was reported by an earlier recovery's address is then
// known before this one makes panes, and its save drops it. It returns an
// error when it cannot name the recovery, because an earlier one's addresses
// would still hold; recovery of the dock stops there. When it cannot read the
// conversations, the recovery writes no addresses.
func (e *Engine) beginRecovery(dock *manifest.Dock, read *recordedPanes) error {
	run := newSessionID()
	if err := e.Tmux.SetSessionOption(dock.Name, tmux.RecoveryOption, run); err != nil {
		return fmt.Errorf("naming the recovery on session %s: %w", dock.Name, err)
	}
	err := e.withManifestMaybe(func(m *manifest.Manifest) (bool, error) {
		now := m.FindDock(dock.Name)
		if now == nil {
			return false, ErrNoPaneAddress
		}
		readConversations(dock, now, read)
		return false, nil
	})
	if err == nil {
		read.run = run
	}
	return nil
}

// readConversations takes the conversations of now into dock, for the
// surfaces that still have the IDs recovery read.
func readConversations(dock, now *manifest.Dock, read *recordedPanes) {
	for i := range dock.Bays {
		bay := findBayForRecoveryMerge(now, &dock.Bays[i])
		if bay == nil {
			continue
		}
		for j := range dock.Bays[i].Surfaces {
			s := &dock.Bays[i].Surfaces[j]
			if d := findSurfaceForRecoveryMerge(bay, s); d != nil && paneIDsOf(d) == read.ids[s] {
				s.Session = d.Session
			}
		}
	}
}

// RecordSessionByAddress is RecordSession for a pane that recovery made and
// has not saved yet, or has saved since the hook looked. It returns
// ErrNoPaneAddress when the pane has no address that holds.
func (e *Engine) RecordSessionByAddress(pane tmux.CurrentPane, session manifest.AgentSession) error {
	return e.updateSessionByAddress(pane, func(s *manifest.Surface) bool {
		s.Session = &session
		return true
	})
}

// EndSessionByAddress is EndSession for such a pane.
func (e *Engine) EndSessionByAddress(pane tmux.CurrentPane, id string) error {
	return e.updateSessionByAddress(pane, func(s *manifest.Surface) bool {
		if s.Session == nil || s.Session.ID != id {
			return false
		}
		s.Session = nil
		return true
	})
}

func (e *Engine) updateSessionByAddress(pane tmux.CurrentPane, fn func(*manifest.Surface) bool) error {
	if pane.Address == "" {
		return ErrNoPaneAddress
	}
	var a paneAddress
	if err := json.Unmarshal([]byte(pane.Address), &a); err != nil {
		return fmt.Errorf("%w: %q: %v", ErrNoPaneAddress, pane.Address, err)
	}
	return manifest.LockedUpdateMaybeWithin(e.manifestPath, sessionLockWait, func(m *manifest.Manifest) (bool, error) {
		var s *manifest.Surface
		dock := m.FindDock(a.Dock)
		if dock != nil {
			if bay := dock.FindBayByID(a.Bay); bay != nil {
				s = bay.FindSurfaceByID(a.Surface)
			}
		}
		if s == nil || s.Tmux == nil || a.Run == "" {
			return false, ErrNoPaneAddress
		}
		if dock.SessionID != a.Session {
			// The recovery has saved since the hook looked: the pane is
			// the surface's if the manifest says so.
			if s.Tmux.PaneID != pane.ID {
				return false, ErrNoPaneAddress
			}
			return fn(s), nil
		}
		if s.Tmux.PaneID != a.Pane {
			return false, ErrNoPaneAddress
		}
		// beginRecovery reads the conversations under this lock after it
		// names its recovery, so one that names itself after this read
		// finds what is written here.
		now, err := e.Tmux.PaneRecovery(pane.ID, paneRecoveryWait)
		if err != nil {
			return false, fmt.Errorf("reading the recovery of pane %s: %w", pane.ID, err)
		}
		if now != a.Run {
			return false, ErrNoPaneAddress
		}
		return fn(s), nil
	})
}
