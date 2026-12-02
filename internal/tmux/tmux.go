// Package tmux provides an interface for tmux operations needed by bay.
package tmux

import (
	"errors"
	"time"
)

// Interface defines tmux operations that bay needs.
type Interface interface {
	// Sessions
	HasSession(name string) (bool, error)
	NewSession(name string) error
	KillSession(name string) error
	// KillSessionOf is KillSession when the session is the owner's. The
	// error is ErrNotOwner when it is not.
	KillSessionOf(o Owner) error
	RenameSession(oldName string, newName string) error
	ListSessions() ([]Session, error)
	SetSessionOption(session string, option string, value string) error
	// GetSessionOption returns the value of a session-scoped user option.
	// Returns "" with nil error when the option is unset (the normal
	// "untagged" state for an existing session).
	GetSessionOption(session string, option string) (string, error)

	// Windows
	NewWindow(session string, name string, cwd string) (string, error) // returns tmux window ID like "@4"
	// NewWindowInBackground is NewWindow without making the window the
	// session's current one.
	NewWindowInBackground(session string, name string, cwd string) (string, error)
	KillWindow(windowID string) error
	// KillWindowOf kills the window when the owner's session has it, and
	// reports whether it did. The session and the window are checked and
	// the window is killed by one tmux command. The error is ErrNotOwner
	// when the session is not the owner's.
	KillWindowOf(o Owner, windowID string) (bool, error)
	// RenameWindowOf is RenameWindow with the checks of KillWindowOf.
	RenameWindowOf(o Owner, windowID string, name string) (bool, error)
	RenameWindow(windowID string, name string) error
	SetWindowOption(windowID string, option string, value string) error
	UnsetWindowOption(windowID string, option string) error
	GetWindowOption(windowID string, option string) (string, error)
	ListWindows(session string) ([]Window, error)
	WindowExists(windowID string) (bool, error)
	FindWindowByName(session string, name string) (string, error) // returns window ID
	// SelectWindow, MoveWindow and MoveWindowAfter name the session as well as
	// the window, because a window can be linked into more than one session.
	SelectWindow(session, windowID string) error

	// Panes
	SelectPane(paneID string) error
	// SplitWindow splits a tmux window or pane, returning the new pane ID.
	// When before is true, uses `split-window -fb` to insert the new pane
	// at the root position of the layout group (used by undo-close to
	// restore a closed root pane in place).
	SplitWindow(targetID string, dir string, cwd string, before bool) (string, error)
	KillPane(paneID string) error
	// KillPaneOf is KillWindowOf for the pane of a window. It kills
	// nothing when the window does not have the pane.
	KillPaneOf(o Owner, windowID string, paneID string) (bool, error)
	// SplitWindowOf is SplitWindow on the pane of a window, with the checks
	// of KillPaneOf. With no pane ID it splits the window as SplitWindow
	// does. It is an error when no pane was made.
	SplitWindowOf(o Owner, windowID string, paneID string, dir string, cwd string, before bool) (string, error)
	SendKeys(paneID string, keys string) error
	CapturePane(paneID string, lines int) (string, error)
	RespawnPane(paneID string, cwd string, command string) error
	ListPanes(windowID string) ([]Pane, error)
	GetPanePID(paneID string) (int, error)
	SetPaneOption(paneID string, option string, value string) error
	GetPaneOption(paneID string, option string) (string, error) // "" when it is not set

	// Pane state

	// PaneExists reports whether the pane exists and its process runs. An
	// error means tmux did not answer, so nothing is known about the pane.
	PaneExists(paneID string) (bool, error)
	// PaneSnapshot reads every pane and every session's identity marker
	// in one tmux command, so that all of it comes from one server at one
	// moment. It returns an error, and no snapshot, when tmux did not
	// answer in full.
	PaneSnapshot() (*PaneSnapshot, error)
	GetPaneCursorY(paneID string) (int, error)

	// Current context
	CurrentSession() (string, error)
	CurrentWindowID() (string, error)
	CurrentPaneID() (string, error)
	// CurrentPane reads the current pane with one tmux command.
	CurrentPane() (CurrentPane, error)

	// PaneRecovery returns the RecoveryOption of the pane's session, or "". It
	// is an error when tmux does not answer within limit.
	PaneRecovery(paneID string, limit time.Duration) (string, error)

	// WaitingOrBellWindowIDs returns windows in the session that are waiting
	// for user attention. Two signals are merged because different agents
	// surface readiness differently: Codex rings the terminal bell natively;
	// Claude can bell via Bay's PermissionRequest hook and is also covered
	// by regex prompt patterns; other prompt-driven agents rely on
	// @bay-waiting from the generic regex monitor.
	WaitingOrBellWindowIDs(session string) (map[string]bool, error)

	MoveWindow(session, windowID string, targetIndex int) error
	MoveWindowAfter(session, windowID, afterWindowID string) error
	// MoveWindowAfterInBackground is MoveWindowAfter without making the
	// window the session's current one.
	MoveWindowAfterInBackground(session, windowID, afterWindowID string) error
	FindDockEditorWindow(session string) (string, bool) // returns window ID if @bay-dock-editor=1 exists

	// Client display. durationMs=0 uses tmux's display-time default.
	DisplayMessage(msg string, durationMs int) error
	// DisplayMessageAsync fires tmux display-message without waiting for
	// the child process to return. Use from latency-sensitive contexts
	// (e.g. run-shell keybindings that also do visible tmux work) where
	// the message is purely advisory and blocking on the tmux RPC would
	// delay other UI updates tmux is holding back until run-shell exits.
	DisplayMessageAsync(msg string, durationMs int) error
	DisplayPopup(cmd string) error
	ClientWidth() (int, error)
	// StatusReservedCells returns status-left-length + status-right-length —
	// the maximum cells reserved for status-left and status-right sections.
	// Used to compute how much width is actually available for window tabs.
	StatusReservedCells() (int, error)
}

