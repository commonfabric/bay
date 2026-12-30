package engine

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/commonfabric/bay/internal/panes"
	"github.com/commonfabric/bay/internal/tmux"
)

// staleFixture is a dock with the bays a and b, each with an agent, where a
// also has a shell split from the agent. A bay made before them was closed,
// so a tmux server that starts again gives the IDs recorded for a to the
// panes and windows that recovery makes for b.
func staleFixture(t *testing.T) (eng *Engine, mock *tmux.Mock, a, b string, warnings *bytes.Buffer) {
	t.Helper()
	eng, _ = testEngine(t)
	mock = mockOf(eng)
	warnings = &bytes.Buffer{}
	eng.Stderr = warnings
	var ids []string
	for i := range 3 {
		bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(bay.Path, 0o755); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, bay.ID)
		if i == 0 {
			// The first bay has two panes, as a will have when it is
			// recovered before b.
			if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: bay.ID, Type: manifest.SurfaceTypeShell, Name: "sh", SplitDir: "v"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := eng.BayClose("labs", ids[0], true); err != nil {
		t.Fatal(err)
	}
	a, b = ids[1], ids[2]
	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: a, Type: manifest.SurfaceTypeShell, Name: "sh", SplitDir: "v"}); err != nil {
		t.Fatal(err)
	}
	return eng, mock, a, b, warnings
}

// tmuxState is every pane with its window and the window's name, without the
// placeholder window that keeps an empty session open.
func tmuxState(t *testing.T, mock *tmux.Mock, session string) []string {
	t.Helper()
	windows, err := mock.ListWindows(session)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, w := range windows {
		if v, _ := mock.GetWindowOption(w.ID, panes.PlaceholderMarker); v == "1" {
			continue
		}
		panes, err := mock.ListPanes(w.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range panes {
			out = append(out, w.ID+" "+p.ID+" "+w.Name)
		}
	}
	slices.Sort(out)
	return out
}

func panesOfWindow(t *testing.T, mock *tmux.Mock, windowID string) []string {
	t.Helper()
	panes, err := mock.ListPanes(windowID)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, p := range panes {
		ids = append(ids, p.ID)
	}
	return ids
}

func surfaceOf(t *testing.T, eng *Engine, bayID, name string) *manifest.Surface {
	t.Helper()
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	bay := m.FindDock("labs").FindBayByID(bayID)
	if bay == nil {
		return nil
	}
	return bay.FindSurface(name)
}

// duringRecovery restarts tmux, recovers the dock, and runs act once recovery
// has made the pane for b's agent and before it saves. It returns what tmux
// had before and after act.
func duringRecovery(t *testing.T, eng *Engine, mock *tmux.Mock, a, b string, act func()) (before, after []string) {
	t.Helper()
	old := surfaceOf(t, eng, a, "agent").Tmux
	mock.Reset()
	ran := false
	eng.Panes = panes.Tmux(startWatcher{mock, func(pane string) {
		// The IDs recorded for a's agent are now those of b's agent.
		if ran || pane != old.PaneID {
			return
		}
		ran = true
		if now := panesOfWindow(t, mock, old.WindowID); !slices.Equal(now, []string{pane}) {
			t.Fatalf("the window recorded for a's agent, %s, has the panes %v; the fixture needs it to be b's, with %s alone", old.WindowID, now, pane)
		}
		eng.Panes = panes.Tmux(mock)
		before = tmuxState(t, mock, "labs")
		act()
		after = tmuxState(t, mock, "labs")
	}})
	if _, err := eng.Recover(); err != nil {
		t.Fatal(err)
	}
	eng.Panes = panes.Tmux(mock)
	if !ran {
		t.Fatalf("recovery started no agent in %s, the pane recorded for a's agent", old.PaneID)
	}
	return before, after
}

// refused reports whether err is a close that changed nothing because the
// panes could not be shown to be those of what was closed.
func refused(err error) bool {
	var no *NotOwnerError
	return errors.As(err, &no)
}

// A close during a recovery that has not saved is refused and changes
// neither tmux nor the record: the IDs recorded for a's agent are those of
// another bay's new pane.
func TestClose_DuringUnsavedRecovery(t *testing.T) {
	cases := map[string]func(eng *Engine, a string) error{
		"surface close": func(eng *Engine, a string) error { return eng.SurfaceClose("labs", a, "agent", false) },
		"surface close with force": func(eng *Engine, a string) error {
			return eng.SurfaceClose("labs", a, "agent", true)
		},
		"bay close": func(eng *Engine, a string) error { return eng.BayClose("labs", a, true) },
		"bay close of all": func(eng *Engine, a string) error {
			_, skipped, err := eng.BayCloseAll("labs", true, true, false)
			if err != nil {
				return err
			}
			for _, line := range skipped {
				if strings.Contains(line, a) && strings.Contains(line, "nothing was changed") {
					return &NotOwnerError{}
				}
			}
			return fmt.Errorf("the close of all skipped %v, without %s", skipped, a)
		},
	}
	for name, act := range cases {
		t.Run(name, func(t *testing.T) {
			eng, mock, a, b, warnings := staleFixture(t)
			recorded := *surfaceOf(t, eng, a, "agent").Tmux
			before, after := duringRecovery(t, eng, mock, a, b, func() {
				if err := act(eng, a); !refused(err) {
					t.Errorf("the close was not refused: %v", err)
				}
				if s := surfaceOf(t, eng, a, "agent"); s == nil || s.Tmux == nil || *s.Tmux != recorded {
					t.Errorf("a's agent was recorded as %+v, and after the close: %+v", recorded, s)
				}
			})
			if !slices.Equal(before, after) {
				t.Errorf("tmux had %v, and after the close %v", before, after)
			}
			if warnings.Len() > 0 {
				t.Errorf("warnings: %q", warnings.String())
			}
		})
	}
}

// After such a close, recovery finishes, and both agents are recorded in
// panes that run.
func TestClose_DuringUnsavedRecoveryLeavesBothBays(t *testing.T) {
	eng, mock, a, b, _ := staleFixture(t)
	duringRecovery(t, eng, mock, a, b, func() {
		if err := eng.SurfaceClose("labs", a, "agent", false); !refused(err) {
			t.Fatal(err)
		}
	})
	for _, bay := range []string{a, b} {
		s := surfaceOf(t, eng, bay, "agent")
		if s == nil || s.Tmux == nil {
			t.Fatalf("the agent of %s after recovery: %+v", bay, s)
		}
		if ok, _ := mock.PaneExists(s.Tmux.PaneID); !ok {
			t.Errorf("the agent of %s is recorded in %s, which does not run", bay, s.Tmux.PaneID)
		}
	}
}

// A split and a rename during a recovery that has not saved leave the other
// bay's window as it is. The new surface gets a window of its own.
func TestSplitAndRename_DuringUnsavedRecovery(t *testing.T) {
	t.Run("split", func(t *testing.T) {
		eng, mock, a, b, _ := staleFixture(t)
		before, after := duringRecovery(t, eng, mock, a, b, func() {
			if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: a, Type: manifest.SurfaceTypeShell, Name: "more", SplitDir: "h"}); err != nil {
				t.Fatal(err)
			}
		})
		if len(after) != len(before)+1 {
			t.Fatalf("tmux had %v, and after the split %v", before, after)
		}
		for _, line := range before {
			if !slices.Contains(after, line) {
				t.Errorf("%q is gone or changed: %v", line, after)
			}
		}
		made := surfaceOf(t, eng, a, "more")
		if made == nil || made.Tmux == nil {
			t.Fatalf("the new surface: %+v", made)
		}
		for _, line := range before {
			if strings.HasPrefix(line, made.Tmux.WindowID+" ") {
				t.Errorf("the new surface is in %s, a window that was there before", made.Tmux.WindowID)
			}
		}
	})
	t.Run("restore", func(t *testing.T) {
		eng, mock, a, b, _ := staleFixture(t)
		if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: a, Type: manifest.SurfaceTypeShell, Name: "third", SplitDir: "v"}); err != nil {
			t.Fatal(err)
		}
		if err := eng.SurfaceClose("labs", a, "third", false); err != nil {
			t.Fatal(err)
		}
		before, after := duringRecovery(t, eng, mock, a, b, func() {
			if _, _, err := eng.SurfaceRestore("labs"); err != nil {
				t.Fatal(err)
			}
		})
		if len(after) != len(before)+1 {
			t.Fatalf("tmux had %v, and after the restore %v", before, after)
		}
		for _, line := range before {
			if !slices.Contains(after, line) {
				t.Errorf("%q is gone or changed: %v", line, after)
			}
		}
	})
	t.Run("rename", func(t *testing.T) {
		eng, mock, a, b, _ := staleFixture(t)
		before, after := duringRecovery(t, eng, mock, a, b, func() {
			if err := eng.BayRename("labs", a, "renamed"); err != nil {
				t.Fatal(err)
			}
			if err := eng.SurfaceRename("labs", a, "sh", "sh2"); err != nil {
				t.Fatal(err)
			}
		})
		if !slices.Equal(before, after) {
			t.Errorf("tmux had %v, and after the renames %v", before, after)
		}
	})
}

