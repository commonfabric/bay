package engine

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/tmux"
)

// dockStampBay stands for the bay in the stamp of a dock-level surface.
const dockStampBay = "-"

// stampOf returns the value of tmux.PaneSurfaceOption for the pane of a
// surface of the bay, or "" for a surface that has no ID. bayID is "" for a
// dock-level surface. The stamp does not name the dock, so it holds when the
// dock is renamed.
func stampOf(bayID string, s *manifest.Surface) string {
	if s == nil || s.ID == 0 {
		return ""
	}
	if bayID == "" {
		bayID = dockStampBay
	}
	return bayID + "/" + strconv.Itoa(s.ID)
}

// stampPane writes the surface's stamp on the pane that was made for it.
func (e *Engine) stampPane(bayID string, s *manifest.Surface) {
	if stamp := stampOf(bayID, s); stamp != "" && s.Tmux != nil && s.Tmux.PaneID != "" {
		_ = e.Tmux.SetPaneOption(s.Tmux.PaneID, tmux.PaneSurfaceOption, stamp)
	}
}

// surfacePanes returns the panes recorded for the surfaces of a bay, or of
// the dock when bayID is "".
func surfacePanes(bayID string, surfaces []manifest.Surface) []tmux.RecordedPane {
	var panes []tmux.RecordedPane
	for i := range surfaces {
		if t := surfaces[i].Tmux; t != nil && t.WindowID != "" {
			panes = append(panes, tmux.RecordedPane{WindowID: t.WindowID, PaneID: t.PaneID, Stamp: stampOf(bayID, &surfaces[i])})
		}
	}
	return panes
}

// ownerOf returns the dock's session as the owner of recorded IDs, with no
// panes: only the session's ID shows an ID to be its own.
func ownerOf(dock *manifest.Dock) tmux.Owner {
	return tmux.Owner{Session: dock.Name, ID: dock.SessionID}
}

// bayOwner returns the owner of the pane and window IDs recorded for the
// bay. Only the bay's own panes can show one of them to be the bay's: the
// record of another bay of the dock may have the same IDs, from another tmux
// server.
func bayOwner(dock *manifest.Dock, bay *manifest.Bay) tmux.Owner {
	o := ownerOf(dock)
	o.Panes = surfacePanes(bay.ID, bay.Surfaces)
	return o
}

// dockSurfaceOwner is bayOwner for a dock-level surface.
func dockSurfaceOwner(dock *manifest.Dock, s *manifest.Surface) tmux.Owner {
	o := ownerOf(dock)
	o.Panes = surfacePanes("", []manifest.Surface{*s})
	return o
}

// recordedIDs says whether pane and window IDs recorded for a dock name
// panes and windows of the dock's tmux session.
type recordedIDs int

const (
	// idsHold: the session has the ID the dock's record has, or each
	// pane asked about is in its window of the session with its stamp.
	idsHold recordedIDs = iota
	// idsOfNoSession: the dock has no session, or tmux did not answer.
	idsOfNoSession
	// idsOfAnotherSession: the session has another ID or none, and a pane
	// asked about does not have its stamp. tmux was restarted, or a
	// recovery has made panes and not saved them. A recorded ID may name
	// a pane or window of another bay.
	idsOfAnotherSession
)

// sessionState reads whether the owner's session has the owner's ID. What it
// returns can be out of date at once; a command that changes a pane or window
// by a recorded ID uses the tmux commands that check the owner themselves.
func sessionState(t tmux.Interface, o tmux.Owner) recordedIDs {
	if ok, err := t.HasSession(o.Session); err != nil || !ok {
		return idsOfNoSession
	}
	marker, err := t.GetSessionOption(o.Session, sessionIDOption)
	if err != nil {
		return idsOfNoSession
	}
	if o.ID == "" || marker != o.ID {
		return idsOfAnotherSession
	}
	return idsHold
}

// standing is sessionState for the recorded panes of what a command is about
// to close: they also hold when the session has another ID and every one of
// them is shown to be the owner's by its stamp.
func (e *Engine) standing(o tmux.Owner, panes []tmux.RecordedPane) recordedIDs {
	state := sessionState(e.Tmux, o)
	if state != idsOfAnotherSession {
		return state
	}
	inSession := map[string]bool{}
	windows, err := e.Tmux.ListWindows(o.Session)
	if err != nil {
		return idsOfAnotherSession
	}
	for _, w := range windows {
		inSession[w.ID] = true
	}
	for _, p := range panes {
		if p.Stamp == "" || p.PaneID == "" || !inSession[p.WindowID] {
			return idsOfAnotherSession
		}
		inWindow, err := e.Tmux.ListPanes(p.WindowID)
		if err != nil {
			return idsOfAnotherSession
		}
		found := false
		for _, live := range inWindow {
			found = found || live.ID == p.PaneID
		}
		if stamp, err := e.Tmux.GetPaneOption(p.PaneID, tmux.PaneSurfaceOption); !found || err != nil || stamp != p.Stamp {
			return idsOfAnotherSession
		}
	}
	return idsHold
}

