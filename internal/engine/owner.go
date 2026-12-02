package engine

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/tmux"
)

// ownerOf returns the owner of the pane and window IDs recorded for dock.
func ownerOf(dock *manifest.Dock) tmux.Owner {
	return tmux.Owner{Session: dock.Name, ID: dock.SessionID}
}

// recordedIDs says whether the pane and window IDs recorded for a dock name
// panes and windows of the dock's tmux session.
type recordedIDs int

const (
	// idsHold: the session has the ID the dock's record has.
	idsHold recordedIDs = iota
	// idsOfNoSession: the dock has no session, or tmux did not answer.
	idsOfNoSession
	// idsOfAnotherSession: the session has another ID or none. tmux was
	// restarted, or a recovery has made panes and not saved them. A
	// recorded ID may name a pane or window of another bay.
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

// SessionHolds reports whether the IDs recorded for dock are of its session.
func SessionHolds(t tmux.Interface, dock *manifest.Dock) bool {
	return sessionState(t, ownerOf(dock)) == idsHold
}

func (e *Engine) sessionHolds(dock *manifest.Dock) bool {
	return SessionHolds(e.Tmux, dock)
}

// sessionIsAnother reports whether the dock has a session that is not the
// one its IDs were recorded in.
func (e *Engine) sessionIsAnother(dock *manifest.Dock) bool {
	return sessionState(e.Tmux, ownerOf(dock)) == idsOfAnotherSession
}

// killSessionOf kills the owner's session, and reports whether the dock has
// another session, which was left.
func (e *Engine) killSessionOf(o tmux.Owner) (leftOpen bool) {
	switch sessionState(e.Tmux, o) {
	case idsOfNoSession:
		return false
	case idsOfAnotherSession:
		return true
	}
	return errors.Is(e.Tmux.KillSessionOf(o), tmux.ErrNotOwner)
}

// warnLeftOpen says that what was closed in the record had its recorded panes
// in another session than the dock has now, so that no pane was closed.
func (e *Engine) warnLeftOpen(what, dockName string) {
	var w io.Writer = os.Stderr
	if e.Stderr != nil {
		w = e.Stderr
	}
	fmt.Fprintf(w, "bay: closed %s in the record, but closed no tmux pane for it. The tmux session %q is not the one its panes were recorded in: tmux was restarted, or a recovery has not finished. If a recovery makes a pane for it, close that pane by hand.\n", what, dockName)
}

// killWindowsOf kills the windows recorded for something that was closed in
// the record, when the owner's session has them. keep, when set, is called
// with the session and each window before the window is killed, to keep the
// session open without it. killWindowsOf reports whether the windows are of
// another session and were left.
func (e *Engine) killWindowsOf(o tmux.Owner, windowIDs []string, keep func(session, windowID string)) (leftOpen bool) {
	if len(windowIDs) == 0 {
		return false
	}
	switch sessionState(e.Tmux, o) {
	case idsOfNoSession:
		return false
	case idsOfAnotherSession:
		return true
	}
	for _, id := range windowIDs {
		if keep != nil {
			keep(o.Session, id)
		}
		if _, err := e.Tmux.KillWindowOf(o, id); errors.Is(err, tmux.ErrNotOwner) {
			return true
		}
	}
	return false
}