// byHand restarts tmux and makes a session with the dock's name that has
// windows with the IDs recorded for the dock.
func byHand(t *testing.T, mock *tmux.Mock, id string) {
	t.Helper()
	mock.Reset()
	if err := mock.NewSession("labs"); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		w, err := mock.NewWindow("labs", "mine", "/tmp")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := mock.SplitWindow(w, "v", "/tmp", false); err != nil {
			t.Fatal(err)
		}
	}
	if id != "" {
		_ = mock.SetSessionOption("labs", tmux.SessionIDOption, id)
	}
}

func recordOf(t *testing.T, eng *Engine) string {
	t.Helper()
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	dock := m.FindDock("labs")
	for _, s := range dock.Surfaces {
		out = append(out, fmt.Sprintf("dock/%s %+v", s.Name, s.Tmux))
	}
	for _, bay := range dock.Bays {
		for _, s := range bay.Surfaces {
			out = append(out, fmt.Sprintf("%s/%s %+v", bay.ID, s.Name, s.Tmux))
		}
	}
	return dock.SessionID + " " + strings.Join(out, "; ")
}

// tmux was restarted and a session with the dock's name was made by hand. A
// close is refused and changes neither that session nor the record, with or
// without an ID on the session. A rename changes no window's name.
func TestClose_AfterRestartWithoutRecovery(t *testing.T) {
	for name, id := range map[string]string{"no ID": "", "another ID": "by-hand"} {
		t.Run(name, func(t *testing.T) {
			eng, mock, a, _, warnings := staleFixture(t)
			byHand(t, mock, id)
			before, record := tmuxState(t, mock, "labs"), recordOf(t, eng)
			if err := eng.SurfaceClose("labs", a, "sh", false); !refused(err) {
				t.Errorf("surface close: %v", err)
			}
			if err := eng.BayClose("labs", a, true); !refused(err) {
				t.Errorf("bay close: %v", err)
			}
			if now := recordOf(t, eng); now != record {
				t.Errorf("the record was %s, and after the closes %s", record, now)
			}
			if err := eng.BayRename("labs", a, "renamed"); err != nil {
				t.Fatal(err)
			}
			if after := tmuxState(t, mock, "labs"); !slices.Equal(before, after) {
				t.Errorf("tmux had %v, and after the commands %v", before, after)
			}
			if warnings.Len() > 0 {
				t.Errorf("warnings: %q", warnings.String())
			}
		})
	}
}

// With no session at all there is nothing to leave open and nothing to say.
func TestClose_WithNoSession(t *testing.T) {
	eng, mock, a, _, warnings := staleFixture(t)
	mock.Reset()
	if err := eng.SurfaceClose("labs", a, "sh", false); err != nil {
		t.Fatal(err)
	}
	if err := eng.BayClose("labs", a, true); err != nil {
		t.Fatal(err)
	}
	if warnings.Len() > 0 {
		t.Errorf("warnings: %q", warnings.String())
	}
}

