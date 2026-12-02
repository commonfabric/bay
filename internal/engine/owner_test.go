package engine

import (
	"bytes"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/tmux"
)

// staleFixture is a dock with the bays a and b, each with an agent, where a
// also has a shell split from the agent. A bay made before them was closed,
// so a tmux server that starts again gives the IDs recorded for a to the
// panes and windows that recovery makes for b.
func staleFixture(t *testing.T) (eng *Engine, mock *tmux.Mock, a, b string, warnings *bytes.Buffer) {
	t.Helper()
	eng, _ = testEngine(t)
	mock = eng.Tmux.(*tmux.Mock)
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
		if v, _ := mock.GetWindowOption(w.ID, "@bay-placeholder"); v == "1" {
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
	eng.Tmux = startWatcher{mock, func(pane string) {
		// The IDs recorded for a's agent are now those of b's agent.
		if ran || pane != old.PaneID {
			return
		}
		ran = true
		if now := panesOfWindow(t, mock, old.WindowID); !slices.Equal(now, []string{pane}) {
			t.Fatalf("the window recorded for a's agent, %s, has the panes %v; the fixture needs it to be b's, with %s alone", old.WindowID, now, pane)
		}
		eng.Tmux = mock
		before = tmuxState(t, mock, "labs")
		act()
		after = tmuxState(t, mock, "labs")
	}}
	if _, err := eng.Recover(); err != nil {
		t.Fatal(err)
	}
	eng.Tmux = mock
	if !ran {
		t.Fatalf("recovery started no agent in %s, the pane recorded for a's agent", old.PaneID)
	}
	return before, after
}

// A close during a recovery that has not saved changes the record and kills
// no pane: the recorded IDs are those of another bay's new panes.
func TestClose_DuringUnsavedRecovery(t *testing.T) {
	cases := map[string]struct {
		act    func(eng *Engine, a string) error
		warned string
	}{
		"surface close, a window": {func(eng *Engine, a string) error {
			// With the shell gone the agent is alone in its window.
			if err := eng.SurfaceClose("labs", a, "sh", false); err != nil {
				return err
			}
			return eng.SurfaceClose("labs", a, "agent", false)
		}, `the surface "agent" of labs:`},
		"surface close, a pane": {func(eng *Engine, a string) error {
			return eng.SurfaceClose("labs", a, "agent", false)
		}, `the surface "agent" of labs:`},
		"surface close with force, which closes the bay": {func(eng *Engine, a string) error {
			if err := eng.SurfaceClose("labs", a, "sh", true); err != nil {
				return err
			}
			return eng.SurfaceClose("labs", a, "agent", true)
		}, `the surface "agent" of labs:`},
		"bay close": {func(eng *Engine, a string) error {
			return eng.BayClose("labs", a, true)
		}, "the bay labs:"},
		"bay close of all": {func(eng *Engine, a string) error {
			_, _, err := eng.BayCloseAll("labs", true, true, false)
			return err
		}, "the bay labs:"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			eng, mock, a, b, warnings := staleFixture(t)
			before, after := duringRecovery(t, eng, mock, a, b, func() {
				if err := c.act(eng, a); err != nil {
					t.Fatal(err)
				}
			})
			if !slices.Equal(before, after) {
				t.Errorf("tmux had %v, and after the close %v", before, after)
			}
			if !strings.Contains(warnings.String(), c.warned) {
				t.Errorf("warnings %q do not name %q", warnings.String(), c.warned)
			}
			if s := surfaceOf(t, eng, a, "agent"); s != nil {
				t.Errorf("a's agent is still recorded: %+v", s)
			}
		})
	}
}

