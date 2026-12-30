package engine

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/commonfabric/bay/internal/panes"
)

// dockStampBay stands for the bay in the stamp of a dock-level surface.
const dockStampBay = "-"

// stampOf returns the value of panes.SurfaceMarker for the pane of a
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

// SurfaceStamp is stampOf for a command outside the engine: the value of
// tmux.PaneSurfaceOption that shows a pane to be the surface's.
func SurfaceStamp(bayID string, s *manifest.Surface) string { return stampOf(bayID, s) }

// stampPane writes the surface's stamp on the pane that was made for it.
func (e *Engine) stampPane(bayID string, s *manifest.Surface) {
	if stamp := stampOf(bayID, s); stamp != "" && s.Tmux != nil && s.Tmux.PaneID != "" {
		_ = e.Panes.SetMarker(panes.OnPane(s.Tmux.PaneID), panes.SurfaceMarker, stamp)
	}
}

// surfacePanes returns the panes recorded for the surfaces of a bay, or of
// the dock when bayID is "".
func surfacePanes(bayID string, surfaces []manifest.Surface) []panes.RecordedPane {
	var recorded []panes.RecordedPane
	for i := range surfaces {
		if t := surfaces[i].Tmux; t != nil && t.WindowID != "" {
			recorded = append(recorded, panes.RecordedPane{TabID: t.WindowID, PaneID: t.PaneID, Stamp: stampOf(bayID, &surfaces[i])})
		}
	}
	return recorded
}

// ownerOf returns the dock's session as the owner of recorded IDs, with no
// panes: only the session's ID shows an ID to be its own.
func ownerOf(dock *manifest.Dock) panes.Owner {
	return panes.Owner{Group: dock.Name, ID: dock.SessionID}
}

// bayOwner returns the owner of the pane and window IDs recorded for the
// bay. Only the bay's own panes can show one of them to be the bay's: the
// record of another bay of the dock may have the same IDs, from another tmux
// server.
func bayOwner(dock *manifest.Dock, bay *manifest.Bay) panes.Owner {
	o := ownerOf(dock)
	o.Panes = surfacePanes(bay.ID, bay.Surfaces)
	return o
}

// dockSurfaceOwner is bayOwner for a dock-level surface.
func dockSurfaceOwner(dock *manifest.Dock, s *manifest.Surface) panes.Owner {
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
	// idsOfNoSession: the dock has no session.
	idsOfNoSession
	// idsOfAnotherSession: the session has another ID or none, and a pane
	// asked about does not have its stamp. tmux was restarted, or a
	// recovery has made panes and not saved them. A recorded ID may name
	// a pane or window of another bay.
	idsOfAnotherSession
	// idsUnanswered: tmux did not answer, so nothing is known.
	idsUnanswered
)

// refused reports whether a close of what has the panes is refused.
func (r recordedIDs) refused() bool {
	return r == idsOfAnotherSession || r == idsUnanswered
}

// sessionState reads whether the owner's session has the owner's ID. What it
// returns can be out of date at once; a command that changes a pane or window
// by a recorded ID uses the tmux commands that check the owner themselves.
func sessionState(t panes.Host, o panes.Owner) recordedIDs {
	ok, err := t.HasGroup(o.Group)
	if err != nil {
		return idsUnanswered
	}
	if !ok {
		return idsOfNoSession
	}
	marker, err := t.Marker(panes.OnGroup(o.Group), panes.GroupIDMarker)
	if err != nil {
		return idsUnanswered
	}
	if o.ID == "" || marker != o.ID {
		return idsOfAnotherSession
	}
	return idsHold
}