// The session is the recorded one when a command reads it. tmux is then
// restarted and a session is made by hand before the command changes tmux:
// the tmux command checks again and changes nothing there. A close that
// runs outside the pane it closes is refused, and the record keeps what it
// had. A close that runs in that pane has changed the record by then, and
// says that it closed no pane.
func TestClose_SessionChangesBeforeTheKill(t *testing.T) {
	cases := map[string]struct {
		act    func(eng *Engine, a string) error
		in     string // the surface of a that the command runs in, or ""
		closes bool
	}{
		"a pane": {func(eng *Engine, a string) error { return eng.SurfaceClose("labs", a, "sh", false) }, "", true},
		"a pane, from inside it": {func(eng *Engine, a string) error {
			return eng.SurfaceClose("labs", a, "sh", false)
		}, "sh", true},
		"a window": {func(eng *Engine, a string) error { return eng.BayClose("labs", a, true) }, "", true},
		"a window, from inside it": {func(eng *Engine, a string) error {
			return eng.BayClose("labs", a, true)
		}, "agent", true},
		"a rename": {func(eng *Engine, a string) error { return eng.BayRename("labs", a, "renamed") }, "", false},
		"a split": {func(eng *Engine, a string) error {
			return eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: a, Type: manifest.SurfaceTypeShell, Name: "more", SplitDir: "h"})
		}, "", false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			eng, mock, a, _, warnings := staleFixture(t)
			if c.in != "" {
				runIn(t, eng, surfaceOf(t, eng, a, c.in).Tmux.PaneID)
			}
			record := recordOf(t, eng)
			var before []string
			mock.OnOwned = func(string, tmux.Owner) {
				if before == nil {
					byHand(t, mock, "by-hand")
					before = tmuxState(t, mock, "labs")
				}
			}
			err := c.act(eng, a)
			switch {
			case c.closes && c.in == "":
				if !refused(err) {
					t.Errorf("the close was not refused: %v", err)
				}
				if now := recordOf(t, eng); now != record {
					t.Errorf("the record was %s, and after the close %s", record, now)
				}
				if warnings.Len() > 0 {
					t.Errorf("warnings: %q", warnings.String())
				}
			case c.closes:
				if err != nil {
					t.Fatal(err)
				}
				if recordOf(t, eng) == record {
					t.Errorf("the record did not change")
				}
				if warnings.Len() == 0 {
					t.Errorf("no warning")
				}
			default:
				if err != nil {
					t.Fatal(err)
				}
			}
			if before == nil {
				t.Fatal("the command ran no checked tmux command")
			}
			after := tmuxState(t, mock, "labs")
			for _, line := range before {
				if !slices.Contains(after, line) {
					t.Errorf("%q is gone or changed after %s: %v", line, name, after)
				}
			}
			// The split makes a window of its own.
			if made := len(after) - len(before); made != 0 && !(name == "a split" && made == 1) {
				t.Errorf("tmux had %v, and after %s %v", before, name, after)
			}
		})
	}
}

// The last home surface is recorded with the ID that the only window of a
// new session has. A close is refused: the session is not killed, and the
// record keeps the home bay and the dock's session ID.
func TestHomeClose_WithIDsOfAnotherSession(t *testing.T) {
	for name, close := range map[string]func(eng *Engine) error{
		"surface close": func(eng *Engine) error { return eng.SurfaceClose("labs", manifest.HomeBayID, "shell", true) },
		"bay close":     func(eng *Engine) error { return eng.BayClose("labs", manifest.HomeBayID, true) },
		"close all": func(eng *Engine) error {
			_, skipped, err := eng.BayCloseAll("labs", true, true, false)
			if err == nil && len(skipped) == 1 && strings.Contains(skipped[0], "nothing was changed") {
				return &NotOwnerError{}
			}
			return fmt.Errorf("the close of all skipped %v: %v", skipped, err)
		},
	} {
		t.Run(name, func(t *testing.T) {
			eng, _ := testEngine(t)
			mock := mockOf(eng)
			warnings := &bytes.Buffer{}
			eng.Stderr = warnings
			if err := eng.Home("labs"); err != nil {
				t.Fatal(err)
			}
			m, _ := eng.LoadManifest()
			home := m.FindDock("labs").FindBayByID(manifest.HomeBayID)
			if home == nil || len(home.Surfaces) != 1 {
				t.Fatalf("home: %+v", home)
			}
			window := home.Surfaces[0].Tmux.WindowID
			mock.Reset()
			if err := mock.NewSession("labs"); err != nil {
				t.Fatal(err)
			}
			_ = mock.SetSessionOption("labs", tmux.SessionIDOption, "by-hand")
			for {
				windows, _ := mock.ListWindows("labs")
				if slices.ContainsFunc(windows, func(w tmux.Window) bool { return w.ID == window }) {
					for _, w := range windows {
						if w.ID != window {
							_ = mock.KillWindow(w.ID)
						}
					}
					break
				}
				if _, err := mock.NewWindow("labs", "mine", "/tmp"); err != nil {
					t.Fatal(err)
				}
			}
			before, record := tmuxState(t, mock, "labs"), recordOf(t, eng)
			if would, err := eng.SurfaceCloseWouldDismissDock("labs", manifest.HomeBayID, "shell"); would || err != nil {
				t.Errorf("SurfaceCloseWouldDismissDock: %v, %v", would, err)
			}
			if would, err := eng.BayCloseWouldDismissDock("labs", manifest.HomeBayID); would || err != nil {
				t.Errorf("BayCloseWouldDismissDock: %v, %v", would, err)
			}
			if would, err := eng.BayCloseAllWouldDismissDock("labs"); would || err != nil {
				t.Errorf("BayCloseAllWouldDismissDock: %v, %v", would, err)
			}
			if err := close(eng); !refused(err) {
				t.Errorf("the close was not refused: %v", err)
			}
			if after := tmuxState(t, mock, "labs"); !slices.Equal(before, after) {
				t.Errorf("tmux had %v, and after the close %v", before, after)
			}
			if now := recordOf(t, eng); now != record {
				t.Errorf("the record was %s, and after the close %s", record, now)
			}
		})
	}
}

// A dock-level surface recorded with the IDs of another session's window:
// the close is refused, and the window and the record stay.
func TestDockSurfaceClose_WithIDsOfAnotherSession(t *testing.T) {
	eng, _ := testEngine(t)
	mock := mockOf(eng)
	if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"}); err != nil {
		t.Fatal(err)
	}
	if err := eng.DockEditorAdd("labs", "vi", "/tmp"); err != nil {
		t.Fatal(err)
	}
	byHand(t, mock, "")
	before, record := tmuxState(t, mock, "labs"), recordOf(t, eng)
	if err := eng.DockSurfaceClose("labs", "edit"); !refused(err) {
		t.Errorf("the close was not refused: %v", err)
	}
	if after := tmuxState(t, mock, "labs"); !slices.Equal(before, after) {
		t.Errorf("tmux had %v, and after the close %v", before, after)
	}
	if now := recordOf(t, eng); now != record {
		t.Errorf("the record was %s, and after the close %s", record, now)
	}
}

