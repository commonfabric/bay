// Package panes is the layer through which bay opens, arranges, types into
// and reads the panes its agents run in.
//
// The layer speaks of groups, tabs and panes. A group is the set of tabs of
// one dock. A tab is one bay's window. A pane is one surface. Every
// operation has a tmux form; Tmux gives the implementation over
// internal/tmux. docs/design/pane-layer.md describes the layer and the forms
// each operation takes under tmux and under Rex.
//
// Ids of groups, tabs and panes are opaque strings. Callers store them and
// pass them back, and never read meaning into them.
package panes

import (
	"time"

	"github.com/commonfabric/bay/internal/tmux"
)

// Host holds the panes of one computer.
type Host interface {
	// Groups

	HasGroup(name string) (bool, error)
	NewGroup(name string) error
	// CloseGroup closes the group and its tabs. When the calling process
	// runs in one of the tabs, that tab is closed last.
	CloseGroup(name string) error
	// CloseGroupOf is CloseGroup when the group has the owner's ID, or one
	// of the owner's panes. The error is ErrNotOwner when it has neither.
	CloseGroupOf(o Owner) error
	RenameGroup(oldName, newName string) error
	ListGroups() ([]Group, error)
	// Running reports whether the pane holder runs. An error means the
	// holder gave another answer than not running.
	Running() (bool, error)
	// Started returns when the pane holder started. It is an error when it
	// does not run.
	Started() (time.Time, error)
	// StartedWith returns an environment variable that the pane holder was
	// started with, or "" when it was not set. It is an error when the
	// holder does not run.
	StartedWith(name string) (string, error)

	// Tabs

	// A tab's name is plain text, which the tab bar shows as it is.

	// OpenTab opens a tab in the group and makes it the group's current
	// tab. It returns the tab's id.
	OpenTab(group, name, dir string) (string, error)
	// OpenTabInBackground is OpenTab without making the tab the group's
	// current tab.
	OpenTabInBackground(group, name, dir string) (string, error)
	CloseTab(tabID string) error
	// CloseTabOf closes the tab when it is the owner's, and reports whether
	// it did. The check and the close are one step. The error is
	// ErrNotOwner when nothing shows the tab to be the owner's. With the
	// owner's ID on the group, a tab the group does not have is not an
	// error.
	CloseTabOf(o Owner, tabID string) (bool, error)
	RenameTab(tabID, name string) error
	// RenameTabOf is RenameTab with the checks of CloseTabOf.
	RenameTabOf(o Owner, tabID, name string) (bool, error)
	ListTabs(group string) ([]Tab, error)
	TabExists(tabID string) (bool, error)
	// SelectTab makes the tab the group's current tab. It names the group
	// as well as the tab, because a tab can be shown in more than one
	// group.
	SelectTab(group, tabID string) error
	// MoveTab moves the tab to a place in the group's order of tabs.
	MoveTab(group, tabID string, index int) error
	// MoveTabAfter moves the tab to just after another tab of the group.
	MoveTabAfter(group, tabID, afterTabID string) error
	// MoveTabAfterInBackground is MoveTabAfter without making the tab the
	// group's current tab.
	MoveTabAfterInBackground(group, tabID, afterTabID string) error
	// EditorTab returns the group's tab that holds the dock's editor, if
	// one has EditorMarker set to 1.
	EditorTab(group string) (string, bool)
	// HighlightTabOf shows the tab as wanting attention, or stops showing
	// it so, with the checks of CloseTabOf.
	HighlightTabOf(o Owner, tabID string, on bool) (bool, error)

	// Panes

	// AddPane splits a tab or a pane and returns the new pane's id. dir
	// is "v" for a pane below and "h" for a pane beside. When before is
	// true, the new pane goes first in the tab, at the root of its
	// arrangement.
	AddPane(targetID, dir, folder string, before bool) (string, error)
	// AddPaneOf is AddPane on the pane of a tab, with the checks of
	// ClosePaneOf. With no pane id it splits the tab. When background is
	// true, the new pane does not take the focus. It is an error when no
	// pane was made.
	AddPaneOf(o Owner, tabID, paneID, dir, folder string, before, background bool) (string, error)
	ClosePane(paneID string) error
	// ClosePaneOf is CloseTabOf for the pane of a tab. It closes nothing
	// when the tab does not have the pane.
	ClosePaneOf(o Owner, tabID, paneID string) (bool, error)
	FocusPane(paneID string) error
	// Type types keys into the pane, then Enter.
	Type(paneID, keys string) error
	// Read returns the last lines of the pane's screen and history.
	Read(paneID string, lines int) (string, error)
	// ReadAll is Read for many panes, in few steps. The result has no entry
	// for a pane that does not exist. On an error it has the panes read
	// before it.
	ReadAll(paneIDs []string, lines int) (map[string]string, error)
	// Restart replaces the pane's program with command, run in folder.
	// env holds KEY=VALUE strings set in the program's environment
	// directly; pass nil for none.
	Restart(paneID, folder, command string, env []string) error
	ListPanes(tabID string) ([]Pane, error)
	// ListAllPanes lists every pane of the holder. A holder that cannot
	// be asked, or does not run, is an error.
	ListAllPanes() ([]Pane, error)
	// PaneRows lists every pane of the holder with its group, tab and
	// folder, in one step. A holder that cannot be asked, or does not
	// run, is an error.
	PaneRows() ([]PaneRow, error)
	// ProcessOf returns the process id of the pane's program.
	ProcessOf(paneID string) (int, error)
	// ProgramOf returns the name of the program that runs in the pane's
	// foreground.
	ProgramOf(paneID string) (string, error)
	// PaneExists reports whether the pane exists and its program runs. An
	// error means the holder did not answer, so nothing is known about the
	// pane.
	PaneExists(paneID string) (bool, error)
	// Snapshot reads every pane and every group's ID in one step, so that
	// all of it comes from one holder at one moment. It returns an error,
	// and no snapshot, when the holder did not answer in full.
	Snapshot() (*Snapshot, error)
	// CursorRow returns the row of the pane's cursor, counted from 0 at
	// the top of the screen.
	CursorRow(paneID string) (int, error)
	// ShownPanes returns the panes that a screen shows now: each pane of a
	// tab that is current in a group someone has open. It is nil when the
	// holder cannot be asked.
	ShownPanes() map[string]bool

	// Markers

	// SetMarker sets a marker on a group, a tab or a pane. Setting "" is
	// not removing it: a pane's own value, "" included, hides its tab's.
	SetMarker(at Place, marker, value string) error
	// SetTabMarkerOf is SetMarker on a tab, with the checks of CloseTabOf.
	SetTabMarkerOf(o Owner, tabID, marker, value string) (bool, error)
	// Marker reads a marker of a group, a tab or a pane. It is "" with no
	// error when the marker is not set.
	Marker(at Place, marker string) (string, error)
	// WaitingTabs returns the group's tabs that wait for someone: a tab
	// that rang the bell, or that has a pane whose WaitingMarker is 1. A
	// pane that has no value of its own reads its tab's.
	WaitingTabs(group string) (map[string]bool, error)
	// WaitingPanes returns the group's panes whose WaitingMarker is 1,
	// read as for WaitingTabs, and each pane of a tab that rang the bell.
	WaitingPanes(group string) (map[string]bool, error)

	// The calling process

	CurrentGroup() (string, error)
	CurrentTab() (string, error)
	CurrentPaneID() (string, error)
	// CurrentPane reads the calling process's pane in one step.
	CurrentPane() (CurrentPane, error)

	// The screen

	// Message shows a short message of plain text. durationMs 0 uses the
	// holder's default time.
	Message(msg string, durationMs int) error
	// MessageAsync is Message without waiting for the holder to answer.
	// It suits a message that only informs, sent from a key binding that
	// also changes what the screen shows.
	MessageAsync(msg string, durationMs int) error
	// PopupCommand opens a popup that runs a shell command, and closes
	// when the command ends.
	PopupCommand(cmd string) error
	// Popup is PopupCommand with a title, at nine tenths of the screen's
	// width and height. The title is plain text.
	Popup(title, cmd string) error
	// ScreenWidth returns the width in cells of the screen that shows the
	// panes.
	ScreenWidth() (int, error)
	// TabBarReserved returns how many cells of the bar of tab names are
	// kept for other text. It is an error when there is no such bar.
	TabBarReserved() (int, error)
	// Keys returns the key bound to each bay command, by the command as it
	// is written, such as "bay shell --window". It is empty when the keys
	// cannot be read.
	Keys() map[string]string
	// AttachArgs is the command, as arguments, that shows the group in a
	// terminal.
	AttachArgs(group string) []string
	// Attach shows the group's tab of that name in this process's
	// terminal, and returns when the terminal leaves it.
	Attach(group, tabName string) error
}

