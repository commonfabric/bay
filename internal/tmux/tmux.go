// Package tmux provides an interface for tmux operations needed by bay.
package tmux

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Interface defines tmux operations that bay needs.
type Interface interface {
	// Sessions
	HasSession(name string) (bool, error)
	NewSession(name string) error
	KillSession(name string) error
	// KillSessionOf is KillSession when the session has the owner's ID, or
	// one of the owner's panes. The error is ErrNotOwner when it has
	// neither.
	KillSessionOf(o Owner) error
	RenameSession(oldName string, newName string) error
	ListSessions() ([]Session, error)
	SetSessionOption(session string, option string, value string) error
	// GetSessionOption returns the value of a session-scoped user option.
	// Returns "" with nil error when the option is unset (the normal
	// "untagged" state for an existing session).
	GetSessionOption(session string, option string) (string, error)
	// ServerRunning reports whether the tmux server runs. An error means
	// tmux gave another error than finding no server.
	ServerRunning() (bool, error)
	// ServerVariable returns an environment variable of the tmux server's
	// global environment, which is the one it was started with unless a
	// set-environment changed it. It is "" when the variable is not set. An
	// error means tmux did not answer, or no server runs.
	ServerVariable(name string) (string, error)

	// Windows

	// NewWindow makes a window whose first pane starts in the folder cwd.
	// Here and in the other methods, cwd is a plain path: a # in it is an
	// ordinary character and starts no tmux format.
	NewWindow(session string, name string, cwd string) (string, error) // returns tmux window ID like "@4"
	// NewWindowInBackground is NewWindow without making the window the
	// session's current one.
	NewWindowInBackground(session string, name string, cwd string) (string, error)
	KillWindow(windowID string) error
	// KillWindowOf kills the window when it is the owner's, and reports
	// whether it did. The check and the kill are one tmux command. The
	// error is ErrNotOwner when nothing shows the window to be the owner's.
	// With the owner's ID on the session, a window the session does not
	// have is not an error.
	KillWindowOf(o Owner, windowID string) (bool, error)
	// RenameWindowOf is RenameWindow with the checks of KillWindowOf.
	RenameWindowOf(o Owner, windowID string, name string) (bool, error)
	// SetWindowOptionOf is SetWindowOption with the checks of KillWindowOf.
	SetWindowOptionOf(o Owner, windowID string, option string, value string) (bool, error)
	// UnsetWindowOptionOf is UnsetWindowOption with the checks of
	// KillWindowOf.
	UnsetWindowOptionOf(o Owner, windowID string, option string) (bool, error)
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
	SplitWindowOf(o Owner, windowID string, paneID string, dir string, cwd string, before, background bool) (string, error)
	SendKeys(paneID string, keys string) error
	CapturePane(paneID string, lines int) (string, error)
	// CapturePanes is CapturePane for many panes, in few tmux commands. The
	// result has no entry for a pane that does not exist. On an error it
	// has the panes read before it.
	CapturePanes(paneIDs []string, lines int) (map[string]string, error)
	// RespawnPane replaces the pane's process with command. env holds
	// KEY=VALUE strings passed to tmux as -e, which sets them in the
	// respawned process directly rather than through shell quoting;
	// pass nil for surfaces that need no environment of their own.
	RespawnPane(paneID string, cwd string, command string, env []string) error
	ListPanes(windowID string) ([]Pane, error)
	GetPanePID(paneID string) (int, error)
	SetPaneOption(paneID string, option string, value string) error
	GetPaneOption(paneID string, option string) (string, error) // "" when it is not set
	// PaneCommand returns the name of the program that runs in the pane's
	// foreground, as tmux's pane_current_command gives it.
	PaneCommand(paneID string) (string, error)

	// Pane state

	// PaneExists reports whether the pane exists and its process runs. An
	// error means tmux did not answer, so nothing is known about the pane.
	PaneExists(paneID string) (bool, error)
	// ListAllPanes lists every pane of the server. A server that cannot be
	// asked, or is not running, is an error.
	ListAllPanes() ([]Pane, error)
	// ListPaneRows lists every pane of the server with its session,
	// window and folder, in one tmux command. A server that cannot be
	// asked, or is not running, is an error.
	ListPaneRows() ([]PaneRow, error)
	// ServerStarted returns when the tmux server started. It is an error
	// when no server runs.
	ServerStarted() (time.Time, error)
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

	// WaitingOrBellWindowIDs returns windows in the session that are waiting
	// for user attention: a window that rang the bell, or that has a pane
	// whose @bay-waiting is 1. Two signals are merged because different
	// agents surface readiness differently: Codex rings the terminal bell
	// natively; Claude can bell via Bay's PermissionRequest hook and is
	// also covered by regex prompt patterns; other prompt-driven agents
	// rely on @bay-waiting from the generic regex monitor.
	//
	// The agents' turn-complete hooks set @bay-waiting on their pane, and
	// the monitor sets it on the window. A pane that has no value of its
	// own reads its window's, as tmux does.
	WaitingOrBellWindowIDs(session string) (map[string]bool, error)
	// WaitingOrBellPaneIDs returns the panes in the session that are
	// waiting for user attention: a pane whose @bay-waiting is 1, read as
	// for WaitingOrBellWindowIDs, and each pane of a window that rang the
	// bell.
	WaitingOrBellPaneIDs(session string) (map[string]bool, error)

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
	// Popup opens a popup with a title that runs a shell command, at nine
	// tenths of the client's width and height. It closes when the command
	// ends.
	Popup(title, cmd string) error
	ClientWidth() (int, error)
	// StatusReservedCells returns status-left-length + status-right-length —
	// the maximum cells reserved for status-left and status-right sections.
	// Used to compute how much width is actually available for window tabs.
	StatusReservedCells() (int, error)
}

