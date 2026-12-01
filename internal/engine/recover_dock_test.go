package engine

import (
	"os"
	"testing"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/tmux"
)

// After recovery in a new session, no dock-level surface has a pane or window
// ID of the session before, and cleanup keeps the surface.
func TestRecover_DockSurfaceIDs(t *testing.T) {
	for name, tc := range map[string]struct {
		run    func(*Engine) error
		remade bool
	}{
		"all docks": {func(e *Engine) error { _, err := e.Recover(); return err }, false},
		"one dock":  {func(e *Engine) error { _, err := e.DockRecover("labs"); return err }, true},
	} {
		t.Run(name, func(t *testing.T) {
			eng, _ := testEngine(t)
			mock := eng.Tmux.(*tmux.Mock)
			if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true}); err != nil {
				t.Fatal(err)
			}
			if err := eng.DockEditorAdd("labs", "vi", t.TempDir()); err != nil {
				t.Fatal(err)
			}
			editor := func() *manifest.Surface {
				t.Helper()
				m, err := eng.LoadManifest()
				if err != nil {
					t.Fatal(err)
				}
				if s := m.FindDock("labs").Surfaces; len(s) == 1 && s[0].Tmux != nil {
					return &s[0]
				}
				t.Fatalf("dock-level surfaces = %+v, want the editor", m.FindDock("labs").Surfaces)
				return nil
			}
			before := *editor().Tmux
			if err := mock.KillSession("labs"); err != nil {
				t.Fatal(err)
			}
			if err := tc.run(eng); err != nil {
				t.Fatal(err)
			}
			after := *editor().Tmux
			if after.PaneID == before.PaneID || after.WindowID == before.WindowID {
				t.Errorf("IDs were %+v and are %+v", before, after)
			}
			if (after.PaneID != "") != tc.remade || (after.WindowID != "") != tc.remade {
				t.Errorf("IDs = %+v, remade = %v", after, tc.remade)
			}
			if exists, _ := mock.PaneExists(after.PaneID); exists != tc.remade {
				t.Errorf("pane %q exists = %v, want %v", after.PaneID, exists, tc.remade)
			}
			eng.SyncAll()
			if got := *editor().Tmux; got != after {
				t.Errorf("cleanup changed %+v to %+v", after, got)
			}
		})
	}
}

// Outside tmux, a surface with no pane ID is not the current one.
func TestEmptyIDsMatchNothing(t *testing.T) {
	eng, _ := testEngine(t)
	mock := eng.Tmux.(*tmux.Mock)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.withManifest(func(m *manifest.Manifest) error {
		a := m.FindDock("labs").FindBayByID(bay.ID).Surfaces[0].Tmux
		a.PaneID, a.WindowID = "", ""
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(bay.Path)
	mock.SetCurrentPaneID("")
	ctx, err := eng.CurrentContext()
	if err != nil || ctx.BayID != bay.ID || ctx.Surface != "" {
		t.Errorf("context = %+v, %v; want bay %s and no surface", ctx, err, bay.ID)
	}
	if _, id, _, err := eng.ResolveByWindowID(""); err == nil {
		t.Errorf("no window ID found bay %s", id)
	}
}
