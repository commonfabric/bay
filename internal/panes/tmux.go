package panes

import (
	"errors"
	"time"

	"github.com/commonfabric/bay/internal/tmux"
)

// Tmux is the layer over tmux. A group is a tmux session, a tab a tmux
// window, a pane a tmux pane, and a marker a tmux user option.
func Tmux(t tmux.Interface) Host { return tmuxHost{t} }

// TmuxOf returns the tmux the host runs over, when it runs over tmux.
func TmuxOf(h Host) (tmux.Interface, bool) {
	th, ok := h.(tmuxHost)
	return th.t, ok
}

type tmuxHost struct{ t tmux.Interface }

// highlightStyle is the window-status-style of a tab that wants attention.
const highlightStyle = "fg=red,bg=colour238,bold"

func (h tmuxHost) HasGroup(name string) (bool, error) { return h.t.HasSession(name) }
func (h tmuxHost) NewGroup(name string) error         { return h.t.NewSession(name) }
func (h tmuxHost) CloseGroup(name string) error       { return h.t.KillSession(name) }
func (h tmuxHost) CloseGroupOf(o Owner) error         { return h.t.KillSessionOf(toTmux(o)) }
func (h tmuxHost) RenameGroup(oldName, newName string) error {
	return h.t.RenameSession(oldName, newName)
}

func (h tmuxHost) ListGroups() ([]Group, error) {
	sessions, err := h.t.ListSessions()
	if sessions == nil {
		return nil, err
	}
	groups := make([]Group, len(sessions))
	for i, s := range sessions {
		groups[i] = Group{Name: s.Name}
	}
	return groups, err
}

func (h tmuxHost) Running() (bool, error)      { return h.t.ServerRunning() }
func (h tmuxHost) Started() (time.Time, error) { return h.t.ServerStarted() }
func (h tmuxHost) StartedWith(name string) (string, error) {
	return h.t.ServerVariable(name)
}

func (h tmuxHost) OpenTab(group, name, dir string) (string, error) {
	return h.t.NewWindow(group, tmux.FormatText(name), dir)
}
func (h tmuxHost) OpenTabInBackground(group, name, dir string) (string, error) {
	return h.t.NewWindowInBackground(group, tmux.FormatText(name), dir)
}
func (h tmuxHost) CloseTab(tabID string) error { return h.t.KillWindow(tabID) }
func (h tmuxHost) CloseTabOf(o Owner, tabID string) (bool, error) {
	return h.t.KillWindowOf(toTmux(o), tabID)
}
func (h tmuxHost) RenameTab(tabID, name string) error {
	return h.t.RenameWindow(tabID, tmux.FormatText(name))
}
func (h tmuxHost) RenameTabOf(o Owner, tabID, name string) (bool, error) {
	return h.t.RenameWindowOf(toTmux(o), tabID, tmux.FormatText(name))
}

func (h tmuxHost) ListTabs(group string) ([]Tab, error) {
	windows, err := h.t.ListWindows(group)
	if windows == nil {
		return nil, err
	}
	tabs := make([]Tab, len(windows))
	for i, w := range windows {
		tabs[i] = Tab{ID: w.ID, Name: tmux.DrawnText(w.Name), Index: w.Index}
	}
	return tabs, err
}

func (h tmuxHost) TabExists(tabID string) (bool, error)  { return h.t.WindowExists(tabID) }
func (h tmuxHost) SelectTab(group, tabID string) error   { return h.t.SelectWindow(group, tabID) }
func (h tmuxHost) EditorTab(group string) (string, bool) { return h.t.FindDockEditorWindow(group) }
func (h tmuxHost) MoveTab(group, tabID string, index int) error {
	return h.t.MoveWindow(group, tabID, index)
}

func (h tmuxHost) MoveTabAfter(group, tabID, afterTabID string) error {
	return h.t.MoveWindowAfter(group, tabID, afterTabID)
}

func (h tmuxHost) MoveTabAfterInBackground(group, tabID, afterTabID string) error {
	return h.t.MoveWindowAfterInBackground(group, tabID, afterTabID)
}

func (h tmuxHost) HighlightTabOf(o Owner, tabID string, on bool) (bool, error) {
	if on {
		return h.t.SetWindowOptionOf(toTmux(o), tabID, "window-status-style", highlightStyle)
	}
	return h.t.UnsetWindowOptionOf(toTmux(o), tabID, "window-status-style")
}

func (h tmuxHost) AddPane(targetID, dir, folder string, before bool) (string, error) {
	return h.t.SplitWindow(targetID, dir, folder, before)
}

func (h tmuxHost) AddPaneOf(o Owner, tabID, paneID, dir, folder string, before, background bool) (string, error) {
	return h.t.SplitWindowOf(toTmux(o), tabID, paneID, dir, folder, before, background)
}

func (h tmuxHost) ClosePane(paneID string) error { return h.t.KillPane(paneID) }
func (h tmuxHost) ClosePaneOf(o Owner, tabID, paneID string) (bool, error) {
	return h.t.KillPaneOf(toTmux(o), tabID, paneID)
}
func (h tmuxHost) FocusPane(paneID string) error  { return h.t.SelectPane(paneID) }
func (h tmuxHost) Type(paneID, keys string) error { return h.t.SendKeys(paneID, keys) }
func (h tmuxHost) Read(paneID string, lines int) (string, error) {
	return h.t.CapturePane(paneID, lines)
}
func (h tmuxHost) ReadAll(paneIDs []string, lines int) (map[string]string, error) {
	return h.t.CapturePanes(paneIDs, lines)
}
func (h tmuxHost) Restart(paneID, folder, command string, env []string) error {
	return h.t.RespawnPane(paneID, folder, command, env)
}

