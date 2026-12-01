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

// What another command recorded while recovery ran is kept, unless it was
// recorded for a session that is neither the one before nor recovery's.
func TestRecoverMerge_KeepsNewerIDs(t *testing.T) {
	dock := func(session, pane string) *manifest.Dock {
		surface := func() manifest.Surface {
			return manifest.Surface{ID: 1, Name: "one", Tmux: &manifest.TmuxAttrs{WindowID: "@" + pane, PaneID: "%" + pane}}
		}
		return &manifest.Dock{SessionID: session, Surfaces: []manifest.Surface{surface()},
			Bays: []manifest.Bay{{ID: "b1001", Path: "/x", Surfaces: []manifest.Surface{surface()}}}}
	}
	for name, tc := range map[string]struct{ nowSession, nowPane, wantPane string }{
		"unchanged":                           {"old", "1", "9"},
		"changed in the record's session":     {"old", "5", "5"},
		"changed in recovery's session":       {"new", "5", "5"},
		"changed in another session":          {"third", "5", "9"},
		"another session, same IDs":           {"third", "1", "9"},
		"unchanged IDs, session saved before": {"new", "1", "9"},
	} {
		t.Run(name, func(t *testing.T) {
			src := dock("old", "1")
			read := recordedPanesOf(src)
			src.SessionID = "new"
			invalidateRecordedTmuxAttrs(src)
			for _, s := range []*manifest.Surface{&src.Surfaces[0], &src.Bays[0].Surfaces[0]} {
				s.Tmux.WindowID, s.Tmux.PaneID = "@9", "%9"
			}
			dst := dock(tc.nowSession, tc.nowPane)
			mergeRecoveredDockRuntimeState(dst, src, read, nil)
			want := paneIDs{"@" + tc.wantPane, "%" + tc.wantPane}
			if got := paneIDsOf(&dst.Surfaces[0]); got != want {
				t.Errorf("dock surface has %v, want %v", got, want)
			}
			if got := paneIDsOf(&dst.Bays[0].Surfaces[0]); got != want {
				t.Errorf("bay surface has %v, want %v", got, want)
			}
			if dst.SessionID != "new" {
				t.Errorf("session = %q", dst.SessionID)
			}
		})
	}
}

// editorHook runs a function once, when recovery makes its first window.
type editorHook struct {
	tmux.Interface
	run func()
}

func (h *editorHook) NewWindow(session, name, cwd string) (string, error) {
	if run := h.run; run != nil {
		h.run = nil
		run()
	}
	return h.Interface.NewWindow(session, name, cwd)
}

// An editor opened while recovery runs keeps its record, and gets no second
// window from recovery.
func TestRecover_EditorOpenedMeanwhile(t *testing.T) {
	for name, run := range map[string]func(*Engine) error{
		"all docks": func(e *Engine) error { _, err := e.Recover(); return err },
		"one dock":  func(e *Engine) error { _, err := e.DockRecover("labs"); return err },
	} {
		t.Run(name, func(t *testing.T) {
			eng, _ := testEngine(t)
			mock := eng.Tmux.(*tmux.Mock)
			bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(bay.Path, 0o755); err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			if err := eng.DockEditorAdd("labs", "vi", dir); err != nil {
				t.Fatal(err)
			}
			if err := mock.KillSession("labs"); err != nil {
				t.Fatal(err)
			}
			hook := &editorHook{Interface: mock}
			hook.run = func() {
				if err := eng.DockEditorAdd("labs", "vi", dir); err != nil {
					t.Error(err)
				}
			}
			eng.Tmux = hook
			if err := run(eng); err != nil {
				t.Fatal(err)
			}
			if hook.run != nil {
				t.Fatal("recovery made no window")
			}
			m, err := eng.LoadManifest()
			if err != nil {
				t.Fatal(err)
			}
			editor, found := mock.FindDockEditorWindow("labs")
			if s := m.FindDock("labs").Surfaces; !found || len(s) != 1 || s[0].Tmux.WindowID != editor {
				t.Errorf("surfaces = %+v, want the editor in %s", s, editor)
			}
			windows, err := mock.ListWindows("labs")
			if err != nil {
				t.Fatal(err)
			}
			editors := 0
			for _, w := range windows {
				if v, _ := mock.GetWindowOption(w.ID, "@bay-dock-editor"); v == "1" {
					editors++
				}
			}
			if editors != 1 {
				t.Errorf("%d editor windows, want 1", editors)
			}
		})
	}
}

