package engine

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/commonfabric/bay/internal/tmux"
)

// A conversation ends with its pane, and stays with a pane that is kept.
func TestRecoveryMerge_SessionFollowsThePane(t *testing.T) {
	dock := func(one, two string) *manifest.Dock {
		surface := func(id int, name, pane string) manifest.Surface {
			return manifest.Surface{ID: id, Name: name, Session: &manifest.AgentSession{ID: name}, Tmux: &manifest.TmuxAttrs{PaneID: pane}}
		}
		return &manifest.Dock{Bays: []manifest.Bay{{ID: "b1001", Path: "/x", Surfaces: []manifest.Surface{surface(1, "one", one), surface(2, "two", two)}}}}
	}
	merge := func(dst, src *manifest.Dock, created ...int) []manifest.Surface {
		made := map[*manifest.Surface]bool{}
		for _, i := range created {
			made[&src.Bays[0].Surfaces[i]] = true
		}
		mergeRecoveredDockRuntimeState(dst, src, made)
		return dst.Bays[0].Surfaces
	}
	if s := merge(dock("%1", "%2"), dock("%1", "%9")); s[0].Session == nil || s[1].Session != nil {
		t.Errorf("another pane ID: sessions = %+v, %+v, want the first only", s[0].Session, s[1].Session)
	}
	if s := merge(dock("%1", "%2"), dock("%1", "%2"), 1); s[0].Session == nil || s[1].Session != nil {
		t.Errorf("a new pane with the old ID: sessions = %+v, %+v, want the first only", s[0].Session, s[1].Session)
	}
	// The agent that recovery started reported itself before the merge.
	dst := dock("%1", "%2")
	dst.Bays[0].Surfaces[1].Session = &manifest.AgentSession{ID: "new"}
	if s := merge(dst, dock("%1", "%2"), 1)[1].Session; s == nil || s.ID != "new" {
		t.Errorf("a new conversation was dropped: %+v", s)
	}
}

// Recovery marks every pane it makes, and drops the conversation that ran in
// the one before, whatever the new pane's ID.
func TestRecover_DropsSessionsOfRecreatedPanes(t *testing.T) {
	eng, _ := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: bay.ID, Type: manifest.SurfaceTypeShell, Name: "two", SplitDir: "v"}); err != nil {
		t.Fatal(err)
	}
	surfaces := func() []manifest.Surface {
		m, err := eng.LoadManifest()
		if err != nil {
			t.Fatal(err)
		}
		return m.FindDock("labs").FindBayByID(bay.ID).Surfaces
	}
	record := func() {
		for _, s := range surfaces() {
			if err := eng.RecordSession("labs", bay.ID, s.Name, manifest.AgentSession{ID: s.Name}); err != nil {
				t.Fatal(err)
			}
		}
	}
	record()
	if _, err := eng.Recover(); err != nil {
		t.Fatal(err)
	}
	for _, s := range surfaces() {
		if s.Session == nil {
			t.Errorf("%s: a conversation in a pane that was kept is gone", s.Name)
		}
	}
	if err := eng.Tmux.KillWindow(surfaces()[0].Tmux.WindowID); err != nil {
		t.Fatal(err)
	}
	m, _ := eng.LoadManifest()
	outcome := eng.recoverDockBays(m.FindDock("labs"), m)
	if got := len(outcome.created); got != 2 {
		t.Errorf("%d panes are marked as made, want 2", got)
	}
	if err := eng.mergeRecoveredDockState(m.FindDock("labs"), outcome.created); err != nil {
		t.Fatal(err)
	}
	for _, s := range surfaces() {
		if s.Session != nil {
			t.Errorf("%s kept the conversation of a pane that is gone", s.Name)
		}
	}
	// One pane of a window that is still there.
	record()
	if err := eng.Tmux.KillPane(surfaces()[1].Tmux.PaneID); err != nil {
		t.Fatal(err)
	}
	m, _ = eng.LoadManifest()
	outcome = eng.recoverDockBays(m.FindDock("labs"), m)
	if got := len(outcome.created); got != 1 {
		t.Errorf("%d panes are marked as made, want 1", got)
	}
	if err := eng.mergeRecoveredDockState(m.FindDock("labs"), outcome.created); err != nil {
		t.Fatal(err)
	}
	if s := surfaces(); s[0].Session == nil || s[1].Session != nil {
		t.Errorf("second pane died: sessions = %+v, %+v, want the first only", s[0].Session, s[1].Session)
	}
	// The first pane of a window. The second surface keeps its pane.
	record()
	before := surfaces()
	if err := eng.Tmux.KillPane(before[0].Tmux.PaneID); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Recover(); err != nil {
		t.Fatal(err)
	}
	after := surfaces()
	if after[1].Tmux.PaneID != before[1].Tmux.PaneID || after[0].Tmux.PaneID == before[0].Tmux.PaneID || after[0].Tmux.PaneID == after[1].Tmux.PaneID {
		t.Errorf("panes were %s, %s and are %s, %s", before[0].Tmux.PaneID, before[1].Tmux.PaneID, after[0].Tmux.PaneID, after[1].Tmux.PaneID)
	}
	if after[0].Session != nil || after[1].Session == nil || after[1].Session.ID != after[1].Name {
		t.Errorf("first pane died: sessions = %+v, %+v, want the second only", after[0].Session, after[1].Session)
	}
	if panes, err := eng.Tmux.ListPanes(after[0].Tmux.WindowID); err != nil || len(panes) != 2 {
		t.Errorf("panes = %+v, %v, want 2", panes, err)
	}
}