// Owner is a session together with what shows that recorded pane and window
// IDs name what was recorded. tmux gives the same IDs to other panes and
// windows after a restart, so a recorded ID alone names nothing.
//
// A recorded ID is the owner's in either of two cases. The session still has
// the SessionIDOption value that it had when the IDs were recorded. Or the
// pane with a recorded ID, in the recorded window of the session, has the
// PaneSurfaceOption value of the surface it was recorded for. A window is the
// owner's by the first case, or by any pane recorded in it.
type Owner struct {
	Session string         // the session's name
	ID      string         // its SessionIDOption value when the IDs were recorded, or ""
	Panes   []RecordedPane // the recorded panes that can show a pane or window to be the owner's
}

// RecordedPane is the pane recorded for a surface.
type RecordedPane struct {
	WindowID string
	PaneID   string
	Stamp    string // the surface's PaneSurfaceOption value, or ""
}

// PaneSurfaceOption is the tmux option on a pane that names the surface the
// pane was made for. A pane loses it only with the tmux server, so a pane
// that has a surface's value is that surface's pane.
const PaneSurfaceOption = "@bay-surface"

// ErrNotOwner means that nothing shows the pane or window to be the owner's.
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

// PaneRow is one pane as ListPaneRows reports it.
type PaneRow struct {
	Session string
	// SessionID is the session's SessionIDOption value, or "".
	SessionID  string
	WindowID   string
	WindowName string
	// Layout is the window's layout string, as select-layout takes it.
	Layout string
	PaneID string
	PID    int
	Dead   bool
	// Folder is the current folder of the pane's foreground program.
	Folder string
}

// CurrentPane is the pane that the calling process runs in.
type CurrentPane struct {
	ID  string
	PID int
}