// Group is a set of tabs: today, a dock's.
type Group struct {
	Name string
}

// Tab is a tab of a group.
type Tab struct {
	ID    string
	Name  string
	Index int
}

// Pane is a pane of a tab.
type Pane struct {
	ID     string
	PID    int
	Active bool
	// Dead is true for a pane whose program has exited but which stays
	// open. Its PID is stale and may since have been given to an
	// unrelated process.
	Dead bool
	// StartPath is the folder the pane was started in. It does not change
	// when a program in the pane changes folder.
	StartPath string
	// TabID is set by ListAllPanes only.
	TabID string
}

// PaneRow is one pane as PaneRows reports it.
type PaneRow struct {
	Group string
	// GroupID is the group's GroupIDMarker value, or "".
	GroupID string
	TabID   string
	TabName string
	// Arrangement is the tab's arrangement of panes, in a form only the
	// same implementation reads.
	Arrangement string
	PaneID      string
	PID         int
	Dead        bool
	// Folder is the current folder of the pane's foreground program.
	Folder string
}

// Snapshot is what one holder held at one moment.
type Snapshot struct {
	// Markers has an entry for each group: its GroupIDMarker value, or ""
	// when the group has none.
	Markers map[string]string
	// Unclear has the groups whose own value cannot be told, with why.
	// Markers has "" for them.
	Unclear map[string]string
	// Live has the ids of the panes, in any group, whose program runs.
	Live map[string]bool
}