// Bay marks the pane before it starts an agent in it, and not a shell's.
func TestLaunchMarksThePane(t *testing.T) {
	eng, _ := testEngine(t)
	mock := eng.Tmux.(*tmux.Mock)
	mark := func(pane string) string {
		v, err := mock.GetPaneOption(pane, LaunchedPaneOption)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	started := 0
	eng.Tmux = startWatcher{mock, func(pane string) {
		started++
		if mark(pane) != "1" {
			t.Errorf("%s is not marked when its command starts", pane)
		}
	}}
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []manifest.SurfaceType{manifest.SurfaceTypeAgent, manifest.SurfaceTypeCmd, manifest.SurfaceTypeShell} {
		if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: bay.ID, Type: kind, Agent: "claude", Command: "x", Name: "s-" + string(kind), SplitDir: "v"}); err != nil {
			t.Fatal(err)
		}
	}
	m, _ := eng.LoadManifest()
	shell := m.FindDock("labs").FindBayByID(bay.ID).FindSurface("s-" + string(manifest.SurfaceTypeShell))
	if started != 3 || mark(shell.Tmux.PaneID) != "" {
		t.Errorf("%d commands started, want 3; the shell's mark is %q", started, mark(shell.Tmux.PaneID))
	}
}

// startWatcher runs a check before each command that is started in a pane.
type startWatcher struct {
	tmux.Interface
	check func(pane string)
}

func (w startWatcher) RespawnPane(pane, cwd, command string) error {
	w.check(pane)
	return w.Interface.RespawnPane(pane, cwd, command)
}

func (w startWatcher) SendKeys(pane, keys string) error {
	w.check(pane)
	return w.Interface.SendKeys(pane, keys)
}