func (h tmuxHost) ListPanes(tabID string) ([]Pane, error) {
	return fromTmuxPanes(h.t.ListPanes(tabID))
}

func (h tmuxHost) ListAllPanes() ([]Pane, error) {
	return fromTmuxPanes(h.t.ListAllPanes())
}

func fromTmuxPanes(in []tmux.Pane, err error) ([]Pane, error) {
	if in == nil {
		return nil, err
	}
	out := make([]Pane, len(in))
	for i, p := range in {
		out[i] = Pane{ID: p.ID, PID: p.PID, Active: p.Active, Dead: p.Dead, StartPath: p.StartPath, TabID: p.WindowID}
	}
	return out, err
}

func (h tmuxHost) PaneRows() ([]PaneRow, error) {
	rows, err := h.t.ListPaneRows()
	if rows == nil {
		return nil, err
	}
	out := make([]PaneRow, len(rows))
	for i, r := range rows {
		out[i] = PaneRow{
			Group: r.Session, GroupID: r.SessionID, TabID: r.WindowID, TabName: tmux.DrawnText(r.WindowName),
			Arrangement: r.Layout, PaneID: r.PaneID, PID: r.PID, Dead: r.Dead, Folder: r.Folder,
		}
	}
	return out, err
}

func (h tmuxHost) ProcessOf(paneID string) (int, error)    { return h.t.GetPanePID(paneID) }
func (h tmuxHost) ProgramOf(paneID string) (string, error) { return h.t.PaneCommand(paneID) }
func (h tmuxHost) PaneExists(paneID string) (bool, error)  { return h.t.PaneExists(paneID) }
func (h tmuxHost) CursorRow(paneID string) (int, error)    { return h.t.GetPaneCursorY(paneID) }
func (h tmuxHost) ShownPanes() map[string]bool             { return tmux.OnScreenPanes() }

func (h tmuxHost) Snapshot() (*Snapshot, error) {
	snap, err := h.t.PaneSnapshot()
	if snap == nil {
		return nil, err
	}
	return &Snapshot{Markers: snap.Markers, Unclear: snap.Unclear, Live: snap.Live}, err
}

func (h tmuxHost) SetMarker(at Place, marker, value string) error {
	switch at.kind {
	case onGroup:
		return h.t.SetSessionOption(at.id, marker, value)
	case onTab:
		return h.t.SetWindowOption(at.id, marker, value)
	case onPane:
		return h.t.SetPaneOption(at.id, marker, value)
	}
	return errNoPlace
}

func (h tmuxHost) SetTabMarkerOf(o Owner, tabID, marker, value string) (bool, error) {
	return h.t.SetWindowOptionOf(toTmux(o), tabID, marker, value)
}

func (h tmuxHost) Marker(at Place, marker string) (string, error) {
	switch at.kind {
	case onGroup:
		return h.t.GetSessionOption(at.id, marker)
	case onTab:
		return h.t.GetWindowOption(at.id, marker)
	case onPane:
		return h.t.GetPaneOption(at.id, marker)
	}
	return "", errNoPlace
}

func (h tmuxHost) WaitingTabs(group string) (map[string]bool, error) {
	return h.t.WaitingOrBellWindowIDs(group)
}

func (h tmuxHost) WaitingPanes(group string) (map[string]bool, error) {
	return h.t.WaitingOrBellPaneIDs(group)
}

func (h tmuxHost) CurrentGroup() (string, error)  { return h.t.CurrentSession() }
func (h tmuxHost) CurrentTab() (string, error)    { return h.t.CurrentWindowID() }
func (h tmuxHost) CurrentPaneID() (string, error) { return h.t.CurrentPaneID() }
func (h tmuxHost) CurrentPane() (CurrentPane, error) {
	p, err := h.t.CurrentPane()
	return CurrentPane{ID: p.ID, PID: p.PID}, err
}

func (h tmuxHost) Message(msg string, durationMs int) error {
	return h.t.DisplayMessage(tmux.MessageText(msg), durationMs)
}
func (h tmuxHost) MessageAsync(msg string, durationMs int) error {
	return h.t.DisplayMessageAsync(tmux.MessageText(msg), durationMs)
}
func (h tmuxHost) PopupCommand(cmd string) error { return h.t.DisplayPopup(cmd) }
func (h tmuxHost) Popup(title, cmd string) error {
	return h.t.Popup(tmux.FormatText(title), cmd)
}
func (h tmuxHost) ScreenWidth() (int, error)    { return h.t.ClientWidth() }
func (h tmuxHost) TabBarReserved() (int, error) { return h.t.StatusReservedCells() }

// Keys, ShownPanes, AttachArgs and Attach ask the tmux server on PATH
// directly, not the tmux.Interface the host was made with.
func (h tmuxHost) Keys() map[string]string          { return tmux.BayKeys() }
func (h tmuxHost) AttachArgs(group string) []string { return []string{"tmux", "attach", "-t", group} }
func (h tmuxHost) Attach(group, tabName string) error {
	return tmux.Attach("=" + group + ":" + tabName)
}

var errNoPlace = errors.New("a marker needs a group, a tab or a pane")

// toTmux is the tmux form of an owner.
func toTmux(o Owner) tmux.Owner {
	t := tmux.Owner{Session: o.Group, ID: o.ID}
	if o.Panes != nil {
		t.Panes = make([]tmux.RecordedPane, len(o.Panes))
		for i, p := range o.Panes {
			t.Panes[i] = tmux.RecordedPane{WindowID: p.TabID, PaneID: p.PaneID, Stamp: p.Stamp}
		}
	}
	return t
}
