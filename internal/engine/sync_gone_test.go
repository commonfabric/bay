package engine

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/panes"
	"github.com/commonfabric/bay/internal/tmux"
)

// hookGit runs a function during cleanup's git checks.
type hookGit struct {
	git.Interface
	onBranch func()
}

func (g *hookGit) CurrentBranch(path string) (string, error) {
	g.onBranch()
	return g.Interface.CurrentBranch(path)
}

func syncTestBay(t *testing.T) (*Engine, *tmux.Mock, manifest.Bay) {
	t.Helper()
	eng, _ := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatalf("BayNew: %v", err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	return eng, mockOf(eng), *bay
}

func requireUntouched(t *testing.T, eng *Engine) {
	t.Helper()
	bay, err := eng.BayShow("labs", "b1001")
	if err != nil {
		t.Fatalf("the bay was removed: %v", err)
	}
	if len(bay.Surfaces) != 1 || bay.PendingCloseAt != 0 {
		t.Errorf("surfaces = %d, pending close = %d; want 1 and 0", len(bay.Surfaces), bay.PendingCloseAt)
	}
}

func TestSyncAll_KeepsSurfacesWhenSessionEndsDuringGitChecks(t *testing.T) {
	defer withZeroGrace()()
	eng, mock, _ := syncTestBay(t)
	ran := false
	eng.Git = &hookGit{eng.Git, func() { ran = true; mock.KillSession("labs") }}

	eng.SyncAll()

	if !ran {
		t.Fatal("the session was not ended during the git checks")
	}
	eng.SyncAll()
	requireUntouched(t, eng)
}

func TestSyncAll_KeepsSurfacesWhenAnotherServerAnswersAfterGitChecks(t *testing.T) {
	for _, marker := range []string{"", "another"} {
		t.Run("marker="+marker, func(t *testing.T) {
			defer withZeroGrace()()
			eng, mock, _ := syncTestBay(t)
			eng.Git = &hookGit{eng.Git, func() {
				mock.KillSession("labs")
				mock.NewSession("labs")
				if marker != "" {
					mock.SetSessionOption("labs", panes.GroupIDMarker, marker)
				}
			}}
			eng.SyncAll()
			requireUntouched(t, eng)
		})
	}
}

func TestSyncAll_KeepsSurfacesWhenTmuxDoesNotAnswer(t *testing.T) {
	defer withZeroGrace()()
	eng, mock, bay := syncTestBay(t)
	mock.KillWindow(bay.Surfaces[0].Tmux.WindowID)
	mock.PaneSnapshotErr = errors.New("no server running")
	eng.SyncAll()
	requireUntouched(t, eng)
}

// A surface that gets another pane, or a dock that gets another session,
// after the snapshot was read is not the one the snapshot was about.
func TestSyncAll_KeepsSurfacesChangedAfterTheSnapshot(t *testing.T) {
	cases := map[string]func(*manifest.Dock, *manifest.Surface){
		"new pane":    func(d *manifest.Dock, s *manifest.Surface) { s.Tmux.PaneID = "%77" },
		"no pane":     func(d *manifest.Dock, s *manifest.Surface) { s.Tmux.PaneID = "" },
		"new session": func(d *manifest.Dock, s *manifest.Surface) { d.SessionID = "another" },
		"no session":  func(d *manifest.Dock, s *manifest.Surface) { d.SessionID = "" },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			defer withZeroGrace()()
			eng, mock, bay := syncTestBay(t)
			mock.KillWindow(bay.Surfaces[0].Tmux.WindowID)
			mock.OnPaneSnapshot = func() {
				if err := eng.withManifest(func(m *manifest.Manifest) error {
					d := m.FindDock("labs")
					change(d, &d.FindBayByID("b1001").Surfaces[0])
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			eng.SyncAll()
			requireUntouched(t, eng)
		})
	}
}

// A surface made after cleanup loaded the manifest is kept whether or not
// its pane was there when the snapshot was read.
func TestSyncAll_KeepsSurfaceMadeAfterTheSnapshot(t *testing.T) {
	eng, mock, _ := syncTestBay(t)
	mock.OnPaneSnapshot = func() {
		mock.OnPaneSnapshot = nil
		if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: "b1001", Type: manifest.SurfaceTypeShell, Name: "late"}); err != nil {
			t.Fatal(err)
		}
	}
	eng.SyncAll()
	bay, err := eng.BayShow("labs", "b1001")
	if err != nil || len(bay.Surfaces) != 2 {
		t.Fatalf("bay = %+v, err = %v; want both surfaces", bay, err)
	}
}