// An open editor window that the record does not have is recorded, also when
// recovery has nothing else to save.
func TestDockRecover_RecordsTheOpenEditor(t *testing.T) {
	eng, _ := testEngine(t)
	mock := eng.Tmux.(*tmux.Mock)
	if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true}); err != nil {
		t.Fatal(err)
	}
	if err := eng.DockEditorAdd("labs", "vi", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := eng.withManifest(func(m *manifest.Manifest) error {
		a := m.FindDock("labs").Surfaces[0].Tmux
		a.PaneID, a.WindowID = "", ""
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.DockRecover("labs"); err != nil {
		t.Fatal(err)
	}
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	editor, found := mock.FindDockEditorWindow("labs")
	if got := m.FindDock("labs").Surfaces[0].Tmux; !found || got.WindowID != editor || got.PaneID == "" {
		t.Errorf("the record has %+v, want window %s", got, editor)
	}
}

// After a restart, an editor opened during recovery can get the IDs that the
// record had for the one before.
func TestRecover_EditorOpenedWithTheOldIDs(t *testing.T) {
	open := func(recorded paneIDs) (opened, saved paneIDs) {
		eng, _ := testEngine(t)
		mock := eng.Tmux.(*tmux.Mock)
		bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(bay.Path, 0o755); err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		if err := eng.DockEditorAdd("labs", "vi", dir); err != nil {
			t.Fatal(err)
		}
		editor := func() paneIDs {
			m, err := eng.LoadManifest()
			if err != nil {
				t.Fatal(err)
			}
			return paneIDsOf(&m.FindDock("labs").Surfaces[0])
		}
		if err := eng.withManifest(func(m *manifest.Manifest) error {
			a := m.FindDock("labs").Surfaces[0].Tmux
			a.WindowID, a.PaneID = recorded.window, recorded.pane
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := mock.KillSession("labs"); err != nil {
			t.Fatal(err)
		}
		hook := &editorHook{Interface: mock}
		hook.run = func() {
			if err := eng.DockEditorAdd("labs", "vi", dir); err != nil {
				t.Error(err)
			}
			opened = editor()
		}
		eng.Tmux = hook
		if _, err := eng.Recover(); err != nil {
			t.Fatal(err)
		}
		return opened, editor()
	}
	want, _ := open(paneIDs{"@901", "%901"})
	if opened, saved := open(want); opened != want || saved != want {
		t.Errorf("opened with %v, saved %v, want %v", opened, saved, want)
	}
}

// A surface is kept as newer when either ID changed, and loses the
// conversation of the pane it had before.
func TestRecoverMerge_NewerSurface(t *testing.T) {
	for name, now := range map[string]paneIDs{
		"another pane":   {"@1", "%5"},
		"another window": {"@5", "%1"},
	} {
		dock := func(ids paneIDs) *manifest.Dock {
			surface := func() manifest.Surface {
				return manifest.Surface{ID: 1, Name: "one", Session: &manifest.AgentSession{ID: "old"}, Tmux: &manifest.TmuxAttrs{WindowID: ids.window, PaneID: ids.pane}}
			}
			return &manifest.Dock{SessionID: "s", Surfaces: []manifest.Surface{surface()},
				Bays: []manifest.Bay{{ID: "b1001", Path: "/x", Surfaces: []manifest.Surface{surface()}}}}
		}
		src := dock(paneIDs{"@1", "%1"})
		read := recordedPanesOf(src)
		for _, s := range []*manifest.Surface{&src.Surfaces[0], &src.Bays[0].Surfaces[0]} {
			s.Tmux.WindowID, s.Tmux.PaneID = "@9", "%9"
		}
		dst := dock(now)
		mergeRecoveredDockRuntimeState(dst, src, read, nil)
		d, b := &dst.Surfaces[0], &dst.Bays[0].Surfaces[0]
		if paneIDsOf(d) != now || paneIDsOf(b) != now {
			t.Errorf("%s: dock surface has %v, bay surface %v, want %v", name, paneIDsOf(d), paneIDsOf(b), now)
		}
		if b.Session != nil {
			t.Errorf("%s: the conversation of the pane before is kept", name)
		}
	}
}

// Both forms compare with the session that the record had when it was read.
func TestRecover_KeepsBaySurfaceChangedMeanwhile(t *testing.T) {
	for name, run := range map[string]func(*Engine) error{
		"all docks": func(e *Engine) error { _, err := e.Recover(); return err },
		"one dock":  func(e *Engine) error { _, err := e.DockRecover("labs"); return err },
	} {
		t.Run(name, func(t *testing.T) {
			eng, _ := testEngine(t)
			mock := eng.Tmux.(*tmux.Mock)
			bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(bay.Path, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := mock.KillSession("labs"); err != nil {
				t.Fatal(err)
			}
			want := paneIDs{"@777", "%777"}
			hook := &editorHook{Interface: mock}
			hook.run = func() {
				if err := eng.withManifest(func(m *manifest.Manifest) error {
					a := m.FindDock("labs").FindBayByID(bay.ID).Surfaces[0].Tmux
					a.WindowID, a.PaneID = want.window, want.pane
					return nil
				}); err != nil {
					t.Error(err)
				}
			}
			eng.Tmux = hook
			if err := run(eng); err != nil {
				t.Fatal(err)
			}
			m, err := eng.LoadManifest()
			if err != nil {
				t.Fatal(err)
			}
			if got := paneIDsOf(&m.FindDock("labs").FindBayByID(bay.ID).Surfaces[0]); got != want || hook.run != nil {
				t.Errorf("IDs = %v, want %v", got, want)
			}
		})
	}
}