// markers returns the session ID in the dock's record and on its session.
func markers(t *testing.T, eng *Engine, mock *tmux.Mock) (recorded, live string) {
	t.Helper()
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	live, _ = mock.GetSessionOption("labs", tmux.SessionIDOption)
	return m.FindDock("labs").SessionID, live
}

// actsOn checks that a split, a rename, a surface close and a bay close of
// the bay each change the bay's own window, and nothing is said.
func actsOn(t *testing.T, eng *Engine, mock *tmux.Mock, bay string, warnings *bytes.Buffer) {
	t.Helper()
	agent := surfaceOf(t, eng, bay, "agent").Tmux
	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: bay, Type: manifest.SurfaceTypeShell, Name: "more", SplitDir: "h"}); err != nil {
		t.Fatal(err)
	}
	more := surfaceOf(t, eng, bay, "more").Tmux
	if more.WindowID != agent.WindowID {
		t.Errorf("the split made a pane in %s, and the bay's window is %s", more.WindowID, agent.WindowID)
	}
	if err := eng.BayRename("labs", bay, "renamed"); err != nil {
		t.Fatal(err)
	}
	if state := tmuxState(t, mock, "labs"); !slices.ContainsFunc(state, func(line string) bool {
		return strings.HasPrefix(line, agent.WindowID+" ") && strings.Contains(line, "renamed")
	}) {
		t.Errorf("the bay's window %s is not named for the bay: %v", agent.WindowID, state)
	}
	if err := eng.SurfaceClose("labs", bay, "more", false); err != nil {
		t.Fatal(err)
	}
	if ok, _ := mock.PaneExists(more.PaneID); ok {
		t.Errorf("the closed surface's pane %s still runs", more.PaneID)
	}
	if ok, _ := mock.PaneExists(agent.PaneID); !ok {
		t.Errorf("the agent's pane %s is gone", agent.PaneID)
	}
	if err := eng.BayClose("labs", bay, true); err != nil {
		t.Fatal(err)
	}
	if ok, _ := mock.WindowExists(agent.WindowID); ok {
		t.Errorf("the bay's window %s is still there", agent.WindowID)
	}
	if surfaceOf(t, eng, bay, "agent") != nil {
		t.Errorf("the bay is still recorded")
	}
	if warnings.Len() > 0 {
		t.Errorf("warnings: %q", warnings.String())
	}
}

// tmux was restarted, and a bay was made before any recovery. The new
// session's ID is not saved, because the dock has surfaces recorded in the
// old one. The new bay's panes have their stamps, so the commands act on
// them, and a bay recorded before the restart is still refused.
func TestBayMadeAfterRestartBeforeRecovery(t *testing.T) {
	eng, mock, a, _, warnings := staleFixture(t)
	mock.Reset()
	made, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	if recorded, live := markers(t, eng, mock); recorded == live || live == "" {
		t.Fatalf("the record has the session ID %q and the session %q; the case needs them to differ", recorded, live)
	}
	if err := eng.BayClose("labs", a, true); !refused(err) {
		t.Errorf("the close of a bay recorded before the restart: %v", err)
	}
	actsOn(t, eng, mock, made.ID, warnings)
}

// A dock whose record has no session ID, in a session that has none. Panes
// with stamps are acted on. Panes without them, which an earlier version
// made, are not, and a close of them is refused.
func TestDockWithNoSessionID(t *testing.T) {
	without := func(t *testing.T) (*Engine, *tmux.Mock, string, *bytes.Buffer) {
		eng, mock, a, _, warnings := staleFixture(t)
		if err := eng.withManifest(func(m *manifest.Manifest) error {
			m.FindDock("labs").SessionID = ""
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		_ = mock.SetSessionOption("labs", tmux.SessionIDOption, "")
		return eng, mock, a, warnings
	}
	t.Run("panes with stamps", func(t *testing.T) {
		eng, mock, a, warnings := without(t)
		actsOn(t, eng, mock, a, warnings)
	})
	t.Run("panes without stamps", func(t *testing.T) {
		eng, mock, a, _ := without(t)
		for _, name := range []string{"agent", "sh"} {
			_ = mock.SetPaneOption(surfaceOf(t, eng, a, name).Tmux.PaneID, tmux.PaneSurfaceOption, "")
		}
		before, record := tmuxState(t, mock, "labs"), recordOf(t, eng)
		if err := eng.SurfaceClose("labs", a, "sh", false); !refused(err) {
			t.Errorf("surface close: %v", err)
		}
		if err := eng.BayClose("labs", a, true); !refused(err) {
			t.Errorf("bay close: %v", err)
		}
		if after := tmuxState(t, mock, "labs"); !slices.Equal(before, after) {
			t.Errorf("tmux had %v, and after the closes %v", before, after)
		}
		if now := recordOf(t, eng); now != record {
			t.Errorf("the record was %s, and after the closes %s", record, now)
		}
	})
}

// Two recoveries overlap: the first is held before it saves, the second runs
// to its end, and the first then saves. The record has the ID that the
// second gave the session, and panes that run, so the commands act on them.
// They also do when the record has another session ID, as earlier versions
// of bay left it, because the panes have their stamps.
func TestAfterTwoRecoveries(t *testing.T) {
	eng, mock, a, _, warnings := staleFixture(t)
	old := surfaceOf(t, eng, a, "agent").Tmux
	mock.Reset()
	second := false
	eng.Panes = panes.Tmux(startWatcher{mock, func(pane string) {
		if second || pane != old.PaneID {
			return
		}
		second = true
		held := eng.Panes
		eng.Panes = panes.Tmux(mock)
		if _, err := eng.Recover(); err != nil {
			t.Fatal(err)
		}
		eng.Panes = held
	}})
	if _, err := eng.Recover(); err != nil {
		t.Fatal(err)
	}
	eng.Panes = panes.Tmux(mock)
	if !second {
		t.Fatal("the second recovery did not run")
	}
	recorded, live := markers(t, eng, mock)
	agent := surfaceOf(t, eng, a, "agent").Tmux
	if ok, _ := mock.PaneExists(agent.PaneID); recorded != live || !ok {
		t.Fatalf("the record has the session ID %q and the session %q, and a's agent is recorded in %s (running: %v)", recorded, live, agent.PaneID, ok)
	}
	if err := eng.withDock("labs", func(m *manifest.Manifest) error {
		m.FindDock("labs").SessionID = "of-the-first-recovery"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	actsOn(t, eng, mock, a, warnings)
}

// tmux was restarted and bays were made before any recovery, so the record
// has the same window and pane IDs twice: for a, from the old server, and for
// a new bay, whose pane has its mark. A split and a rename of a do not change
// the new bay's window, and a close of a is refused.
func TestTwoBaysRecordedWithTheSameIDs(t *testing.T) {
	eng, mock, a, _, warnings := staleFixture(t)
	old := *surfaceOf(t, eng, a, "agent").Tmux
	mock.Reset()
	var twin string
	for i := range 8 {
		made, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"})
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			// A second pane, as the bay closed in the fixture had, so
			// that the IDs given out next are those recorded for a.
			if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: made.ID, Type: manifest.SurfaceTypeShell, Name: "sh", SplitDir: "v"}); err != nil {
				t.Fatal(err)
			}
		}
		if now := surfaceOf(t, eng, made.ID, "agent").Tmux; now.WindowID == old.WindowID && now.PaneID == old.PaneID {
			twin = made.ID
			break
		}
	}
	if twin == "" {
		t.Fatalf("no new bay got the IDs %s %s recorded for a's agent", old.WindowID, old.PaneID)
	}
	if err := eng.BayRename("labs", twin, "twin"); err != nil {
		t.Fatal(err)
	}
	before := tmuxState(t, mock, "labs")
	if !slices.ContainsFunc(before, func(line string) bool {
		return strings.HasPrefix(line, old.WindowID+" "+old.PaneID+" ") && strings.Contains(line, "twin")
	}) {
		t.Fatalf("the new bay's window is not named for it: %v", before)
	}
	if err := eng.BayRename("labs", a, "renamed-a"); err != nil {
		t.Fatal(err)
	}
	if err := eng.SurfaceRename("labs", a, "sh", "sh2"); err != nil {
		t.Fatal(err)
	}
	if err := eng.SurfaceClose("labs", a, "agent", true); !refused(err) {
		t.Errorf("surface close of a: %v", err)
	}
	if err := eng.BayClose("labs", a, true); !refused(err) {
		t.Errorf("bay close of a: %v", err)
	}
	if after := tmuxState(t, mock, "labs"); !slices.Equal(before, after) {
		t.Errorf("tmux had %v, and after the commands on a %v", before, after)
	}
	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: a, Type: manifest.SurfaceTypeShell, Name: "more", SplitDir: "h"}); err != nil {
		t.Fatal(err)
	}
	if more := surfaceOf(t, eng, a, "more").Tmux; more.WindowID == old.WindowID {
		t.Errorf("the split of a made a pane in %s, the new bay's window", more.WindowID)
	}
	if panes := panesOfWindow(t, mock, old.WindowID); !slices.Equal(panes, []string{old.PaneID}) {
		t.Errorf("the new bay's window has the panes %v", panes)
	}
	// The new bay's own commands act on that window.
	actsOn(t, eng, mock, twin, warnings)
}