// CurrentPane is the pane that the calling process runs in.
type CurrentPane struct {
	ID  string
	PID int
}

// Owner is a group together with what shows that recorded pane and tab ids
// name what was recorded. A holder can give the same ids to other panes and
// tabs after it restarts, so a recorded id alone names nothing.
//
// A recorded id is the owner's in either of two cases. The group still has
// the GroupIDMarker value that it had when the ids were recorded. Or the
// pane with a recorded id, in the recorded tab of the group, has the
// SurfaceMarker value of the surface it was recorded for. A tab is the
// owner's by the first case, or by any pane recorded in it.
type Owner struct {
	Group string         // the group's name
	ID    string         // its GroupIDMarker value when the ids were recorded, or ""
	Panes []RecordedPane // the recorded panes that can show a pane or tab to be the owner's
}

// RecordedPane is the pane recorded for a surface.
type RecordedPane struct {
	TabID  string
	PaneID string
	Stamp  string // the surface's SurfaceMarker value, or ""
}

// ErrNotOwner means that nothing shows the pane or tab to be the owner's.
var ErrNotOwner = tmux.ErrNotOwner

// Place is the group, tab or pane that a marker is on.
type Place struct {
	kind placeKind
	id   string
}

type placeKind int

const (
	onGroup placeKind = iota + 1
	onTab
	onPane
)

// OnGroup is the place of a group, by its name.
func OnGroup(name string) Place { return Place{onGroup, name} }

// OnTab is the place of a tab, by its id.
func OnTab(id string) Place { return Place{onTab, id} }

// OnPane is the place of a pane, by its id.
func OnPane(id string) Place { return Place{onPane, id} }

// The markers bay keeps on groups, tabs and panes.
const (
	// GroupIDMarker is on a group: an ID that bay gives it, the same as the
	// dock's SessionID in the record. Together they let bay tell the group
	// from one of the same name left after the holder restarts. Bay's key
	// bindings read it to tell a group they act in from one they leave to
	// the user.
	GroupIDMarker = "@bay-session-id"
	// SurfaceMarker is on a pane: the surface it was made for. A pane loses
	// it only with the holder, so a pane that has a surface's value is that
	// surface's pane.
	SurfaceMarker = "@bay-surface"
	// WaitingMarker is on a tab or a pane: 1 while it waits for someone.
	WaitingMarker = "@bay-waiting"
	// PlaceholderMarker is on a tab: 1 for a tab that bay opened only so
	// that its group has a tab.
	PlaceholderMarker = "@bay-placeholder"
	// EditorMarker is on a tab: 1 for the dock's editor.
	EditorMarker = "@bay-dock-editor"
	// PendingStartMarker is on a pane that recovery made and whose agent
	// it has not started yet: 1. A later recovery starts it.
	PendingStartMarker = "@bay-start-pending"
)