func TestSyncAll_DockSurfaceRemovedOnlyWhenItsPaneIsKnownGone(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(*tmux.Mock)
		want  int
	}{
		"pane gone":     {func(*tmux.Mock) {}, 0},
		"tmux silent":   {func(m *tmux.Mock) { m.PaneSnapshotErr = errors.New("lost server") }, 1},
		"other session": {func(m *tmux.Mock) { m.SetSessionOption("labs", panes.GroupIDMarker, "another") }, 1},
	} {
		t.Run(name, func(t *testing.T) {
			eng, mock, _ := syncTestBay(t)
			if err := eng.withManifest(func(m *manifest.Manifest) error {
				d := m.FindDock("labs")
				d.Surfaces = append(d.Surfaces, manifest.Surface{ID: 1, Name: "edit", Tmux: &manifest.TmuxAttrs{WindowID: "@88", PaneID: "%88"}})
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			tc.setup(mock)
			eng.SyncAll()
			m, err := eng.LoadManifest()
			if err != nil {
				t.Fatal(err)
			}
			if got := len(m.FindDock("labs").Surfaces); got != tc.want {
				t.Errorf("dock surfaces = %d, want %d", got, tc.want)
			}
		})
	}
}

// Only the surfaces whose panes are gone are removed, from every bay and from
// the dock, and each removed bay surface is reported once.
func TestSyncAll_RemovesOnlySurfacesWithGonePanes(t *testing.T) {
	eng, _, first := syncTestBay(t)
	second, err := eng.BayNew(BayNewOptions{Dock: "labs"})
	if err != nil {
		t.Fatal(err)
	}
	livePane := first.Surfaces[0].Tmux.PaneID
	surface := func(id int, name, pane string) manifest.Surface {
		return manifest.Surface{ID: id, Name: name, Type: manifest.SurfaceTypeShell, Backend: manifest.SurfaceBackendTmux, Tmux: &manifest.TmuxAttrs{PaneID: pane, LayoutGroup: id}}
	}
	if err := eng.withManifest(func(m *manifest.Manifest) error {
		d := m.FindDock("labs")
		d.Surfaces = []manifest.Surface{surface(1, "gone", "%901"), surface(2, "live", livePane), surface(3, "none", "")}
		home := manifest.Bay{ID: manifest.HomeBayID, Name: manifest.HomeBayID, Type: manifest.BayTypeHome, Path: d.Path, Surfaces: []manifest.Surface{surface(1, "shell", "%902")}}
		others := slices.DeleteFunc(d.Bays, func(b manifest.Bay) bool { return b.ID == manifest.HomeBayID })
		d.Bays = append([]manifest.Bay{home}, others...)
		b := d.FindBayByID(first.ID)
		b.Surfaces = []manifest.Surface{surface(1, "gone", "%903"), surface(2, "none", "")}
		d.FindBayByID(second.ID).Surfaces = []manifest.Surface{surface(1, "gone", "%904"), surface(2, "live", livePane)}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	closed := eng.SyncAll()

	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	d := m.FindDock("labs")
	names := func(surfaces []manifest.Surface) (out []string) {
		for _, s := range surfaces {
			out = append(out, s.Name)
		}
		return out
	}
	if got := names(d.Surfaces); !slices.Equal(got, []string{"live", "none"}) {
		t.Errorf("dock surfaces = %v", got)
	}
	if d.FindBayByID(manifest.HomeBayID) != nil {
		t.Error("the empty home bay was kept")
	}
	if got := names(d.FindBayByID(first.ID).Surfaces); !slices.Equal(got, []string{"none"}) {
		t.Errorf("first bay = %v", got)
	}
	if got := names(d.FindBayByID(second.ID).Surfaces); !slices.Equal(got, []string{"live"}) {
		t.Errorf("second bay = %v", got)
	}
	// Removing the home bay drops its entry from the queue.
	if len(closed) != 3 || len(d.ClosedEntries) != 2 {
		t.Errorf("%d closed surfaces reported and %d queued, want 3 and 2", len(closed), len(d.ClosedEntries))
	}
}

// A dock-level surface is kept, too, when the dock gets another session after
// the panes were read.
func TestSyncAll_KeepsDockSurfaceWhenSessionChangesAfterTheSnapshot(t *testing.T) {
	for _, session := range []string{"another", ""} {
		eng, mock, _ := syncTestBay(t)
		if err := eng.withManifest(func(m *manifest.Manifest) error {
			d := m.FindDock("labs")
			d.Surfaces = []manifest.Surface{{ID: 1, Name: "edit", Tmux: &manifest.TmuxAttrs{WindowID: "@88", PaneID: "%88"}}}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		mock.OnPaneSnapshot = func() {
			if err := eng.withManifest(func(m *manifest.Manifest) error {
				m.FindDock("labs").SessionID = session
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}
		eng.SyncAll()
		m, err := eng.LoadManifest()
		if err != nil {
			t.Fatal(err)
		}
		if got := len(m.FindDock("labs").Surfaces); got != 1 {
			t.Errorf("session %q: %d dock surfaces, want 1", session, got)
		}
	}
}

// A marked bay is closed by the same loss checks whether or not tmux answers.
func TestSyncAll_MarkedBayIsCheckedForLoss(t *testing.T) {
	for name, silence := range map[string]func(*tmux.Mock){
		"tmux answers":     func(*tmux.Mock) {},
		"tmux silent":      func(m *tmux.Mock) { m.PaneSnapshotErr = errors.New("no server running") },
		"session gone":     func(m *tmux.Mock) { m.KillSession("labs") },
		"session replaced": func(m *tmux.Mock) { m.SetSessionOption("labs", panes.GroupIDMarker, "another") },
	} {
		for state, tc := range map[string]struct {
			set  func(*git.Mock, string)
			kept bool
		}{
			"clean":    {func(*git.Mock, string) {}, false},
			"dirty":    {func(g *git.Mock, path string) { g.SetDirty(path, true) }, true},
			"unpushed": {func(g *git.Mock, path string) { g.SetUnpushed(path, true) }, true},
		} {
			t.Run(name+", "+state, func(t *testing.T) {
				eng, mock, bay := syncTestBay(t)
				if err := eng.withManifest(func(m *manifest.Manifest) error {
					b := m.FindDock("labs").FindBayByID(bay.ID)
					b.Surfaces, b.PendingCloseAt = nil, 1
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				tc.set(eng.Git.(*git.Mock), bay.Path)
				silence(mock)
				eng.SyncAll()
				m, err := eng.LoadManifest()
				if err != nil {
					t.Fatal(err)
				}
				if got := m.FindDock("labs").FindBayByID(bay.ID); (got != nil) != tc.kept {
					t.Errorf("kept = %v, want %v", got != nil, tc.kept)
				}
			})
		}
	}
}

// One session that cannot be told keeps its own records only, and is named.
func TestSyncAll_UnclearSession(t *testing.T) {
	eng, mock, bay := syncTestBay(t)
	mock.KillWindow(bay.Surfaces[0].Tmux.WindowID)
	for _, session := range []string{"elsewhere", "labs"} {
		mock.PaneSnapshotUnclear = map[string]string{session: "why"}
		if session == "elsewhere" {
			if problem := eng.FindCleanupProblem(mustLoad(t, eng)); problem != "" {
				t.Errorf("a session that is no dock's: %q", problem)
			}
			continue
		}
		eng.SyncAll()
		requireUntouched(t, eng)
		if !strings.Contains(eng.CleanupProblem, "labs") || !strings.Contains(eng.CleanupProblem, "why") {
			t.Errorf("problem = %q", eng.CleanupProblem)
		}
	}
	mock.PaneSnapshotUnclear = map[string]string{"elsewhere": "why"}
	eng.SyncAll()
	if got, err := eng.BayShow("labs", bay.ID); err != nil || len(got.Surfaces) != 0 || eng.CleanupProblem != "" {
		t.Errorf("bay = %+v, %v, problem %q; want no surfaces and no problem", got, err, eng.CleanupProblem)
	}
}

func mustLoad(t *testing.T, eng *Engine) *manifest.Manifest {
	t.Helper()
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// An unreadable pane list is a problem, unless there is nothing to read.
func TestFindCleanupProblem_Error(t *testing.T) {
	eng, mock, _ := syncTestBay(t)
	mock.PaneSnapshotErr = errors.New("cut short")
	if got := eng.FindCleanupProblem(mustLoad(t, eng)); !strings.Contains(got, "cut short") {
		t.Errorf("problem = %q", got)
	}
	mock.KillSession("labs")
	if got := eng.FindCleanupProblem(mustLoad(t, eng)); got != "" {
		t.Errorf("with no session: %q", got)
	}
}

// keepsMarkers is a tmux whose snapshot gives an unclear session its marker.
type keepsMarkers struct{ *tmux.Mock }

func (k keepsMarkers) PaneSnapshot() (*tmux.PaneSnapshot, error) {
	snap, err := k.Mock.PaneSnapshot()
	if err == nil {
		for session := range snap.Unclear {
			marker, _ := k.GetSessionOption(session, panes.GroupIDMarker)
			snap.Markers[session] = marker
		}
	}
	return snap, err
}

// An unclear session's records stay whatever its marker reads.
func TestSyncAll_UnclearSessionWithMarker(t *testing.T) {
	eng, mock, bay := syncTestBay(t)
	mock.KillWindow(bay.Surfaces[0].Tmux.WindowID)
	mock.PaneSnapshotUnclear = map[string]string{"labs": "why"}
	eng.Panes = panes.Tmux(keepsMarkers{mock})
	eng.SyncAll()
	requireUntouched(t, eng)
}
