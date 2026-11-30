package cli

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/manifest/manifesttest"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/commonfabric/bay/internal/tmux"
)

// finishSystem has one process: what runs in the bay's pane.
type finishSystem struct {
	occupant.RealSystem
	home string
	proc occupant.Process
}

func (s *finishSystem) Processes() ([]occupant.Process, error) {
	return []occupant.Process{s.proc}, nil
}
func (s *finishSystem) HomeDir() (string, error) { return s.home, nil }

// The bay was given to another item before x was pressed, and the list
// still shows it under the closed one.
func TestFinisherComparesTheRowWithWhatTheBayNames(t *testing.T) {
	for named, closes := range map[string]bool{"old": true, "was-old": true, "job": false} {
		t.Run(named, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("DOCKET_STATE", filepath.Join(dir, "docket"))
			for name, text := range map[string]string{
				"old": `{"name":"old","status":"closed","aliases":["was-old"]}`,
				"job": `{"name":"job","status":"open"}`,
			} {
				p := filepath.Join(dir, "docket", "items", name, "item.json")
				_ = os.MkdirAll(filepath.Dir(p), 0o755)
				_ = os.WriteFile(p, []byte(text), 0o644)
			}
			repo := filepath.Join(dir, "labs")
			_ = os.MkdirAll(filepath.Join(repo, ".git"), 0o755)
			mp := filepath.Join(dir, "manifest.json")
			manifesttest.Save(mp, &manifest.Manifest{Version: manifest.CurrentVersion,
				Docks: []manifest.Dock{{Name: "labs", Path: repo, Bays: []manifest.Bay{}}}})
			g, tm := git.NewMock(), tmux.NewMock()
			g.SetGlobalIgnored(true)
			cfg := &config.Config{Agents: map[string]config.AgentConfig{}, Docks: map[string]config.DockConfig{}}
			eng := engine.New(cfg, filepath.Join(dir, "c.toml"), mp, filepath.Join(dir, "a.json"), tm, g)
			bay, err := eng.BayNew(engine.BayNewOptions{Dock: "labs", Shell: true, Item: named})
			if err != nil {
				t.Fatal(err)
			}
			_ = os.MkdirAll(bay.Path, 0o755)
			bay, _ = eng.BayShow("labs", bay.ID)
			pid, _ := tm.GetPanePID(bay.Surfaces[0].Tmux.PaneID)
			sys := &finishSystem{home: dir, proc: occupant.Process{PID: pid, PPID: 1, Comm: "-zsh"}}
			g.SetDirtyFiles(bay.Path, 1)
			g.SetDirty(bay.Path, true)
			shown := inspectBay(eng, "labs/"+bay.ID)
			_, err = finishWith(docket.Finish{Item: "old", Bays: []docket.FinishBay{shown}}, finisher(eng, sys, stillClosed))
			if removed := len(g.RemovedWorktrees()) == 1; removed != closes || (err == nil) != closes {
				t.Errorf("removed %v, %v", removed, err)
			}
		})
	}
}

