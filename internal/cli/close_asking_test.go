package cli

import (
	"bytes"
	"errors"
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
		"unpushed, yes":             {func(g *git.Mock, p string) { g.SetUnmerged(p, 2); g.SetUnpushed(p, true) }, "y\n", "2 commits that nothing else has", true},
		"unpushed, no":              {func(g *git.Mock, p string) { g.SetUnmerged(p, 1); g.SetUnpushed(p, true) }, "n\n", "1 commit that nothing else has", false},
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
			if strings.Contains(name, "pushed, and") && strings.Contains(out.String(), "nothing else has") {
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
	if text := bayCloseTapMessage(eng, "labs", bay.ID, true); !strings.HasPrefix(text, "NOT CHECKED in time") || time.Since(began) > time.Second {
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

// Everything that would be lost is named, whatever is found first.
func TestEveryQuestionNamesEverything(t *testing.T) {
	eng, g, bay := askingEngine(t)
	g.SetDirtyFiles(bay.Path, 1)
	g.SetUnmerged(bay.Path, 2)
	g.SetHeld(bay.Path, false, nil)
	g.SetDoing(bay.Path, "rebase")
	g.SetIgnoredFiles(bay.Path, git.Ignored{Count: 1, Names: []string{".env"}}, nil)
	g.SetLeftBehind(bay.Path, []string{"abc1234", git.NoLog}, nil)
	ref := "labs/" + bay.ID
	var out bytes.Buffer
	_ = closeAsking(eng, "labs", bay.ID, strings.NewReader("n\n"), &out)
	view, _ := docket.Loss(ref, inspectBay(eng, ref).Found)
	for what, text := range map[string]string{"bay close": out.String(), "the first press": bayCloseTapMessage(eng, "labs", bay.ID, true), "x": view} {
		for _, want := range []string{"1 uncommitted file (file1)", "2 commits that nothing else has", "a rebase that was begun",
			"1 ignored file (.env)", "1 old commit (abc1234)", "no full log"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s does not name %q: %q", what, want, text)
			}
		}
	}
}

type failing struct {
	*git.Mock
	what string
}

func (f failing) fail(what string) error {
	if f.what == what {
		return errors.New("cannot be asked")
	}
	return nil
}
func (f failing) UnmergedCommits(p string) (int, error) {
	n, _ := f.Mock.UnmergedCommits(p)
	return n, f.fail("unmerged")
}
func (f failing) Held(p, rev string) (bool, error)      { return false, f.fail("held") }
func (f failing) Doing(p string) (string, error)        { return "", f.fail("doing") }
func (f failing) LogState(p string) (string, error)     { return "", f.fail("logs") }
func (f failing) LeftBehind(p string) ([]string, error) { return nil, f.fail("left") }

// What cannot be checked is never asked about, and only force closes it.
func TestAFailedCheckIsNotAskedAbout(t *testing.T) {
	for _, what := range []string{"unmerged", "held", "doing", "logs", "left"} {
		eng, g, bay := askingEngine(t)
		g.SetDirtyFiles(bay.Path, 3)
		g.SetUnmerged(bay.Path, 1)
		eng.Git = failing{g, what}
		ref := "labs/" + bay.ID
		var out bytes.Buffer
		if err := closeAsking(eng, "labs", bay.ID, strings.NewReader("y\n"), &out); err == nil || out.Len() > 0 {
			t.Errorf("%s: asked %q, %v", what, out.String(), err)
		}
		found := inspectBay(eng, ref)
		if found.Found == nil || found.Found.Kind != manifest.BlockError || found.Snapshot != "" {
			t.Errorf("%s: %+v", what, found)
		}
		s := docket.NewSidebar(map[string]docket.Item{"a": {Name: "a", Kind: "goal", Status: "open", Level: "front"}})
		s.AskBayClose(docket.BayClose{Item: "a", Ref: ref}, found)
		if !s.Idle() || !strings.Contains(s.Notice(), "could not be checked") {
			t.Errorf("%s: x asks; notice %q", what, s.Notice())
		}
		s.AskBayClose(docket.BayClose{Item: "a", Ref: ref, Force: true}, found)
		if s.Idle() {
			t.Errorf("%s: X does not ask", what)
		}
		if _, err := closeBay(docket.BayClose{Ref: ref, Failed: true}); err == nil {
			t.Errorf("%s: closed", what)
		}
		if err := eng.BayCloseApproved("labs", bay.ID, found.Snapshot); err == nil {
			t.Errorf("%s: an empty agreement closes", what)
		}
		// The content is compared only when the person is asked.
		if what != "logs" && !strings.Contains(bayCloseTapMessage(eng, "labs", bay.ID, true), "NOT CHECKED") {
			t.Errorf("%s: the first press does not say that nothing was checked", what)
		}
		if len(g.RemovedWorktrees()) != 0 {
			t.Fatalf("%s: removed", what)
		}
	}
}

// Only what is found afterwards changed: a commit the remote lost since.
func TestAnAgreementCoversOnlyWhatWasShown(t *testing.T) {
	eng, g, bay := askingEngine(t)
	g.SetDirtyFiles(bay.Path, 1)
	g.SetUnmerged(bay.Path, 1)
	var out bytes.Buffer
	if err := closeAsking(eng, "labs", bay.ID, slowReader{func() { g.SetHeld(bay.Path, false, nil) }}, &out); err == nil || len(g.RemovedWorktrees()) != 0 {
		t.Errorf("closed: %v", err)
	}
}

// The palette holds the terminal, so it asks nothing.
func TestThePaletteDoesNotAsk(t *testing.T) {
	defer func(f func() bool, in io.Reader) { canAsk, askIn = f, in }(canAsk, askIn)
	eng, g, bay := askingEngine(t)
	g.SetDirtyFiles(bay.Path, 1)
	canAsk = func() bool { return true }
	askIn = slowReader{func() { t.Error("read") }}
	if err := runBayCloseWith(eng, "labs", bay.ID, false, false, false); err == nil || len(g.RemovedWorktrees()) != 0 {
		t.Error("closed", err)
	}
}

func TestNoTerminalIsNotAsked(t *testing.T) {
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	defer func(f *os.File) { os.Stdin = f }(os.Stdin)
	os.Stdin = null
	if stdinIsTTY() {
		t.Error("/dev/null counts as a terminal")
	}
}

// The view says which folder a forced close left.
func TestXSaysWhichFolderWasLeft(t *testing.T) {
	old := selfProgram
	t.Cleanup(func() { selfProgram = old })
	line := folderLeftText("labs/b1001", "/w/b1001", errors.New("git worktree remove:\npermission denied"))
	program := filepath.Join(t.TempDir(), "bay")
	for text, want := range map[string]string{
		"":   "labs/b1001 is closed",
		line: "labs/b1001 is closed. Not removed: /w/b1001, the folder of labs/b1001 (git worktree remove: permission denied)",
	} {
		script := "#!/bin/sh\necho 'Closing labs:b1001 loses: NOT CHECKED' >&2\necho '" + text + "' >&2\n"
		if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		selfProgram = func() (string, error) { return program, nil }
		if note, err := closeBay(docket.BayClose{Ref: "labs/b1001", Force: true}); err != nil || note != want {
			t.Errorf("%q %v, want %q", note, err, want)
		}
	}
}

// A second press says which folder it left, where the person sees it.
func TestASecondPressSaysWhichFolderWasLeft(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	eng, mockTmux, mockGit, _ := testNavEngine(t)
	bay, err := eng.BayNew(engine.BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(bay.Path, 0o755)
	eng.Git = keepsFolder{mockGit}
	for range 2 {
		if err := runBayClose(eng, "labs", bay.ID, true, true); err != nil {
			t.Fatal(err)
		}
	}
	if said := strings.Join(mockTmux.DisplayMessages(), "\n"); !strings.Contains(said, "Not removed: "+bay.Path+", the folder of labs/"+bay.ID) {
		t.Errorf("%q", said)
	}
}

type keepsFolder struct{ *git.Mock }

func (keepsFolder) RemoveWorktree(string, string, bool) error { return errors.New("permission denied") }

// The engine of a command prints what a forced close loses and leaves.
func TestACommandPrintsWhatForceLosesAndLeaves(t *testing.T) {
	for _, name := range []string{"HOME", "XDG_DATA_HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(name, t.TempDir())
	}
	eng, err := newEngine()
	if err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	if eng.Losing != nil {
		eng.Losing("labs", "b1001", "1 uncommitted file (a)")
	}
	if eng.FolderLeft != nil {
		eng.FolderLeft("labs", "b1001", "/w/b1001", errors.New("denied"))
	}
	os.Stderr = old
	_ = w.Close()
	said, _ := io.ReadAll(r)
	want := "Closing labs:b1001 loses: 1 uncommitted file (a)\nNot removed: /w/b1001, the folder of labs/b1001 (denied)\n"
	if string(said) != want {
		t.Errorf("%q, want %q", said, want)
	}
}