// After such a close, recovery finishes and b's agent is recorded in a pane
// that runs.
func TestClose_DuringUnsavedRecoveryLeavesTheOtherBay(t *testing.T) {
	eng, mock, a, b, _ := staleFixture(t)
	duringRecovery(t, eng, mock, a, b, func() {
		if err := eng.SurfaceClose("labs", a, "agent", false); err != nil {
			t.Fatal(err)
		}
	})
	s := surfaceOf(t, eng, b, "agent")
	if s == nil || s.Tmux == nil {
		t.Fatalf("b's agent after recovery: %+v", s)
	}
	if ok, _ := mock.PaneExists(s.Tmux.PaneID); !ok {
		t.Errorf("b's agent is recorded in %s, which does not run", s.Tmux.PaneID)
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
			if _, err := eng.SurfaceRestore("labs"); err != nil {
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

// tmux was restarted and a session with the dock's name was made by hand. A
// close changes the record and kills nothing in that session, with or
// without an ID on it.
func TestClose_AfterRestartWithoutRecovery(t *testing.T) {
	for name, id := range map[string]string{"no ID": "", "another ID": "by-hand"} {
		t.Run(name, func(t *testing.T) {
			eng, mock, a, _, warnings := staleFixture(t)
			mock.Reset()
			if err := mock.NewSession("labs"); err != nil {
				t.Fatal(err)
			}
			for range 4 {
				if _, err := mock.NewWindow("labs", "mine", "/tmp"); err != nil {
					t.Fatal(err)
				}
			}
			if id != "" {
				_ = mock.SetSessionOption("labs", tmux.SessionIDOption, id)
			}
			before := tmuxState(t, mock, "labs")
			if err := eng.SurfaceClose("labs", a, "sh", false); err != nil {
				t.Fatal(err)
			}
			if err := eng.BayRename("labs", a, "renamed"); err != nil {
				t.Fatal(err)
			}
			if err := eng.BayClose("labs", a, true); err != nil {
				t.Fatal(err)
			}
			if after := tmuxState(t, mock, "labs"); !slices.Equal(before, after) {
				t.Errorf("tmux had %v, and after the closes %v", before, after)
			}
			if !strings.Contains(warnings.String(), `the surface "sh" of labs:`) || !strings.Contains(warnings.String(), "the bay labs:") {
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

// The session is the recorded one when a close reads it, and another one by
// the time the close kills: the tmux command checks again and kills nothing.
func TestClose_SessionChangesBeforeTheKill(t *testing.T) {
	cases := map[string]func(eng *Engine, a string) error{
		"a pane":   func(eng *Engine, a string) error { return eng.SurfaceClose("labs", a, "sh", false) },
		"a window": func(eng *Engine, a string) error { return eng.BayClose("labs", a, true) },
		"a rename": func(eng *Engine, a string) error { return eng.BayRename("labs", a, "renamed") },
		"a split": func(eng *Engine, a string) error {
			err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: a, Type: manifest.SurfaceTypeShell, Name: "more", SplitDir: "h"})
			if err == nil {
				t.Errorf("the split made a pane")
			}
			return nil
		},
	}
	for name, act := range cases {
		t.Run(name, func(t *testing.T) {
			eng, mock, a, _, warnings := staleFixture(t)
			before := tmuxState(t, mock, "labs")
			mock.OnOwned = func(string, tmux.Owner) {
				_ = mock.SetSessionOption("labs", tmux.SessionIDOption, "a-recovery-began")
			}
			if err := act(eng, a); err != nil {
				t.Fatal(err)
			}
			if after := tmuxState(t, mock, "labs"); !slices.Equal(before, after) {
				t.Errorf("tmux had %v, and after %s %v", before, name, after)
			}
			if closes := name == "a pane" || name == "a window"; closes != (warnings.Len() > 0) {
				t.Errorf("warnings: %q", warnings.String())
			}
		})
	}
}

// The last home surface is recorded with the ID that the only window of a
// new session has. Closing it does not kill the session, and the record
// keeps the dock's session ID.
func TestHomeClose_WithIDsOfAnotherSession(t *testing.T) {
	for name, close := range map[string]func(eng *Engine) error{
		"surface close": func(eng *Engine) error { return eng.SurfaceClose("labs", manifest.HomeBayID, "shell", true) },
		"bay close":     func(eng *Engine) error { return eng.BayClose("labs", manifest.HomeBayID, true) },
		"close all": func(eng *Engine) error {
			_, _, err := eng.BayCloseAll("labs", true, true, false)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			eng, _ := testEngine(t)
			mock := eng.Tmux.(*tmux.Mock)
			warnings := &bytes.Buffer{}
			eng.Stderr = warnings
			if err := eng.Home("labs"); err != nil {
				t.Fatal(err)
			}
			m, _ := eng.LoadManifest()
			recorded := m.FindDock("labs")
			home := recorded.FindBayByID(manifest.HomeBayID)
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
			before := tmuxState(t, mock, "labs")
			if would, err := eng.SurfaceCloseWouldDismissDock("labs", manifest.HomeBayID, "shell"); would || err != nil {
				t.Errorf("SurfaceCloseWouldDismissDock: %v, %v", would, err)
			}
			if would, err := eng.BayCloseWouldDismissDock("labs", manifest.HomeBayID); would || err != nil {
				t.Errorf("BayCloseWouldDismissDock: %v, %v", would, err)
			}
			if would, err := eng.BayCloseAllWouldDismissDock("labs"); would || err != nil {
				t.Errorf("BayCloseAllWouldDismissDock: %v, %v", would, err)
			}
			if err := close(eng); err != nil {
				t.Fatal(err)
			}
			if after := tmuxState(t, mock, "labs"); !slices.Equal(before, after) {
				t.Errorf("tmux had %v, and after the close %v", before, after)
			}
			m, _ = eng.LoadManifest()
			if got := m.FindDock("labs").SessionID; got != recorded.SessionID || got == "" {
				t.Errorf("the record's session ID is %q, was %q", got, recorded.SessionID)
			}
			if m.FindDock("labs").FindBayByID(manifest.HomeBayID) != nil {
				t.Errorf("home is still recorded")
			}
			if warnings.Len() == 0 {
				t.Errorf("no warning")
			}
		})
	}
}

// A dock-level surface recorded with the IDs of another session's window is
// removed from the record, and the window stays.
func TestDockSurfaceClose_WithIDsOfAnotherSession(t *testing.T) {
	eng, _ := testEngine(t)
	mock := eng.Tmux.(*tmux.Mock)
	warnings := &bytes.Buffer{}
	eng.Stderr = warnings
	if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"}); err != nil {
		t.Fatal(err)
	}
	if err := eng.DockEditorAdd("labs", "vi", "/tmp"); err != nil {
		t.Fatal(err)
	}
	mock.Reset()
	if err := mock.NewSession("labs"); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		if _, err := mock.NewWindow("labs", "mine", "/tmp"); err != nil {
			t.Fatal(err)
		}
	}
	before := tmuxState(t, mock, "labs")
	if err := eng.DockSurfaceClose("labs", "edit"); err != nil {
		t.Fatal(err)
	}
	if after := tmuxState(t, mock, "labs"); !slices.Equal(before, after) {
		t.Errorf("tmux had %v, and after the close %v", before, after)
	}
	m, _ := eng.LoadManifest()
	if m.FindDock("labs").FindDockSurface("edit") != nil {
		t.Errorf("the editor is still recorded")
	}
	if !strings.Contains(warnings.String(), `the surface "edit" of dock labs`) {
		t.Errorf("warnings: %q", warnings.String())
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
