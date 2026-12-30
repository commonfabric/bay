package engine

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/panes"
)

const placeholderName = "~"

// newSessionID generates a fresh session identity. var (not const-fn)
// so tests can swap in deterministic IDs.
var newSessionID = func() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// ensureSession ensures a tmux session named `name` exists and carries
// a known @bay-session-id marker. It does NOT persist the manifest —
// the caller writes the returned session ID at the moment that's
// race-safe for its flow (see docs/design/session-identity.md).
//
// expectedSessionID is the manifest's stored Dock.SessionID for this
// dock (empty for fresh docks). Behavior matrix:
//
//   - no session                        → create + tag with new UUID
//   - session, marker empty             → tag with new UUID (claim)
//   - session, marker matches expected  → no-op, return existing
//   - session, marker mismatched        → re-tag with new UUID (claim)
//   - session, marker set, expected ""  → adopt the existing marker
//
// Returns the UUID that the session's marker now holds.
func (e *Engine) ensureSession(name, expectedSessionID string) (string, error) {
	created, err := e.makeSession(name)
	if err != nil {
		return "", err
	}
	if created {
		return e.tagSession(name)
	}

	marker, err := e.Panes.Marker(panes.OnGroup(name), panes.GroupIDMarker)
	if err != nil {
		return "", fmt.Errorf("reading the tmux session's marker: %w", err)
	}
	switch {
	case marker != "" && marker == expectedSessionID:
		// Steady state — leave both sides alone.
		return marker, nil
	case marker != "" && expectedSessionID == "":
		// Tmux is tagged but the manifest hasn't recorded a SessionID
		// yet. Adopt the existing marker rather than churning a new
		// one (covers the post-failure recovery path).
		return marker, nil
	default:
		// (empty, empty)        → first-time claim for a legacy session
		// (empty, set)          → session was recreated without bay's marker
		// (set, set, different) → session was recreated since bay last ran
		return e.tagSession(name)
	}
}

// makeSession makes the named session when there is none, with its first
// window marked as a placeholder, and does not tag it. It reports whether it
// made the session. It is false when another command made it meanwhile.
func (e *Engine) makeSession(name string) (bool, error) {
	exists, err := e.Panes.HasGroup(name)
	if err != nil {
		return false, fmt.Errorf("checking tmux session: %w", err)
	}
	if exists {
		return false, nil
	}
	if err := e.Panes.NewGroup(name); err != nil {
		if exists, existsErr := e.Panes.HasGroup(name); existsErr == nil && exists {
			return false, nil
		}
		return false, fmt.Errorf("creating tmux session: %w", err)
	}
	windows, err := e.Panes.ListTabs(name)
	if err == nil && len(windows) > 0 {
		_ = e.Panes.SetMarker(panes.OnTab(windows[0].ID), panes.PlaceholderMarker, "1")
		_ = e.Panes.RenameTab(windows[0].ID, placeholderName)
	}
	return true, nil
}

// tagSession sets a fresh @bay-session-id on the named session and
// returns the UUID it set. Called from every ensureSession branch
// that needs to (re-)tag.
func (e *Engine) tagSession(name string) (string, error) {
	id := newSessionID()
	if err := e.Panes.SetMarker(panes.OnGroup(name), panes.GroupIDMarker, id); err != nil {
		return "", fmt.Errorf("tagging tmux session: %w", err)
	}
	return id, nil
}

// adoptSession tags the dock's session when it has no tag, and records its
// ID in dock. A session with another ID than the recorded one is not changed,
// and neither is the record: its tag can be that of a bay with another
// record. The ID of a dock with recorded tmux surfaces is not changed either,
// so that the surfaces are kept until bay recover. The caller holds the lock
// of the dock's record, so that of several commands that adopt a session one
// tags it, and the others find the ID recorded.
func (e *Engine) adoptSession(dock *manifest.Dock) error {
	id, err := e.Panes.Marker(panes.OnGroup(dock.Name), panes.GroupIDMarker)
	if err != nil {
		return fmt.Errorf("reading the tmux session's marker: %w", err)
	}
	tagged := id != ""
	if !tagged {
		if id, err = e.tagSession(dock.Name); err != nil {
			return err
		}
	}
	if dockHasRecordedTmuxSurfaces(dock) || (tagged && dock.SessionID != "") {
		return nil
	}
	dock.SessionID = id
	return nil
}

// ensureSessionForBay is the BayNew flavor of ensureSession.
// Differs from ensureSession in two ways:
//
//  1. When the session already exists, the marker is NOT touched —
//     BayNew has no way to refresh stale pane IDs in pre-existing
//     bays, so claiming/re-tagging here would convert
//     "preserved" surfaces into "stripped" surfaces on the next
//     SyncAll. The user runs `bay recover` to reconcile after a
//     restart.
//  2. The returned `sessionCreated` reports whether bay just brought
//     the session into existence. The caller still has to decide
//     whether persisting that new marker is safe: a dock may have
//     existing manifest surfaces even when its tmux session is gone.
//
// With adopt, a created session is not tagged: the caller calls
// adoptSession when it holds the record's lock.
//
// Returns (sessionCreated, err).
func (e *Engine) ensureSessionForBay(name string, adopt bool) (bool, error) {
	created, err := e.makeSession(name)
	if err != nil || !created || adopt {
		return created, err
	}
	if _, err := e.tagSession(name); err != nil {
		return false, err
	}
	return true, nil
}