// standing is sessionState for the recorded panes of what a command is about
// to close: they also hold when the session has another ID and every one of
// them is shown to be the owner's by its stamp.
func (e *Engine) standing(o panes.Owner, recorded []panes.RecordedPane) recordedIDs {
	state := sessionState(e.Panes, o)
	if state != idsOfAnotherSession {
		return state
	}
	inSession := map[string]bool{}
	windows, err := e.Panes.ListTabs(o.Group)
	if err != nil {
		return idsUnanswered
	}
	for _, w := range windows {
		inSession[w.ID] = true
	}
	for _, p := range recorded {
		if p.Stamp == "" || p.PaneID == "" || !inSession[p.TabID] {
			return idsOfAnotherSession
		}
		inWindow, err := e.Panes.ListPanes(p.TabID)
		if err != nil {
			return idsUnanswered
		}
		found := false
		for _, live := range inWindow {
			found = found || live.ID == p.PaneID
		}
		if stamp, err := e.Panes.Marker(panes.OnPane(p.PaneID), panes.SurfaceMarker); !found || err != nil || stamp != p.Stamp {
			return idsOfAnotherSession
		}
	}
	return idsHold
}

// ancestorsOf returns pid and the processes above it in procs.
func ancestorsOf(pid int, procs []occupant.Process) map[int]bool {
	parent := make(map[int]int, len(procs))
	for _, p := range procs {
		parent[p.PID] = p.PPID
	}
	out := map[int]bool{}
	for p := pid; p > 1 && !out[p]; p = parent[p] {
		out[p] = true
	}
	return out
}

// runsIn reports whether this process runs in the pane, or in one of the
// windows when paneID is "": the process of such a pane is this process or
// one above it, and a kill of the pane ends this process. It also reports
// true when it cannot tell.
func (e *Engine) runsIn(windowIDs []string, paneID string) bool {
	above, err := e.ancestors()
	if err != nil {
		return true
	}
	if paneID != "" {
		pid, err := e.Panes.ProcessOf(paneID)
		return err != nil || above[pid]
	}
	for _, id := range windowIDs {
		panes, err := e.Panes.ListPanes(id)
		if err != nil {
			return true
		}
		for _, p := range panes {
			if above[p.PID] {
				return true
			}
		}
	}
	return false
}

// NotOwnerError is returned by a close that changed nothing, because the
// dock's tmux session is not the one the panes were recorded in and the
// panes are not marked as those of what is being closed.
type NotOwnerError struct {
	What string // what was to be closed
	Dock string
	// Unmarked: the dock's record has no session ID.
	Unmarked bool
	// Unanswered: tmux did not answer when it was asked.
	Unanswered bool
	// Done is what the close did before it found a window not to be its
	// own, such as removing the worktree. The record was not changed.
	Done []string
}

func (err *NotOwnerError) Error() string {
	if len(err.Done) > 0 {
		if err.Unanswered {
			return fmt.Sprintf("stopped closing %s after it %s, because tmux did not answer: its panes may be closed or open. The record still has it; close it again", err.What, strings.Join(err.Done, " and "))
		}
		return fmt.Sprintf("stopped closing %s after it %s, because the tmux session %q changed (tmux was restarted, or a recovery started). The record still has it; close it again once `bay recover` has run", err.What, strings.Join(err.Done, " and "), err.Dock)
	}
	if err.Unanswered {
		return fmt.Sprintf("not closing %s, and nothing was changed: tmux did not answer when bay asked whether the panes are its own. Try again", err.What)
	}
	if err.Unmarked {
		return fmt.Sprintf("not closing %s, and nothing was changed: bay cannot tell which tmux panes are its own. The record of dock %q has no session ID, and these panes do not have bay's mark. `bay recover` does not take over panes that run: it makes a second pane for each surface. `bay dock close %s --force` closes the dock's whole session, and keeps the worktrees of the bays it cannot close", err.What, err.Dock, err.Dock)
	}
	return fmt.Sprintf("not closing %s, and nothing was changed: bay cannot tell which tmux panes are its own. The tmux session %q is not the one they were recorded in (tmux was restarted, or a recovery has not finished). Run `bay recover`, or wait for the recovery to finish, and close it then", err.What, err.Dock)
}

// WayOut says what the person can do to close it.
func (err *NotOwnerError) WayOut() string {
	switch {
	case err.Unanswered:
		return "try again; if tmux keeps not answering, restart tmux and run `bay recover`"
	case err.Unmarked:
		return "`bay dock close " + err.Dock + " --force` closes the dock's whole session, and keeps the worktrees of the bays it cannot close"
	}
	return "run `bay recover`, or wait for the recovery to finish, and close it then"
}