// failingRemoval is the git stand-in with a worktree removal that fails.
type failingRemoval struct{ *git.Mock }

func (failingRemoval) RemoveWorktree(string, string, bool) error {
	return errors.New("the removal failed")
}

// A worktree removal that fails stops the close before any window is
// killed: the bay stays recorded with its windows.
func TestBayClose_FailedRemovalKillsNothing(t *testing.T) {
	eng, _ := testEngine(t)
	mock := mockOf(eng)
	made, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	eng.Git = failingRemoval{eng.Git.(*git.Mock)}
	before := tmuxState(t, mock, "labs")
	if err := eng.BayClose("labs", made.ID, false); err == nil || !strings.Contains(err.Error(), "the removal failed") {
		t.Fatalf("BayClose: %v", err)
	}
	if after := tmuxState(t, mock, "labs"); !slices.Equal(before, after) {
		t.Errorf("tmux had %v, and after the failed close %v", before, after)
	}
	if surfaceOf(t, eng, made.ID, "agent") == nil {
		t.Errorf("the bay left the record")
	}
}

// A close whose kill tmux refuses after the worktree was removed says so,
// and the record keeps the bay.
func TestBayClose_RefusedAfterTheRemovalSaysSo(t *testing.T) {
	eng, mock, a, _, _ := staleFixture(t)
	record := recordOf(t, eng)
	mock.OnOwned = func(string, tmux.Owner) { byHand(t, mock, "by-hand") }
	err := eng.BayClose("labs", a, true)
	if !refused(err) || !strings.Contains(err.Error(), "removed its worktree") || strings.Contains(err.Error(), "nothing was changed") {
		t.Errorf("BayClose: %v", err)
	}
	if now := recordOf(t, eng); now != record {
		t.Errorf("the record was %s, and after the close %s", record, now)
	}
}

// A close from outside the bay removes the worktree, and tmux restarts
// before the kill, which is refused. After `bay recover`, the close is run
// again without force: the worktree, gone from disk and from git, is not
// removed again, and the bay is closed.
func TestBayClose_AgainAfterARefusalAfterTheRemoval(t *testing.T) {
	eng, mock, a, _, _ := staleFixture(t)
	m, _ := eng.LoadManifest()
	folder := m.FindDock("labs").FindBayByID(a).Path
	g := eng.Git.(*git.Mock)
	mock.OnOwned = func(string, tmux.Owner) { byHand(t, mock, "by-hand") }
	if err := eng.BayClose("labs", a, false); !refused(err) || !strings.Contains(err.Error(), "removed its worktree") {
		t.Fatalf("BayClose: %v", err)
	}
	mock.OnOwned = nil
	// git removed the folder with the worktree.
	if err := os.RemoveAll(folder); err != nil {
		t.Fatal(err)
	}
	removals := len(g.RemovedWorktrees())
	if _, err := eng.Recover(); err != nil {
		t.Fatal(err)
	}
	if err := eng.BayClose("labs", a, false); err != nil {
		t.Fatalf("BayClose after bay recover: %v", err)
	}
	if now, _ := eng.LoadManifest(); now.FindDock("labs").FindBayByID(a) != nil {
		t.Errorf("the bay is still recorded")
	}
	if got := len(g.RemovedWorktrees()) - removals; got != 0 {
		t.Errorf("the worktree was removed again %d times", got)
	}
}