// Owner is a session together with the SessionIDOption value that it had when
// pane and window IDs were recorded for it. tmux gives the same IDs to other
// panes and windows after a restart, so a recorded ID names what was recorded
// only while the session still has that value.
type Owner struct {
	Session string // the session's name
	ID      string // its SessionIDOption value; "" owns nothing
}

// ErrNotOwner means that no session has the owner's name and its
// SessionIDOption value.
var ErrNotOwner = errors.New("the tmux session is not the one that the IDs were recorded in")

// Session represents a tmux session.
type Session struct {
	Name string
}

// Window represents a tmux window.
type Window struct {
	ID    string // tmux unique ID like "@4"
	Name  string
	Index int
}

// PaneSnapshot is what one tmux server held at one moment.
type PaneSnapshot struct {
	// Markers has an entry for each session: its SessionIDOption value,
	// or "" when the session has none.
	Markers map[string]string
	// Unclear has the sessions whose own value cannot be told, with why.
	// Markers has "" for them.
	Unclear map[string]string
	// Live has the IDs of the panes, in any session, whose process runs.
	Live map[string]bool
}

// CurrentPane is the pane that the calling process runs in.
type CurrentPane struct {
	ID  string
	PID int
	// Address is the PaneAddressOption of the pane, or "".
	Address string
}

// PaneAddressOption is the tmux option on a pane that recovery made and has
// not saved yet. It says which surface the pane is for.
const PaneAddressOption = "@bay-address"

// RecoveryOption is the tmux option on a session that names the last recovery
// that ran in it.
const RecoveryOption = "@bay-recovery"

// Pane represents a tmux pane.
type Pane struct {
	ID     string // tmux pane ID like "%5"
	PID    int
	Active bool
	// Dead is true for a pane whose process has exited but which tmux
	// keeps open (remain-on-exit). Its PID is stale and may since have
	// been given to an unrelated process.
	Dead bool
}