// NotOwnerError is returned by a close that changed nothing, because the
// dock's tmux session is not the one the panes were recorded in and the
// panes are not marked as those of what is being closed.
type NotOwnerError struct {
	What string // what was to be closed
	Dock string
	// Unmarked: the dock's record has no session ID.
	Unmarked bool
}

func (err *NotOwnerError) Error() string {
	if err.Unmarked {
		return fmt.Sprintf("not closing %s, and nothing was changed: bay cannot tell which tmux panes are its own. The record of dock %q has no session ID, and these panes do not have bay's mark. `bay recover` does not take over panes that run: it makes a second pane for each surface. `bay dock close %s` closes the dock's whole session", err.What, err.Dock, err.Dock)
	}
	return fmt.Sprintf("not closing %s, and nothing was changed: bay cannot tell which tmux panes are its own. The tmux session %q is not the one they were recorded in (tmux was restarted, or a recovery has not finished). Run `bay recover`, or wait for the recovery to finish, and close it then", err.What, err.Dock)
}

// Short is the error in one line, for the tmux message line.
func (err *NotOwnerError) Short() string {
	if err.Unmarked {
		return fmt.Sprintf("bay: not closed: bay cannot tell which panes of %q are its own. See `bay doctor`.", err.Dock)
	}
	return fmt.Sprintf("bay: not closed: the tmux session %q is not the one bay recorded. Run `bay recover` first.", err.Dock)
}

// SessionHolds reports whether the IDs recorded for dock are of its session.
func SessionHolds(t tmux.Interface, dock *manifest.Dock) bool {
	return sessionState(t, ownerOf(dock)) == idsHold
}

// OwnerOfBay returns the owner of the pane and window IDs recorded for the
// bay.
func OwnerOfBay(dock *manifest.Dock, bay *manifest.Bay) tmux.Owner {
	return bayOwner(dock, bay)
}

// notOwner is the error of a close of what that changed nothing.
func notOwner(what string, dock *manifest.Dock) error {
	return &NotOwnerError{What: what, Dock: dock.Name, Unmarked: dock.SessionID == ""}
}

// sessionIsAnother reports whether the dock has a session that is not the
// one its IDs were recorded in.
func (e *Engine) sessionIsAnother(dock *manifest.Dock) bool {
	return sessionState(e.Tmux, ownerOf(dock)) == idsOfAnotherSession
}

// killSessionOf kills the owner's session, and reports whether the dock has
// a session that nothing shows to be the owner's, which was left.
func (e *Engine) killSessionOf(o tmux.Owner) (leftOpen bool) {
	if ok, err := e.Tmux.HasSession(o.Session); err != nil || !ok {
		return false
	}
	return errors.Is(e.Tmux.KillSessionOf(o), tmux.ErrNotOwner)
}

// warnLeftOpen says that what was closed in the record kept its panes,
// because the dock's session stopped being the owner's between the check
// that a close makes before it changes the record and the tmux command.
func (e *Engine) warnLeftOpen(what, dockName string) {
	var w io.Writer = os.Stderr
	if e.Stderr != nil {
		w = e.Stderr
	}
	fmt.Fprintf(w, "bay: closed %s in the record, but closed no tmux pane for it. The tmux session %q changed while the command ran: tmux was restarted, or a recovery started. If a pane for it is open, close that pane by hand.\n", what, dockName)
}

// killWindowsOf kills the windows recorded for something that was closed in
// the record, when they are the owner's. keep, when set, is called with the
// session and each window before the window is killed, to keep the session
// open without it. killWindowsOf reports whether a window was left because
// nothing shows it to be the owner's.
func (e *Engine) killWindowsOf(o tmux.Owner, windowIDs []string, keep func(session, windowID string)) (leftOpen bool) {
	if len(windowIDs) == 0 {
		return false
	}
	if ok, err := e.Tmux.HasSession(o.Session); err != nil || !ok {
		return false
	}
	for _, id := range windowIDs {
		if keep != nil && e.standing(o, panesInWindow(o, id)) == idsHold {
			keep(o.Session, id)
		}
		if _, err := e.Tmux.KillWindowOf(o, id); errors.Is(err, tmux.ErrNotOwner) {
			leftOpen = true
		}
	}
	return leftOpen
}

// panesInWindow returns the owner's panes recorded in the window.
func panesInWindow(o tmux.Owner, windowID string) []tmux.RecordedPane {
	var panes []tmux.RecordedPane
	for _, p := range o.Panes {
		if p.WindowID == windowID {
			panes = append(panes, p)
		}
	}
	return panes
}