// Block is the refusal as a reason recorded for not closing a bay: one that
// the person settles, which says what they can do.
func (err *NotOwnerError) Block() *manifest.CloseBlock {
	if err.Unanswered {
		return &manifest.CloseBlock{Kind: manifest.BlockTmux, Detail: "tmux did not answer whether these panes are bay's; " + err.WayOut()}
	}
	if err.Unmarked {
		return &manifest.CloseBlock{Kind: manifest.BlockPanes, Detail: "the dock's record has no session ID, and these panes do not have bay's mark; " + err.WayOut()}
	}
	return &manifest.CloseBlock{Kind: manifest.BlockPanes, Detail: "the tmux session is not the one bay recorded; " + err.WayOut()}
}

// Short is the error in one line, for the tmux message line.
func (err *NotOwnerError) Short() string {
	if err.Unanswered {
		return "bay: not closed: tmux did not answer. Try again."
	}
	if err.Unmarked {
		return fmt.Sprintf("bay: not closed: bay cannot tell which panes of %q are its own. See `bay doctor`.", err.Dock)
	}
	return fmt.Sprintf("bay: not closed: the tmux session %q is not the one bay recorded. Run `bay recover` first.", err.Dock)
}

// closeRefusal is the refusal of a close of the bay, when its recorded panes
// are not shown to be its own, or nil.
func (e *Engine) closeRefusal(dock *manifest.Dock, bay *manifest.Bay) error {
	recorded := surfacePanes(bay.ID, bay.Surfaces)
	if len(recorded) == 0 {
		return nil
	}
	if state := e.standing(ownerOf(dock), recorded); state.refused() {
		return refusal("the bay "+dock.Name+":"+bay.ID, dock, state)
	}
	return nil
}

// CloseRefused returns the error that a close of the bay would be refused
// with now because its panes are not shown to be its own, or nil. A close
// checks again.
func (e *Engine) CloseRefused(dockName, bayID string) error {
	m, err := e.LoadManifest()
	if err != nil {
		return nil
	}
	dock := m.FindDock(dockName)
	if dock == nil {
		return nil
	}
	bay := dock.FindBayByID(bayID)
	if bay == nil {
		return nil
	}
	return e.closeRefusal(dock, bay)
}

// SessionHolds reports whether the IDs recorded for dock are of its session.
func SessionHolds(t panes.Host, dock *manifest.Dock) bool {
	return sessionState(t, ownerOf(dock)) == idsHold
}

// SessionsHeld is SessionHolds for each of docks, by dock name. It asks the
// holder once, and again only for a dock that the answer does not settle.
func SessionsHeld(t panes.Host, docks []manifest.Dock) map[string]bool {
	held := make(map[string]bool, len(docks))
	snap, err := t.Snapshot()
	for i := range docks {
		dock := &docks[i]
		if err != nil || snap.Unclear[dock.Name] != "" {
			held[dock.Name] = SessionHolds(t, dock)
			continue
		}
		held[dock.Name] = dock.SessionID != "" && snap.Markers[dock.Name] == dock.SessionID
	}
	return held
}

// DockSessionRuns reports whether dock's tmux session runs. A session that
// has the dock's name and not the ID the dock's record has is another
// session. A record without an ID is matched by name alone. An error means
// that tmux did not answer.
func DockSessionRuns(t panes.Host, dock *manifest.Dock) (bool, error) {
	switch sessionState(t, ownerOf(dock)) {
	case idsHold:
		return true, nil
	case idsUnanswered:
		return false, fmt.Errorf("tmux did not answer whether the session %q runs", dock.Name)
	case idsOfAnotherSession:
		return dock.SessionID == "", nil
	}
	return false, nil
}

// OwnerOfBay returns the owner of the pane and window IDs recorded for the
// bay.
func OwnerOfBay(dock *manifest.Dock, bay *manifest.Bay) panes.Owner {
	return bayOwner(dock, bay)
}