// dockHasRecordedTmuxSurfaces reports whether the dock's manifest
// holds any surfaces with tmux attrs. Used as a "do we have something
// to be wrong about?" check by the legacy backfill in syncAll and the
// session-ID persistence decision in BayNew. Liveness of the recorded
// IDs against the live tmux server is deliberately NOT consulted —
// pane/window IDs are server-local and reset on restart, so a fresh
// same-name session may have ID collisions with records from a dead
// server.
func dockHasRecordedTmuxSurfaces(dock *manifest.Dock) bool {
	if dock == nil {
		return false
	}
	for i := range dock.Surfaces {
		if dock.Surfaces[i].Tmux != nil {
			return true
		}
	}
	for i := range dock.Bays {
		bay := &dock.Bays[i]
		for j := range bay.Surfaces {
			if bay.Surfaces[j].Tmux != nil {
				return true
			}
		}
	}
	return false
}

// invalidateRecordedTmuxAttrs zeroes recorded pane/window IDs on
// every surface in the dock. Recover calls this when
// applyRecoveredSessionID detects the live session is not the one
// the manifest's IDs were issued by — without it, the recover loop
// would happily reconcile against panes/windows that share an ID
// with the records but belong to a foreign session (tmux IDs are
// server-local and reset on restart).
func invalidateRecordedTmuxAttrs(dock *manifest.Dock) {
	if dock == nil {
		return
	}
	for i := range dock.Surfaces {
		if dock.Surfaces[i].Tmux != nil {
			dock.Surfaces[i].Tmux.PaneID = ""
			dock.Surfaces[i].Tmux.WindowID = ""
		}
	}
	for i := range dock.Bays {
		bay := &dock.Bays[i]
		for j := range bay.Surfaces {
			if bay.Surfaces[j].Tmux != nil {
				bay.Surfaces[j].Tmux.PaneID = ""
				bay.Surfaces[j].Tmux.WindowID = ""
			}
		}
	}
}

// cleanPlaceholders removes unused placeholder windows from a session.
// A placeholder is unused if cursor_y <= 1 (no commands have been run).
// A session whose windows are all placeholders keeps them, because it ends
// with its last window.
func (e *Engine) cleanPlaceholders(session string) {
	windows, err := e.Panes.ListTabs(session)
	if err != nil {
		return
	}
	var placeholders []panes.Tab
	for _, win := range windows {
		val, err := e.Panes.Marker(panes.OnTab(win.ID), panes.PlaceholderMarker)
		if err == nil && val == "1" {
			placeholders = append(placeholders, win)
		}
	}
	if len(placeholders) == len(windows) {
		return
	}
	for _, win := range placeholders {
		// Check if the placeholder has been used
		panes, err := e.Panes.ListPanes(win.ID)
		if err != nil || len(panes) == 0 {
			_ = e.Panes.CloseTab(win.ID)
			continue
		}
		cursorY, err := e.Panes.CursorRow(panes[0].ID)
		if err != nil {
			continue // can't determine, leave it
		}
		if cursorY <= 1 {
			_ = e.Panes.CloseTab(win.ID)
		}
		// If cursor has moved, the user is using it — leave it alone
	}
}

// ensurePlaceholderIfLastWindow checks if killing windowID would leave the
// session empty, and if so, creates a placeholder first.
func (e *Engine) ensurePlaceholderIfLastWindow(session, windowID string) {
	windows, err := e.Panes.ListTabs(session)
	if err != nil {
		return
	}
	// Count non-placeholder windows (excluding the one about to be killed)
	remaining := 0
	for _, win := range windows {
		if win.ID == windowID {
			continue
		}
		val, _ := e.Panes.Marker(panes.OnTab(win.ID), panes.PlaceholderMarker)
		if val != "1" {
			remaining++
		}
	}
	if remaining > 0 {
		return // other real windows exist
	}
	// This is the last real window — create a placeholder to keep the session alive
	e.addPlaceholder(session)
}

// keepSessionWithout adds a placeholder to the session when windowID, which
// is about to be killed, is its only window.
func (e *Engine) keepSessionWithout(session, windowID string) {
	windows, err := e.Panes.ListTabs(session)
	if err != nil {
		return
	}
	for _, win := range windows {
		if win.ID != windowID {
			return
		}
	}
	e.addPlaceholder(session)
}

// addPlaceholder adds a placeholder window to the session.
func (e *Engine) addPlaceholder(session string) {
	phID, err := e.Panes.OpenTab(session, placeholderName, "")
	if err != nil {
		return
	}
	_ = e.Panes.SetMarker(panes.OnTab(phID), panes.PlaceholderMarker, "1")
}

// firstPane returns the first pane of a window. A window with no pane is an
// error, because tmux takes an empty pane ID to mean the current pane.
func (e *Engine) firstPane(windowID string) (string, error) {
	panes, err := e.Panes.ListPanes(windowID)
	if err != nil {
		return "", fmt.Errorf("listing the panes of the new window: %w", err)
	}
	if len(panes) == 0 || panes[0].ID == "" {
		return "", fmt.Errorf("the new window %s has no pane", windowID)
	}
	return panes[0].ID, nil
}