// ClearWaitingHooks are the lines of tmux configuration that remove
// @bay-waiting from what comes into view. When a session's current window
// changes (select-window, next-window, a click on its tab), or a client
// changes to another session, the window then shown loses its mark and so
// does its current pane. When a pane is selected, that pane loses its
// mark. After a pane is killed, the pane the client then shows loses its
// mark: in the killed pane's window, that is the pane that became current.
//
// Each removes a mark only when a client shows the window, so a change in
// a window nobody looks at keeps its marks. A control-mode client counts
// as showing its window. Selecting the pane that is already current
// changes nothing and removes nothing, and tmux has no hook for
// last-pane. A mark is removed rather than set to 0, because a pane's
// value hides its window's.
//
// Each hook is set at ClearWaitingHookIndex, so reading tmux.conf again
// replaces it rather than adding a copy, and hooks of the user's own at
// other indexes stay.
var ClearWaitingHooks = []string{
	clearWaitingHook("session-window-changed", "set-option -wu @bay-waiting ; set-option -pu @bay-waiting"),
	clearWaitingHook("client-session-changed", "set-option -wu @bay-waiting ; set-option -pu @bay-waiting"),
	clearWaitingHook("after-select-pane", "set-option -pu @bay-waiting"),
	clearWaitingHook("after-kill-pane", "set-option -pu @bay-waiting"),
}

// StaleClearWaitingHook is a line of tmux configuration that bay has
// written to remove waiting marks and no longer writes, and the hook it
// sets as tmux show-hooks prints it: the hook's name, without the index
// the line left to tmux, and its command.
type StaleClearWaitingHook struct {
	Line, Name, Command string
}

// StaleClearWaitingHooks are the lines bay has written and no longer
// writes: the hook of earlier setups, which marks only the window seen,
// then the lines of test builds of the waiting mark per pane.
var StaleClearWaitingHooks = []StaleClearWaitingHook{
	{`set-hook -ag after-select-window 'set-window-option @bay-waiting 0'`, "after-select-window", "set-window-option @bay-waiting 0"},
	{`set-hook -ag after-select-window 'set-option -wu @bay-waiting'`, "after-select-window", "set-option -uw @bay-waiting"},
	{`set-hook -ag after-select-window 'set-option -pu @bay-waiting'`, "after-select-window", "set-option -pu @bay-waiting"},
	{`set-hook -ag after-select-pane 'set-option -pu @bay-waiting'`, "after-select-pane", "set-option -pu @bay-waiting"},
	{`set-hook -ag session-window-changed 'if-shell -F "#{window_active_clients}" "set-option -wu @bay-waiting ; set-option -pu @bay-waiting"'`, "session-window-changed", `if-shell -F "#{window_active_clients}" "set-option -wu @bay-waiting ; set-option -pu @bay-waiting"`},
	{`set-hook -ag after-select-pane 'if-shell -F "#{window_active_clients}" "set-option -pu @bay-waiting"'`, "after-select-pane", `if-shell -F "#{window_active_clients}" "set-option -pu @bay-waiting"`},
	{`set-hook -ag after-kill-pane 'if-shell -F "#{window_active_clients}" "set-option -pu @bay-waiting"'`, "after-kill-pane", `if-shell -F "#{window_active_clients}" "set-option -pu @bay-waiting"`},
}

// ClearWaitingHookIndex is the index in each hook's list at which bay sets
// its hook.
const ClearWaitingHookIndex = 90

// clearWaitingHook is the line that sets bay's hook for event to run
// commands when a client shows the window.
func clearWaitingHook(event, commands string) string {
	return fmt.Sprintf(`set-hook -g %s[%d] 'if-shell -F "#{window_active_clients}" "%s"'`, event, ClearWaitingHookIndex, commands)
}

// ClearWaitingHookShown is how tmux show-hooks prints the hook a line of
// ClearWaitingHooks sets: its name and index, then its command.
func ClearWaitingHookShown(line string) string {
	rest := strings.TrimPrefix(line, "set-hook -g ")
	name, command, _ := strings.Cut(rest, " ")
	return name + " " + strings.TrimSuffix(strings.TrimPrefix(command, "'"), "'")
}

// Pane represents a tmux pane.
type Pane struct {
	ID     string // tmux pane ID like "%5"
	PID    int
	Active bool
	// Dead is true for a pane whose process has exited but which tmux
	// keeps open (remain-on-exit). Its PID is stale and may since have
	// been given to an unrelated process.
	Dead bool
	// StartPath is the folder the pane was started in. It does not change
	// when a program in the pane changes folder.
	StartPath string
	// WindowID is set by ListAllPanes only.
	WindowID string
}