// notOwner is the error of a close of what that changed nothing.
func notOwner(what string, dock *manifest.Dock) error {
	return &NotOwnerError{What: what, Dock: dock.Name, Unmarked: dock.SessionID == ""}
}

// refusal is the error of a close of what that changed nothing because of
// state.
func refusal(what string, dock *manifest.Dock, state recordedIDs) error {
	if state == idsUnanswered {
		return &NotOwnerError{What: what, Dock: dock.Name, Unanswered: true}
	}
	return notOwner(what, dock)
}

// stopped is the error of a close of what whose kill tmux refused or did not
// answer, after it had done done. The record was not changed.
func stopped(what string, dock *manifest.Dock, why left, done []string) error {
	if why == leftUnanswered {
		done = append(done, "asked tmux to close its panes")
	}
	return &NotOwnerError{What: what, Dock: dock.Name, Unmarked: dock.SessionID == "", Unanswered: why == leftUnanswered, Done: done}
}

// sessionIsAnother reports whether the dock has a session that is not shown
// to be the one its IDs were recorded in.
func (e *Engine) sessionIsAnother(dock *manifest.Dock) bool {
	return sessionState(e.Panes, ownerOf(dock)).refused()
}

// left says why a close left a pane open.
type left int

const (
	leftNone left = iota
	// leftChanged: the dock's session stopped being the owner's.
	leftChanged
	// leftUnanswered: tmux did not answer.
	leftUnanswered
)

// or is the more serious of two reasons.
func (l left) or(other left) left { return max(l, other) }

// leftBy is why an owner-checked tmux command that returned err left its
// pane or window.
func leftBy(err error) left {
	switch {
	case err == nil:
		return leftNone
	case errors.Is(err, panes.ErrNotOwner):
		return leftChanged
	default:
		return leftUnanswered
	}
}

// killSessionOf kills the owner's session, and reports why it was left.
func (e *Engine) killSessionOf(o panes.Owner) left {
	ok, err := e.Panes.HasGroup(o.Group)
	if err != nil {
		return leftUnanswered
	}
	if !ok {
		return leftNone
	}
	return leftBy(e.Panes.CloseGroupOf(o))
}

// warnLeftOpen says that what was closed in the record kept its panes, and
// why. It says nothing for leftNone.
func (e *Engine) warnLeftOpen(what, dockName string, why left) {
	var w io.Writer = os.Stderr
	if e.Stderr != nil {
		w = e.Stderr
	}
	switch why {
	case leftChanged:
		fmt.Fprintf(w, "bay: closed %s in the record, but closed no tmux pane for it. The tmux session %q changed while the command ran: tmux was restarted, or a recovery started. If a pane for it is open, close that pane by hand.\n", what, dockName)
	case leftUnanswered:
		fmt.Fprintf(w, "bay: closed %s in the record, but tmux did not answer when bay closed its panes. If a pane for it is open, close that pane by hand.\n", what)
	}
}

// killWindowsOf kills the windows recorded for something that was closed in
// the record, when they are the owner's. keep, when set, is called with the
// session and each window before the window is killed, to keep the session
// open without it. killWindowsOf reports why a window was left.
func (e *Engine) killWindowsOf(o panes.Owner, windowIDs []string, keep func(session, windowID string)) (why left) {
	if len(windowIDs) == 0 {
		return leftNone
	}
	ok, err := e.Panes.HasGroup(o.Group)
	if err != nil {
		return leftUnanswered
	}
	if !ok {
		return leftNone
	}
	for _, id := range windowIDs {
		if keep != nil && e.standing(o, panesInWindow(o, id)) == idsHold {
			keep(o.Group, id)
		}
		_, err := e.Panes.CloseTabOf(o, id)
		why = why.or(leftBy(err))
	}
	return why
}

// panesInWindow returns the owner's panes recorded in the window.
func panesInWindow(o panes.Owner, windowID string) []panes.RecordedPane {
	var panes []panes.RecordedPane
	for _, p := range o.Panes {
		if p.TabID == windowID {
			panes = append(panes, p)
		}
	}
	return panes
}