func TestFinisher(t *testing.T) {
	type world struct {
		eng    *engine.Engine
		git    *git.Mock
		tmux   *tmux.Mock
		sys    *finishSystem
		bay    *manifest.Bay
		closed bool
		agreed string // what the person was shown to run there
		mp     string
	}
	edit := func(w *world, do func(*manifest.Bay)) {
		_ = manifest.LockedUpdate(w.mp, func(m *manifest.Manifest) error {
			do(m.FindDock("labs").FindBayByID(w.bay.ID))
			return nil
		})
	}
	files := func(w *world) { w.git.SetDirtyFiles(w.bay.Path, 2); w.git.SetDirty(w.bay.Path, true) }
	commits := func(w *world) { w.git.SetUnmerged(w.bay.Path, 1); w.git.SetUnpushed(w.bay.Path, true) }
	none := func(*world) {}
	for name, c := range map[string]struct {
		holds, later func(w *world)
		closes       bool
		force        string // how the worktree's removal is asked for
	}{
		"clean":   {none, none, true, "false"},
		"files":   {files, none, true, "true"},
		"commits": {commits, none, true, "false"},
		"ignored": {func(w *world) {
			w.git.SetIgnoredFiles(w.bay.Path, git.Ignored{Count: 1, Names: []string{".env"}, Hash: "x"}, nil)
		}, none, true, "false"},
		"other ignored content": {func(w *world) {
			w.git.SetIgnoredFiles(w.bay.Path, git.Ignored{Count: 1, Names: []string{".env"}, Hash: "x"}, nil)
		}, func(w *world) {
			w.git.SetIgnoredFiles(w.bay.Path, git.Ignored{Count: 1, Names: []string{".env"}, Hash: "y"}, nil)
		}, false, ""},
		"other content":        {files, func(w *world) { w.git.SetHead(w.bay.Path, "other") }, false, ""},
		"commits, then a file": {commits, func(w *world) { w.git.SetHead(w.bay.Path, "other"); files(w) }, false, ""},
		"unlanded since":       {none, func(w *world) { w.git.SetUnpushed(w.bay.Path, true) }, false, ""},
		"what HEAD left":       {func(w *world) { w.git.SetLeftBehind(w.bay.Path, []string{"abc"}, nil) }, none, true, "false"},
		"more that HEAD left": {func(w *world) { w.git.SetLeftBehind(w.bay.Path, []string{"abc"}, nil) },
			func(w *world) { w.git.SetLeftBehind(w.bay.Path, []string{"abc", "def"}, nil) }, false, ""},
		"reopened":          {files, func(w *world) { w.closed = false }, false, ""},
		"another item":      {files, func(w *world) { edit(w, func(b *manifest.Bay) { b.Item = "other" }) }, false, ""},
		"another bay":       {files, func(w *world) { edit(w, func(b *manifest.Bay) { b.Path += "-2" }) }, false, ""},
		"a program since":   {files, func(w *world) { w.sys.proc.Comm = "vim" }, false, ""},
		"its program":       {func(w *world) { files(w); w.sys.proc.Comm = "vim" }, none, true, "true"},
		"its program ended": {func(w *world) { files(w); w.sys.proc.Comm = "vim" }, func(w *world) { w.sys.proc.Comm = "-zsh" }, true, "true"},
		"being closed":      {files, func(w *world) { edit(w, func(b *manifest.Bay) { b.ClosingSince = 1 << 40 }) }, false, ""},
		"a window that is not its own": {func(w *world) {
			_ = w.tmux.NewSession("_docket")
			win, _ := w.tmux.NewWindow("_docket", "view", "/elsewhere")
			panes, _ := w.tmux.ListPanes(win)
			edit(w, func(b *manifest.Bay) { b.Surfaces[0].Tmux.WindowID, b.Surfaces[0].Tmux.PaneID = win, panes[0].ID })
			w.bay.Surfaces[0].Tmux.WindowID = win
		}, none, false, ""},
		"a window that is not its own, agreed to": {func(w *world) {
			_ = w.tmux.NewSession("_docket")
			win, _ := w.tmux.NewWindow("_docket", "view", "/elsewhere")
			panes, _ := w.tmux.ListPanes(win)
			edit(w, func(b *manifest.Bay) { b.Surfaces[0].Tmux.WindowID, b.Surfaces[0].Tmux.PaneID = win, panes[0].ID })
			w.bay.Surfaces[0].Tmux.WindowID = win
			w.agreed = "session unknown"
		}, none, false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			repo := filepath.Join(dir, "labs")
			if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
			w := &world{closed: true, git: git.NewMock(), tmux: tmux.NewMock(), mp: filepath.Join(dir, "manifest.json")}
			manifesttest.Save(w.mp, &manifest.Manifest{Version: manifest.CurrentVersion,
				Docks: []manifest.Dock{{Name: "labs", Path: repo, Bays: []manifest.Bay{}}}})
			w.git.SetGlobalIgnored(true)
			cfg := &config.Config{Agents: map[string]config.AgentConfig{}, Docks: map[string]config.DockConfig{}}
			w.eng = engine.New(cfg, filepath.Join(dir, "c.toml"), w.mp, filepath.Join(dir, "a.json"), w.tmux, w.git)
			bay, err := w.eng.BayNew(engine.BayNewOptions{Dock: "labs", Shell: true, Item: "job"})
			if err != nil {
				t.Fatal(err)
			}
			_ = os.MkdirAll(bay.Path, 0o755)
			w.bay, _ = w.eng.BayShow("labs", bay.ID)
			pid, _ := w.tmux.GetPanePID(w.bay.Surfaces[0].Tmux.PaneID)
			w.sys = &finishSystem{home: dir, proc: occupant.Process{PID: pid, PPID: 1, Comm: "-zsh"}}
			c.holds(w)
			ref := "labs/" + bay.ID
			shown := inspectBay(w.eng, ref)
			if w.sys.proc.Comm == "vim" {
				shown.Session = "running vim"
			}
			if w.agreed != "" {
				shown.Session = w.agreed
			}
			c.later(w)
			_, err = finishWith(docket.Finish{Item: "job", Bays: []docket.FinishBay{shown}},
				finisher(w.eng, w.sys, func(row, named string) error {
					if !w.closed || row != named {
						return errors.New("no")
					}
					return nil
				}))
			removed := w.git.RemovedWorktrees()
			if (err == nil) != c.closes || (len(removed) == 1) != c.closes {
				t.Fatalf("error %v, removed %v", err, removed)
			}
			if c.closes && removed[0].Args[len(removed[0].Args)-1] != c.force {
				t.Errorf("removed with %v, want force %s", removed[0].Args, c.force)
			}
			if there, _ := w.tmux.WindowExists(w.bay.Surfaces[0].Tmux.WindowID); there == c.closes {
				t.Errorf("window there: %v", there)
			}
		})
	}
}

// x then y on a bay's own row: a change since the question stops the close.
func TestSameContent(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(dir, "labs")
	_ = os.MkdirAll(filepath.Join(repo, ".git"), 0o755)
	mp := filepath.Join(dir, "manifest.json")
	manifesttest.Save(mp, &manifest.Manifest{Version: manifest.CurrentVersion,
		Docks: []manifest.Dock{{Name: "labs", Path: repo, Bays: []manifest.Bay{}}}})
	g := git.NewMock()
	g.SetGlobalIgnored(true)
	cfg := &config.Config{Agents: map[string]config.AgentConfig{}, Docks: map[string]config.DockConfig{}}
	eng := engine.New(cfg, filepath.Join(dir, "c.toml"), mp, filepath.Join(dir, "a.json"), tmux.NewMock(), g)
	bay, err := eng.BayNew(engine.BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(bay.Path, 0o755)
	b := docket.BayClose{Ref: "labs/" + bay.ID, Snapshot: inspectBay(eng, "labs/"+bay.ID).Snapshot}
	if err := sameContent(eng, b); err != nil {
		t.Error(err)
	}
	g.SetLogState(bay.Path, "another")
	if err := sameContent(eng, b); err == nil {
		t.Error("a changed log is taken for the same")
	}
	b.Ref = "labs/none"
	if err := sameContent(eng, b); err == nil {
		t.Error("a bay that is gone is taken for the same")
	}
}