// When recovery starts an agent, the manifest has the agent's pane and the
// session, and no pane ID of the session before. Cleanup at that moment
// removes nothing.
func TestRecover_SavesPanesBeforeStarting(t *testing.T) {
	recovers := map[string]func(*Engine) error{
		"all docks": func(e *Engine) error { _, err := e.Recover(); return err },
		"one dock":  func(e *Engine) error { _, err := e.DockRecover("labs"); return err },
	}
	for name, run := range recovers {
		t.Run(name, func(t *testing.T) {
			eng, _ := testEngine(t)
			mock := eng.Tmux.(*tmux.Mock)
			var ids []string
			for range 3 {
				bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"})
				if err != nil {
					t.Fatal(err)
				}
				if err := os.MkdirAll(bay.Path, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: bay.ID, Type: manifest.SurfaceTypeAgent, Agent: "claude", Name: "two", SplitDir: "v"}); err != nil {
					t.Fatal(err)
				}
				ids = append(ids, bay.ID)
			}
			old := map[string]bool{}
			if err := eng.withManifest(func(m *manifest.Manifest) error {
				for _, id := range ids {
					b := m.FindDock("labs").FindBayByID(id)
					for i := range b.Surfaces {
						b.Surfaces[i].Tmux.PaneID = "%old" + id + b.Surfaces[i].Name
						old[b.Surfaces[i].Tmux.PaneID] = true
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if err := mock.KillSession("labs"); err != nil {
				t.Fatal(err)
			}
			started := 0
			eng.Tmux = startWatcher{mock, func(pane string) {
				started++
				eng.SyncAll()
				m, err := eng.LoadManifest()
				if err != nil {
					t.Fatal(err)
				}
				d := m.FindDock("labs")
				if marker, _ := mock.GetSessionOption("labs", sessionIDOption); marker == "" || d.SessionID != marker {
					t.Errorf("session ID %q, the session has %q", d.SessionID, marker)
				}
				found := false
				for _, id := range ids {
					b := d.FindBayByID(id)
					if b == nil || len(b.Surfaces) != 2 {
						t.Fatalf("%s: cleanup changed the bay: %+v", id, b)
					}
					for _, s := range b.Surfaces {
						found = found || s.Tmux.PaneID == pane
						if old[s.Tmux.PaneID] {
							t.Errorf("%s still has pane %s of the session before", id, s.Tmux.PaneID)
						}
					}
				}
				if !found {
					t.Errorf("%s is not saved when its agent starts", pane)
				}
				// As the agent's hook does.
				for _, id := range ids {
					for _, s := range d.FindBayByID(id).Surfaces {
						if s.Tmux.PaneID == pane {
							if err := eng.RecordSession("labs", id, s.Name, manifest.AgentSession{ID: pane}); err != nil {
								t.Error(err)
							}
						}
					}
				}
			}}
			if err := run(eng); err != nil {
				t.Fatal(err)
			}
			if started != 6 {
				t.Errorf("%d agents started, want 6", started)
			}
			m, _ := eng.LoadManifest()
			for _, id := range ids {
				for _, s := range m.FindDock("labs").FindBayByID(id).Surfaces {
					if s.Session == nil || s.Session.ID != s.Tmux.PaneID {
						t.Errorf("%s %s: session = %+v, pane %s", id, s.Name, s.Session, s.Tmux.PaneID)
					}
				}
			}
		})
	}
}

// Surfaces whose panes are not in the window take the panes that are there,
// in order.
func TestRecover_TakesPanesInOrder(t *testing.T) {
	eng, _ := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: bay.ID, Type: manifest.SurfaceTypeShell, Name: "two", SplitDir: "v"}); err != nil {
		t.Fatal(err)
	}
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	surfaces := m.FindDock("labs").FindBayByID(bay.ID).Surfaces
	one, two := surfaces[0].Tmux.PaneID, surfaces[1].Tmux.PaneID
	surfaces[0].Tmux.PaneID, surfaces[1].Tmux.PaneID = "%x", "%y"
	outcome := eng.recoverDockBays(m.FindDock("labs"), m)
	if surfaces[0].Tmux.PaneID != one || surfaces[1].Tmux.PaneID != two || len(outcome.created) != 0 || !outcome.changed {
		t.Errorf("panes %s, %s, want %s, %s; %d made", surfaces[0].Tmux.PaneID, surfaces[1].Tmux.PaneID, one, two, len(outcome.created))
	}
}

// What is shown says whether the conversation's process is running, and the
// archive holds only ended ones.
func TestSessionEnded(t *testing.T) {
	eng, _ := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.RecordSession("labs", bay.ID, "shell", manifest.AgentSession{ID: "x", PID: 500, Start: 1000}); err != nil {
		t.Fatal(err)
	}
	running := []occupant.Process{{PID: 500, Start: time.Unix(1000, 0)}}
	for name, tc := range map[string]struct {
		procs []occupant.Process
		err   error
		want  bool
	}{
		"running":           {running, nil, false},
		"a second earlier":  {[]occupant.Process{{PID: 500, Start: time.Unix(999, 0)}}, nil, false},
		"a second later":    {[]occupant.Process{{PID: 500, Start: time.Unix(1001, 0)}}, nil, false},
		"two seconds later": {[]occupant.Process{{PID: 500, Start: time.Unix(1002, 0)}}, nil, true},
		"2 seconds earlier": {[]occupant.Process{{PID: 500, Start: time.Unix(998, 0)}}, nil, true},
		"gone":              {nil, nil, true},
		"another process":   {[]occupant.Process{{PID: 500, Start: time.Unix(2000, 0)}}, nil, true},
		"cannot be checked": {nil, errors.New("ps"), false},
	} {
		eng.processes = func() ([]occupant.Process, error) { return tc.procs, tc.err }
		info, err := eng.BayInfoByName("labs", bay.ID)
		if err != nil || info.Surfaces[0].Session == nil || info.Surfaces[0].Session.Ended != tc.want {
			t.Errorf("%s: show: %v, %+v", name, err, info)
		}
		docks, err := eng.List()
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range docks {
			for _, b := range d.Bays {
				if b.ID == bay.ID && (b.Surfaces[0].Session == nil || b.Surfaces[0].Session.Ended != tc.want) {
					t.Errorf("%s: tree: %+v", name, b.Surfaces[0].Session)
				}
			}
		}
	}
	m, _ := eng.LoadManifest()
	if s := m.FindDock("labs").FindBayByID(bay.ID).Surfaces[0].Session; s == nil || s.Ended {
		t.Errorf("manifest: %+v", s)
	}
	eng.processes = func() ([]occupant.Process, error) { return running, nil }
	if err := eng.BayClose("labs", bay.ID, true); err != nil {
		t.Fatal(err)
	}
	archive, err := manifest.LoadArchive(eng.archivePath)
	if err != nil {
		t.Fatal(err)
	}
	if s := archive.FindDock("labs").FindBayByID(bay.ID).Surfaces[0].Session; s == nil || s.ID != "x" || !s.Ended {
		t.Errorf("archive: %+v", s)
	}
}