// A dock-level surface close kills the window before the record changes,
// and a kill that tmux refuses changes nothing. A close that runs in the
// window changes the record first.
func TestDockSurfaceClose_KillsBeforeTheRecordUnlessItRunsInTheWindow(t *testing.T) {
	for name, inside := range map[string]bool{"outside the window": false, "inside the window": true} {
		t.Run(name, func(t *testing.T) {
			eng, _ := testEngine(t)
			mock := mockOf(eng)
			if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"}); err != nil {
				t.Fatal(err)
			}
			if err := eng.DockEditorAdd("labs", "vi", "/tmp"); err != nil {
				t.Fatal(err)
			}
			m, _ := eng.LoadManifest()
			editor := *m.FindDock("labs").FindDockSurface("edit").Tmux
			if inside {
				runIn(t, eng, editor.PaneID)
			}
			kills := 0
			mock.OnKill = func(method, target string) {
				kills++
				m, _ := manifest.Load(eng.manifestPath)
				if recorded := m.FindDock("labs").FindDockSurface("edit") != nil; recorded == inside {
					t.Errorf("at %s(%s) the editor is recorded: %v", method, target, recorded)
				}
			}
			if err := eng.DockSurfaceClose("labs", "edit"); err != nil {
				t.Fatal(err)
			}
			if kills != 1 {
				t.Errorf("%d kills, want 1", kills)
			}
		})
	}
	t.Run("refused at the kill", func(t *testing.T) {
		eng, _ := testEngine(t)
		mock := mockOf(eng)
		if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"}); err != nil {
			t.Fatal(err)
		}
		if err := eng.DockEditorAdd("labs", "vi", "/tmp"); err != nil {
			t.Fatal(err)
		}
		record := recordOf(t, eng)
		mock.OnOwned = func(string, tmux.Owner) { byHand(t, mock, "by-hand") }
		if err := eng.DockSurfaceClose("labs", "edit"); !refused(err) {
			t.Errorf("the close was not refused: %v", err)
		}
		if now := recordOf(t, eng); now != record {
			t.Errorf("the record was %s, and after the close %s", record, now)
		}
	})
}

// ancestorsOf follows the parents of a process up to the first process.
func TestAncestorsOf(t *testing.T) {
	procs := []occupant.Process{{PID: 1, PPID: 0}, {PID: 50, PPID: 1}, {PID: 60, PPID: 50}, {PID: 70, PPID: 60}, {PID: 80, PPID: 50}}
	got := ancestorsOf(70, procs)
	if want := map[int]bool{70: true, 60: true, 50: true}; !maps.Equal(got, want) {
		t.Errorf("ancestorsOf(70) = %v, want %v", got, want)
	}
	// A loop in the table ends the walk.
	if got := ancestorsOf(5, []occupant.Process{{PID: 5, PPID: 6}, {PID: 6, PPID: 5}}); len(got) != 2 {
		t.Errorf("ancestorsOf in a loop = %v", got)
	}
}

// When the processes cannot be read, a close changes the record first, as
// one that runs in the pane does.
func TestClose_ProcessesUnreadableChangesTheRecordFirst(t *testing.T) {
	eng, _ := testEngine(t)
	eng.ancestors = func() (map[int]bool, error) { return nil, errors.New("ps failed") }
	if _, err := eng.BayNew(BayNewOptions{Dock: "labs"}); err != nil {
		t.Fatal(err)
	}
	mock := mockOf(eng)
	kills := 0
	mock.OnKill = func(method, target string) {
		kills++
		m, _ := manifest.Load(eng.manifestPath)
		if m.FindDock("labs").FindBayByID("b1001") != nil {
			t.Errorf("at %s(%s) the bay is still recorded", method, target)
		}
	}
	if err := eng.BayClose("labs", "b1001", true); err != nil {
		t.Fatal(err)
	}
	if kills == 0 {
		t.Errorf("no kill")
	}
}

// A dock-level surface is closed in the recorded session, and also in a
// session with another ID when its pane has its mark.
func TestDockSurfaceClose_ClosesItsOwnWindow(t *testing.T) {
	for name, change := range map[string]func(mock *tmux.Mock){
		"the recorded session": func(*tmux.Mock) {},
		"another session ID, a marked pane": func(mock *tmux.Mock) {
			_ = mock.SetSessionOption("labs", tmux.SessionIDOption, "another")
		},
	} {
		t.Run(name, func(t *testing.T) {
			eng, _ := testEngine(t)
			mock := mockOf(eng)
			warnings := &bytes.Buffer{}
			eng.Stderr = warnings
			made, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"})
			if err != nil {
				t.Fatal(err)
			}
			if err := eng.DockEditorAdd("labs", "vi", "/tmp"); err != nil {
				t.Fatal(err)
			}
			m, _ := eng.LoadManifest()
			editor := m.FindDock("labs").FindDockSurface("edit").Tmux
			change(mock)
			if err := eng.DockSurfaceClose("labs", "edit"); err != nil {
				t.Fatal(err)
			}
			if ok, _ := mock.WindowExists(editor.WindowID); ok {
				t.Errorf("the editor's window %s is still there", editor.WindowID)
			}
			if ok, _ := mock.PaneExists(surfaceOf(t, eng, made.ID, "agent").Tmux.PaneID); !ok {
				t.Errorf("the bay's agent pane is gone")
			}
			m, _ = eng.LoadManifest()
			if m.FindDock("labs").FindDockSurface("edit") != nil {
				t.Errorf("the editor is still recorded")
			}
			if warnings.Len() > 0 {
				t.Errorf("warnings: %q", warnings.String())
			}
		})
	}
}

