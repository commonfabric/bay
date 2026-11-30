package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/manifest/manifesttest"
	"github.com/commonfabric/bay/internal/tmux"
)

func askingEngine(t *testing.T) (*engine.Engine, *git.Mock, *manifest.Bay) {
	t.Helper()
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
	return eng, g, bay
}

func TestCloseAsking(t *testing.T) {
	files := func(g *git.Mock, p string) { g.SetDirtyFiles(p, 2) }
	old := func(g *git.Mock, p string) { g.SetLeftBehind(p, []string{"abc1234"}, nil) }
	for name, c := range map[string]struct {
		set    func(g *git.Mock, p string)
		answer string
		names  string // what the question names; "" when nothing is asked
		closes bool
	}{
		"nothing":             {func(*git.Mock, string) {}, "", "", true},
		"files, yes":          {files, "y\n", "2 uncommitted files (file1, file2)", true},
		"files, YES":          {files, "YES\n", "2 uncommitted files", true},
		"files, no":           {files, "n\n", "2 uncommitted files", false},
		"files, enter":        {files, "\n", "2 uncommitted files", false},
		"files, end":          {files, "", "2 uncommitted files", false},
		"files, y and no end": {files, "y", "2 uncommitted files", false},
		"old commit, yes":     {old, "y\n", "1 old commit (abc1234)", true},
		"ignored, yes": {func(g *git.Mock, p string) {
			g.SetIgnoredFiles(p, git.Ignored{Count: 1, Names: []string{".env"}}, nil)
		}, "y\n", "1 ignored file (.env)", true},
		"no log, yes":               {func(g *git.Mock, p string) { g.SetLeftBehind(p, []string{git.NoLog}, nil) }, "y\n", "no full log", true},
		"unpushed, yes":             {func(g *git.Mock, p string) { g.SetUnmerged(p, 2); g.SetUnpushed(p, true) }, "y\n", "2 commits that are nowhere else", true},
		"unpushed, no":              {func(g *git.Mock, p string) { g.SetUnmerged(p, 1); g.SetUnpushed(p, true) }, "n\n", "1 commit that is nowhere else", false},
		"pushed, and an old commit": {func(g *git.Mock, p string) { g.SetUnmerged(p, 3); old(g, p) }, "y\n", "1 old commit", true},
		"cannot be checked":         {func(g *git.Mock, p string) { g.SetLeftBehind(p, nil, os.ErrPermission) }, "y\n", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			eng, g, bay := askingEngine(t)
			c.set(g, bay.Path)
			var out bytes.Buffer
			err := closeAsking(eng, "labs", bay.ID, strings.NewReader(c.answer), &out)
			if closed := len(g.RemovedWorktrees()) == 1; closed != c.closes || (err == nil) != c.closes {
				t.Errorf("closed %v, %v", closed, err)
			}
			if asked := strings.Contains(out.String(), "[y/N]"); asked != (c.names != "") || !strings.Contains(out.String(), c.names) {
				t.Errorf("%q", out.String())
			}
			if strings.Contains(name, "pushed, and") && strings.Contains(out.String(), "nowhere else") {
				t.Errorf("pushed commits are said to be lost: %q", out.String())
			}
		})
	}
}

type slowReader struct{ do func() }

func (s slowReader) Read(p []byte) (int, error) { s.do(); return copy(p, "y\n"), nil }

func TestCloseAskingComparesWhatWasShown(t *testing.T) {
	eng, g, bay := askingEngine(t)
	g.SetDirtyFiles(bay.Path, 1)
	var out bytes.Buffer
	if err := closeAsking(eng, "labs", bay.ID, slowReader{func() { g.SetLogState(bay.Path, "later") }}, &out); err == nil || len(g.RemovedWorktrees()) != 0 {
		t.Errorf("closed after it changed: %v", err)
	}
}

func TestTheFirstPressNamesWhatIsLost(t *testing.T) {
	eng, g, bay := askingEngine(t)
	if text := bayCloseTapMessage(eng, "labs", bay.ID, true); strings.Contains(text, "and lose") {
		t.Error(text)
	}
	g.SetLeftBehind(bay.Path, []string{"abc1234"}, nil)
	g.SetDirtyFiles(bay.Path, 1)
	if text := bayCloseTapMessage(eng, "labs", bay.ID, true); !strings.Contains(text, "1 uncommitted file (file1)") || !strings.Contains(text, "1 old commit (abc1234)") {
		t.Error(text)
	}
	defer func(d time.Duration) { tapProbe = d }(tapProbe)
	tapProbe = 0
	eng.Git = slowLeft{g}
	began := time.Now()
	if text := bayCloseTapMessage(eng, "labs", bay.ID, true); !strings.Contains(text, "in time") || time.Since(began) > time.Second {
		t.Error(text, time.Since(began))
	}
}

type slowLeft struct{ *git.Mock }

func (slowLeft) LeftBehind(string) ([]string, error) { time.Sleep(3 * time.Second); return nil, nil }

func TestBayCloseAsksOnlyAtATerminal(t *testing.T) {
	defer func(f func() bool, in io.Reader) { canAsk, askIn = f, in }(canAsk, askIn)
	for _, terminal := range []bool{false, true} {
		for _, force := range []bool{false, true} {
			eng, g, bay := askingEngine(t)
			g.SetDirtyFiles(bay.Path, 1)
			canAsk = func() bool { return terminal }
			read := 0
			askIn = slowReader{func() { read++ }}
			err := runBayClose(eng, "labs", bay.ID, force, false)
			closed := len(g.RemovedWorktrees()) == 1
			if want := terminal || force; closed != want || (err == nil) != want || (read > 0) != (terminal && !force) {
				t.Errorf("terminal %v, force %v: closed %v, read %d, %v", terminal, force, closed, read, err)
			}
		}
	}
}

func TestCloseShown(t *testing.T) {
	eng, g, bay := askingEngine(t)
	g.SetLeftBehind(bay.Path, []string{"abc1234"}, nil)
	b := docket.BayClose{Ref: "labs/" + bay.ID, Snapshot: "other"}
	if _, err := closeShown(eng, b); err == nil || len(g.RemovedWorktrees()) != 0 {
		t.Error("closed though it is not what was shown", err)
	}
	b.Snapshot = inspectBay(eng, b.Ref).Snapshot
	if _, err := closeShown(eng, b); err != nil || len(g.RemovedWorktrees()) != 1 {
		t.Error(err)
	}
}