// A bay that has no pane recorded has nothing in tmux to close, so its close
// is not refused in a session that is not the recorded one, and changes
// nothing there.
func TestClose_BayWithNoRecordedPane(t *testing.T) {
	eng, mock, a, _, warnings := staleFixture(t)
	if err := eng.withManifest(func(m *manifest.Manifest) error {
		bay := m.FindDock("labs").FindBayByID(a)
		for i := range bay.Surfaces {
			bay.Surfaces[i].Tmux = nil
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	byHand(t, mock, "by-hand")
	before := tmuxState(t, mock, "labs")
	if err := eng.SurfaceClose("labs", a, "sh", false); err != nil {
		t.Errorf("surface close: %v", err)
	}
	if err := eng.BayClose("labs", a, true); err != nil {
		t.Errorf("bay close: %v", err)
	}
	if after := tmuxState(t, mock, "labs"); !slices.Equal(before, after) {
		t.Errorf("tmux had %v, and after the closes %v", before, after)
	}
	if surfaceOf(t, eng, a, "agent") != nil {
		t.Errorf("the bay is still recorded")
	}
	if warnings.Len() > 0 {
		t.Errorf("warnings: %q", warnings.String())
	}
}

// unanswering is the tmux stand-in with a tmux that does not answer: its
// session check fails, or its owner-checked kills do.
type unanswering struct {
	*tmux.Mock
	check, kill bool
}

var errNoAnswer = errors.New("tmux has-session: signal: killed")

func (u unanswering) HasSession(name string) (bool, error) {
	if u.check {
		return false, errNoAnswer
	}
	return u.Mock.HasSession(name)
}

func (u unanswering) GetSessionOption(session, option string) (string, error) {
	if u.check {
		return "", errNoAnswer
	}
	return u.Mock.GetSessionOption(session, option)
}

func (u unanswering) KillWindowOf(o tmux.Owner, windowID string) (bool, error) {
	if u.kill {
		return false, errNoAnswer
	}
	return u.Mock.KillWindowOf(o, windowID)
}

func (u unanswering) KillPaneOf(o tmux.Owner, windowID, paneID string) (bool, error) {
	if u.kill {
		return false, errNoAnswer
	}
	return u.Mock.KillPaneOf(o, windowID, paneID)
}

// When tmux does not answer the check that a close makes, the close is
// refused, says so, and changes nothing. When it does not answer the kill,
// the close warns that the panes may be open.
func TestClose_TmuxDoesNotAnswer(t *testing.T) {
	t.Run("at the check", func(t *testing.T) {
		eng, mock, a, _, _ := staleFixture(t)
		_ = mock.SetSessionOption("labs", tmux.SessionIDOption, recordOfSession(t, eng))
		record, before := recordOf(t, eng), tmuxState(t, mock, "labs")
		eng.Panes = panes.Tmux(unanswering{Mock: mock, check: true})
		for name, act := range map[string]func() error{
			"bay close":     func() error { return eng.BayClose("labs", a, true) },
			"surface close": func() error { return eng.SurfaceClose("labs", a, "sh", false) },
		} {
			err := act()
			var no *NotOwnerError
			if !errors.As(err, &no) || !no.Unanswered || !strings.Contains(err.Error(), "tmux did not answer") {
				t.Errorf("%s: %v", name, err)
			}
		}
		if now := recordOf(t, eng); now != record {
			t.Errorf("the record was %s, and after the closes %s", record, now)
		}
		if after := tmuxState(t, mock, "labs"); !slices.Equal(before, after) {
			t.Errorf("tmux had %v, and after the closes %v", before, after)
		}
	})
	// A close that runs outside the panes it closes kills them before the
	// record changes: a kill without an answer stops it, and the record
	// keeps what it closes. One that runs in them changes the record first,
	// and warns.
	for name, inside := range map[string]bool{"at the kill": false, "at the kill, from inside": true} {
		t.Run(name, func(t *testing.T) {
			eng, _ := testEngine(t)
			mock := mockOf(eng)
			warnings := &bytes.Buffer{}
			eng.Stderr = warnings
			made, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"})
			if err != nil {
				t.Fatal(err)
			}
			if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: made.ID, Type: manifest.SurfaceTypeShell, Name: "sh", SplitDir: "v"}); err != nil {
				t.Fatal(err)
			}
			if inside {
				runIn(t, eng, surfaceOf(t, eng, made.ID, "sh").Tmux.PaneID)
			}
			record := recordOf(t, eng)
			eng.Panes = panes.Tmux(unanswering{Mock: mock, kill: true})
			err = eng.SurfaceClose("labs", made.ID, "sh", false)
			if inside {
				if err != nil || !strings.Contains(warnings.String(), "tmux did not answer") {
					t.Errorf("SurfaceClose: %v; warnings %q", err, warnings.String())
				}
				return
			}
			var no *NotOwnerError
			if !errors.As(err, &no) || !no.Unanswered || !strings.Contains(err.Error(), "may be closed or open") {
				t.Errorf("SurfaceClose: %v", err)
			}
			if now := recordOf(t, eng); now != record {
				t.Errorf("the record was %s, and after the close %s", record, now)
			}
		})
	}
}

// recordOfSession is the session ID the record has for labs.
func recordOfSession(t *testing.T, eng *Engine) string {
	t.Helper()
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	return m.FindDock("labs").SessionID
}

// A forced dock close of a dock whose panes bay cannot show to be its own
// kills the session by name. Each bay it cannot close as it closes a bay is
// archived with its worktree and branch kept, and is named. Without force
// the refusal names the forced dock close.
func TestDockClose_PanesNotItsOwn(t *testing.T) {
	unmarked := func(t *testing.T, stamped ...string) (*Engine, *tmux.Mock, string, string, *bytes.Buffer) {
		eng, mock, a, b, warnings := staleFixture(t)
		if err := eng.withManifest(func(m *manifest.Manifest) error {
			m.FindDock("labs").SessionID = ""
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		_ = mock.SetSessionOption("labs", tmux.SessionIDOption, "")
		for i, id := range []string{a, b} {
			if slices.Contains(stamped, []string{"a", "b"}[i]) {
				continue
			}
			m, _ := eng.LoadManifest()
			for _, s := range m.FindDock("labs").FindBayByID(id).Surfaces {
				_ = mock.SetPaneOption(s.Tmux.PaneID, tmux.PaneSurfaceOption, "")
			}
		}
		return eng, mock, a, b, warnings
	}
	t.Run("without force", func(t *testing.T) {
		eng, _, _, _, _ := unmarked(t)
		record := recordOf(t, eng)
		err := eng.DockClose("labs", false)
		if !refused(err) || !strings.Contains(err.Error(), "`bay dock close labs --force`") {
			t.Errorf("DockClose: %v", err)
		}
		if now := recordOf(t, eng); now != record {
			t.Errorf("the record was %s, and after the close %s", record, now)
		}
	})
	// The first bay can be shown to be bay's and could be closed; the
	// second cannot. Nothing is closed.
	t.Run("without force, a closable bay first", func(t *testing.T) {
		eng, mock, a, _, _ := unmarked(t, "a")
		record, before := recordOf(t, eng), tmuxState(t, mock, "labs")
		g := eng.Git.(*git.Mock)
		removedBefore := len(g.RemovedWorktrees())
		err := eng.DockClose("labs", false)
		if !refused(err) || strings.Contains(err.Error(), a) {
			t.Errorf("DockClose: %v", err)
		}
		if now := recordOf(t, eng); now != record {
			t.Errorf("the record was %s, and after the close %s", record, now)
		}
		if after := tmuxState(t, mock, "labs"); !slices.Equal(before, after) {
			t.Errorf("tmux had %v, and after the close %v", before, after)
		}
		if removed := g.RemovedWorktrees()[removedBefore:]; len(removed) != 0 {
			t.Errorf("worktrees removed: %v", removed)
		}
	})
	t.Run("with force", func(t *testing.T) {
		eng, mock, a, b, warnings := unmarked(t)
		m, _ := eng.LoadManifest()
		paths := map[string]string{}
		branches := map[string]string{}
		for _, id := range []string{a, b} {
			bay := m.FindDock("labs").FindBayByID(id)
			paths[id], branches[id] = bay.Path, bay.Worktree.Branch
		}
		g := eng.Git.(*git.Mock)
		g.SetDirtyFiles(paths[a], 2)
		removedBefore := len(g.RemovedWorktrees())
		if err := eng.DockClose("labs", true); err != nil {
			t.Fatal(err)
		}
		if removed := g.RemovedWorktrees()[removedBefore:]; len(removed) != 0 {
			t.Errorf("worktrees removed: %v", removed)
		}
		if mock.HasSessionCalled("labs") {
			t.Errorf("the session is still there")
		}
		if now, _ := eng.LoadManifest(); now.FindDock("labs") != nil {
			t.Errorf("the dock is still recorded")
		}
		archive, err := manifest.Load(eng.archivePath)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{a, b} {
			archived := archive.FindDock("labs").FindBayByID(id)
			if archived == nil || !archived.Kept || archived.Path != paths[id] {
				t.Errorf("%s in the archive: %+v", id, archived)
				continue
			}
			if holds := archived.KeptHolds; (id == a) != strings.Contains(holds, "2 uncommitted files") {
				t.Errorf("%s holds %q", id, holds)
			}
			want := "labs:" + id + " is archived, and its worktree " + paths[id] + " is kept"
			if branches[id] != "" {
				want += " with the branch " + branches[id]
			}
			if id == a {
				want += ". It holds 2 uncommitted files"
			}
			if !strings.Contains(warnings.String(), want) {
				t.Errorf("warnings %q do not say %q", warnings.String(), want)
			}
		}
	})
}

// A close of a closed item's bay that would be refused takes no claim, so
// the record is not written.
func TestCloseForItem_RefusedTakesNoClaim(t *testing.T) {
	eng, mock, a, _, _ := staleFixture(t)
	_ = mock.SetSessionOption("labs", tmux.SessionIDOption, "another")
	for _, name := range []string{"agent", "sh"} {
		_ = mock.SetPaneOption(surfaceOf(t, eng, a, name).Tmux.PaneID, tmux.PaneSurfaceOption, "")
	}
	var path string
	if err := eng.withManifest(func(m *manifest.Manifest) error {
		bay := m.FindDock("labs").FindBayByID(a)
		bay.Item, path = "the-item", bay.Path
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(eng.manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	err = eng.CloseForItem(ItemClose{Dock: "labs", Bay: a, Item: "the-item", Path: path,
		Still: func(*manifest.Dock, *manifest.Bay) error { return nil }})
	if !refused(err) {
		t.Errorf("CloseForItem: %v", err)
	}
	after, err := os.Stat(eng.manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("the record was written")
	}
}

// In the dock's own session the same commands act.
func TestClose_InTheRecordedSession(t *testing.T) {
	eng, mock, a, b, warnings := staleFixture(t)
	agent, sh := surfaceOf(t, eng, a, "agent").Tmux, surfaceOf(t, eng, a, "sh").Tmux
	other := surfaceOf(t, eng, b, "agent").Tmux
	if err := eng.BayRename("labs", a, "renamed"); err != nil {
		t.Fatal(err)
	}
	if state := tmuxState(t, mock, "labs"); !slices.ContainsFunc(state, func(line string) bool {
		return strings.HasPrefix(line, agent.WindowID+" ") && strings.Contains(line, "renamed")
	}) {
		t.Errorf("the bay's window %s is not named for the bay: %v", agent.WindowID, state)
	}
	if err := eng.SurfaceClose("labs", a, "sh", false); err != nil {
		t.Fatal(err)
	}
	if ok, _ := mock.PaneExists(sh.PaneID); ok {
		t.Errorf("the shell's pane %s still runs", sh.PaneID)
	}
	if ok, _ := mock.PaneExists(agent.PaneID); !ok {
		t.Errorf("the agent's pane %s is gone", agent.PaneID)
	}
	if err := eng.BayClose("labs", a, true); err != nil {
		t.Fatal(err)
	}
	if ok, _ := mock.WindowExists(agent.WindowID); ok {
		t.Errorf("the bay's window %s is still there", agent.WindowID)
	}
	if ok, _ := mock.PaneExists(other.PaneID); !ok {
		t.Errorf("the other bay's pane %s is gone", other.PaneID)
	}
	if warnings.Len() > 0 {
		t.Errorf("warnings: %q", warnings.String())
	}
}

// A dock-level surface close does not hold the record's lock while tmux
// kills the window: a slow tmux does not hold back other commands.
func TestDockSurfaceClose_KillsOutsideTheRecordLock(t *testing.T) {
	eng, _ := testEngine(t)
	mock := mockOf(eng)
	if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"}); err != nil {
		t.Fatal(err)
	}
	if err := eng.DockEditorAdd("labs", "vi", "/tmp"); err != nil {
		t.Fatal(err)
	}
	kills := 0
	mock.OnKill = func(method, target string) {
		kills++
		done := make(chan error, 1)
		go func() {
			done <- manifest.LockedUpdate(eng.manifestPath, func(*manifest.Manifest) error { return nil })
		}()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("taking the lock at %s(%s): %v", method, target, err)
			}
		case <-time.After(2 * time.Second):
			t.Errorf("the record's lock is held at %s(%s)", method, target)
		}
	}
	if err := eng.DockSurfaceClose("labs", "edit"); err != nil {
		t.Fatal(err)
	}
	if kills != 1 {
		t.Errorf("%d kills, want 1", kills)
	}
}
