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
	"github.com/commonfabric/bay/internal/panes"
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
	eng := engine.New(cfg, filepath.Join(dir, "c.toml"), mp, filepath.Join(dir, "a.json"), panes.Tmux(tmux.NewMock()), g)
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
			err := closeAsking(eng, "labs", bay.ID, strings.NewReader(c.answer), &out, 0, 0)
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
	if err := closeAsking(eng, "labs", bay.ID, slowReader{func() { g.SetLogState(bay.Path, "later") }}, &out, 0, 0); err == nil || len(g.RemovedWorktrees()) != 0 {
		t.Errorf("closed after it changed: %v", err)
	}
}

// popups records the popups that the key opens, in place of opening them.
func popups(t *testing.T) *[]string {
	t.Helper()
	var asked []string
	old := askInPopup
	t.Cleanup(func() { askInPopup = old })
	askInPopup = func(_ *engine.Engine, dockName, bayID string) error {
		asked = append(asked, dockName+":"+bayID)
		return nil
	}
	return &asked
}

// The first press asks for a second only when the bay would lose nothing.
func TestTheFirstPressAsksForASecondOnlyWhenNothingIsLost(t *testing.T) {
	eng, g, bay := askingEngine(t)
	if p := bayCloseTapPrompt(eng, "labs", bay.ID, bay); p.ask || !strings.HasPrefix(p.text, "press again to close") {
		t.Errorf("%+v", p)
	}
	for name, set := range map[string]func(){
		"files":     func() { g.SetDirtyFiles(bay.Path, 1) },
		"submodule": func() { g.SetSubmodules(bay.Path, []string{"sub"}, "", nil) },
		"old":       func() { g.SetLeftBehind(bay.Path, []string{"abc1234"}, nil) },
	} {
		eng, g, bay = askingEngine(t)
		set()
		if p := bayCloseTapPrompt(eng, "labs", bay.ID, bay); !p.ask || p.text != "" {
			t.Errorf("%s: %+v", name, p)
		}
	}
	defer func(d time.Duration) { tapProbe = d }(tapProbe)
	tapProbe = 0
	eng, g, bay = askingEngine(t)
	eng.Git = slowLeft{g}
	t.Cleanup(eng.Settle)
	began := time.Now()
	if p := bayCloseTapPrompt(eng, "labs", bay.ID, bay); !p.ask || time.Since(began) > time.Second {
		t.Error(p, time.Since(began))
	}
}

// What the key shows of a name holds nothing that tmux or a terminal acts
// on, and is as wide as it is long. The pane layer writes a message as
// tmux's display-message needs it.
func TestTheKeysTextIsShownAsItIs(t *testing.T) {
	got := tmux.MessageText(keyText("a#{.txt #[fg=black] #T \x1b[31m \u2705\\"))
	want := `a####{.txt ##[fg=black] ####T \u{1b}[31m \u{2705}\\`
	if got != want {
		t.Errorf("%q, want %q", got, want)
	}
}

// The popup runs the question of a terminal, and waits after a refusal.
func TestThePopupAsksAsATerminalDoes(t *testing.T) {
	got := popupCommand("/a b/bay", "labs", "b1")
	want := `'/a b/bay' close 'b1' --dock 'labs' --popup || { printf '\nPress Enter to close this window. '; read _; }`
	if got != want {
		t.Errorf("%q", got)
	}
}

// A record that names nothing agreed, or a record left by --tap without
// --force, does not close a bay that holds something.
func TestALeftoverRecordDoesNotClose(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	asked := popups(t)
	eng, g, bay := askingEngine(t)
	g.SetDirtyFiles(bay.Path, 2)
	if err := writeCloseConfirm(bayPaths().ForceCloseConfirm, "labs", bay.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := runBayClose(eng, "labs", bay.ID, true, true); err != nil {
		t.Fatal(err)
	}
	if len(g.RemovedWorktrees()) != 0 || len(*asked) != 1 {
		t.Errorf("%d removed, %q", len(g.RemovedWorktrees()), *asked)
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
	_ = closeAsking(eng, "labs", bay.ID, strings.NewReader("n\n"), &out, 0, 0)
	view, _ := docket.Loss(ref, inspectBay(eng, ref).Found)
	for what, text := range map[string]string{"bay close": out.String(), "x": view} {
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

// What cannot be checked is never asked about, and only force at a terminal
// closes it.
func TestAFailedCheckIsNotAskedAbout(t *testing.T) {
	for _, what := range []string{"unmerged", "held", "doing", "logs", "left"} {
		eng, g, bay := askingEngine(t)
		g.SetDirtyFiles(bay.Path, 3)
		g.SetUnmerged(bay.Path, 1)
		eng.Git = failing{g, what}
		ref := "labs/" + bay.ID
		var out bytes.Buffer
		if err := closeAsking(eng, "labs", bay.ID, strings.NewReader("y\n"), &out, 0, 0); err == nil || out.Len() > 0 {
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
		if !s.Idle() || !strings.Contains(s.Notice(), "in a terminal, run: bay close "+bay.ID+" --dock labs") {
			t.Errorf("%s: X asks; notice %q", what, s.Notice())
		}
		if err := eng.BayCloseApproved("labs", bay.ID, found.Snapshot); err == nil {
			t.Errorf("%s: an empty agreement closes", what)
		}
		if p := bayCloseTapPrompt(eng, "labs", bay.ID, bay); !p.ask {
			t.Errorf("%s: the first press does not ask: %+v", what, p)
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
	if err := closeAsking(eng, "labs", bay.ID, slowReader{func() { g.SetHeld(bay.Path, false, nil) }}, &out, 0, 0); err == nil || len(g.RemovedWorktrees()) != 0 {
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
// X on a bay whose content was not named closes it as x does, unforced.
func TestXWithoutWhatWasShownIsNotForced(t *testing.T) {
	old := selfProgram
	t.Cleanup(func() { selfProgram = old })
	dir := t.TempDir()
	program, args := filepath.Join(dir, "bay"), filepath.Join(dir, "args")
	if err := os.WriteFile(program, []byte("#!/bin/sh\necho \"$@\" > '"+args+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	selfProgram = func() (string, error) { return program, nil }
	if note, err := closeBay(docket.BayClose{Ref: "labs/b1001", Force: true}); err != nil || note != "labs/b1001 is closed" {
		t.Errorf("%q %v", note, err)
	}
	if got, _ := os.ReadFile(args); string(got) != "close b1001 --dock labs\n" {
		t.Errorf("%q", got)
	}
}

// X on a bay whose loss was shown compares it again, as x does.
func TestXClosesOnlyWhatWasShown(t *testing.T) {
	for _, name := range []string{"HOME", "XDG_DATA_HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(name, t.TempDir())
	}
	_, err := closeBay(docket.BayClose{Ref: "labs/b1001", Force: true, Snapshot: "shown"})
	if err == nil || !strings.Contains(err.Error(), "labs/b1001 is left: ") {
		t.Errorf("%v", err)
	}
}

// A second press whose folder cannot be removed keeps the bay, and asks in
// the popup, which says why.
func TestASecondPressThatCannotRemoveTheFolderKeepsTheBay(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	asked := popups(t)
	eng, g, bay := askingEngine(t)
	eng.Git = keepsFolder{g}
	for range 2 {
		if err := runBayClose(eng, "labs", bay.ID, true, true); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := eng.BayShow("labs", bay.ID); err != nil || len(*asked) != 1 {
		t.Errorf("%v, %q", err, *asked)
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

// A bay whose folder is missing has no content to compare, so the key asks
// in the popup.
func TestTheKeyAsksAboutABayWithoutAFolder(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	asked := popups(t)
	eng, g, bay := askingEngine(t)
	_ = os.RemoveAll(bay.Path)
	for range 2 {
		if err := runBayClose(eng, "labs", bay.ID, true, true); err != nil {
			t.Fatal(err)
		}
	}
	if len(g.RemovedWorktrees()) != 0 || len(*asked) != 2 {
		t.Errorf("%d removed, %q", len(g.RemovedWorktrees()), *asked)
	}
	if _, err := eng.BayShow("labs", bay.ID); err != nil {
		t.Error(err)
	}
}

// A question that does not fit the popup is not asked.
func TestAQuestionThatDoesNotFitIsNotAsked(t *testing.T) {
	eng, g, bay := askingEngine(t)
	g.SetDirtyFiles(bay.Path, 3)
	read := 0
	var out bytes.Buffer
	// The question takes four rows: a heading, the loss, the question, and
	// a row kept free.
	err := closeAsking(eng, "labs", bay.ID, slowReader{func() { read++ }}, &out, 3, 80)
	if err == nil || !strings.Contains(err.Error(), "In a terminal, run: bay close "+bay.ID+" --dock labs") || read > 0 || out.Len() > 0 {
		t.Errorf("%v, read %d, %q", err, read, out.String())
	}
	// Each line of 81 columns takes two rows of 80.
	if rows := rowsFor([]string{strings.Repeat("x", 81), "y"}, 80); rows != 4 {
		t.Errorf("%d rows", rows)
	}
	if err := closeAsking(eng, "labs", bay.ID, strings.NewReader("y\n"), &out, 4, 80); err != nil || len(g.RemovedWorktrees()) != 1 {
		t.Errorf("one that fits: %v", err)
	}
}

// The second press closes only a bay that holds nothing to lose; anything
// it holds is asked about in a popup, and no press closes it.
func TestTheKeyClosesOnlyAnEmptyBay(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	asked := popups(t)
	eng, g, bay := askingEngine(t)
	press := func() error { return runBayClose(eng, "labs", bay.ID, true, true) }
	if err := press(); err != nil || len(*asked) != 0 {
		t.Fatal(err, *asked)
	}
	g.SetDirtyFiles(bay.Path, 1)
	if err := press(); err != nil || len(g.RemovedWorktrees()) != 0 || len(*asked) != 1 {
		t.Fatalf("the second press: %v, %d removed, %q", err, len(g.RemovedWorktrees()), *asked)
	}
	for range 3 {
		if err := press(); err != nil {
			t.Fatal(err)
		}
	}
	if len(g.RemovedWorktrees()) != 0 || len(*asked) != 4 {
		t.Errorf("%d removed, %q", len(g.RemovedWorktrees()), *asked)
	}
	g.SetDirtyFiles(bay.Path, 0)
	for range 2 {
		if err := press(); err != nil {
			t.Fatal(err)
		}
	}
	if len(g.RemovedWorktrees()) != 1 {
		t.Error("an empty bay is not closed")
	}
}

// --popup makes the question fit the terminal, and a terminal whose size
// cannot be told has room for nothing.
func TestFitAsksForTheTerminalsRoom(t *testing.T) {
	for _, name := range []string{"HOME", "XDG_DATA_HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(name, t.TempDir())
	}
	old, oldErr := askRoom, os.Stderr
	t.Cleanup(func() { askRoom, os.Stderr = old, oldErr })
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	os.Stderr = w
	if rows, cols := terminalRoom(); rows != 1 || cols != 1 {
		t.Errorf("a pipe has %d rows of %d", rows, cols)
	}
	cmd := newBayCloseCmd()
	cmd.SetArgs([]string{"b1", "--dock", "none", "--popup"})
	var said bytes.Buffer
	cmd.SetOut(&said)
	cmd.SetErr(&said)
	_ = cmd.Execute()
	if rows, _ := askRoom(); rows != 1 {
		t.Errorf("--popup gives %d rows", rows)
	}
	// The popup shows the error, and not the usage after it.
	if strings.Contains(said.String(), "Usage:") {
		t.Errorf("%q", said.String())
	}
}

// In a popup a bay is closed only after an answer, also when it would lose
// nothing that is not kept elsewhere, as a bay whose commits the remote has.
func TestThePopupAlwaysAsks(t *testing.T) {
	for _, answer := range []string{"n\n", "y\n"} {
		eng, g, bay := askingEngine(t)
		g.SetUnmerged(bay.Path, 1)
		var out bytes.Buffer
		err := closeAsking(eng, "labs", bay.ID, strings.NewReader(answer), &out, 30, 80)
		closed := len(g.RemovedWorktrees()) == 1
		if closed != (answer == "y\n") || (err == nil) != closed || !strings.Contains(out.String(), "loses nothing that is not kept elsewhere") {
			t.Errorf("%q: closed %v, %v, %q", answer, closed, err, out.String())
		}
	}
	// Without a terminal to ask in, the popup's command does not close.
	defer func(f func() bool, room func() (int, int)) { canAsk, askRoom = f, room }(canAsk, askRoom)
	canAsk = func() bool { return false }
	askRoom = func() (int, int) { return 30, 80 }
	eng, g, bay := askingEngine(t)
	if err := runBayClose(eng, "labs", bay.ID, false, false); err == nil || len(g.RemovedWorktrees()) != 0 {
		t.Errorf("closed without an answer: %v", err)
	}
}

// notItsOwn makes the bay's panes not shown to be its own, as after a tmux
// restart: the session has another ID and the panes have no mark.
func notItsOwn(t *testing.T, eng *engine.Engine, bay *manifest.Bay) {
	t.Helper()
	mock := mockOf(eng)
	_ = mock.SetSessionOption("labs", tmux.SessionIDOption, "another")
	for _, s := range bay.Surfaces {
		if s.Tmux != nil {
			_ = mock.SetPaneOption(s.Tmux.PaneID, tmux.PaneSurfaceOption, "")
		}
	}
}

// A close that will be refused because the bay's panes are not shown to be
// its own is refused before anything is asked, at a terminal, in a popup
// and from the key.
func TestARefusedCloseAsksNothing(t *testing.T) {
	for name, rows := range map[string]int{"at a terminal": 0, "in a popup": 30} {
		t.Run(name, func(t *testing.T) {
			eng, g, bay := askingEngine(t)
			g.SetDirtyFiles(bay.Path, 2)
			notItsOwn(t, eng, bay)
			var out bytes.Buffer
			read := 0
			err := closeAsking(eng, "labs", bay.ID, slowReader{func() { read++ }}, &out, rows, 80)
			var refused *engine.NotOwnerError
			if !errors.As(err, &refused) {
				t.Errorf("closeAsking: %v", err)
			}
			if out.Len() > 0 || read > 0 || len(g.RemovedWorktrees()) != 0 {
				t.Errorf("asked %q, read %d times, removed %v", out.String(), read, g.RemovedWorktrees())
			}
		})
	}
	t.Run("from the key", func(t *testing.T) {
		eng, g, bay := askingEngine(t)
		g.SetDirtyFiles(bay.Path, 2)
		notItsOwn(t, eng, bay)
		asked := popups(t)
		err := closeByKey(eng, "labs", bay.ID, false)
		var refused *engine.NotOwnerError
		if !errors.As(err, &refused) || len(*asked) > 0 || len(g.RemovedWorktrees()) != 0 {
			t.Errorf("closeByKey: %v; popups %v; removed %v", err, *asked, g.RemovedWorktrees())
		}
	})
	t.Run("in the docket list", func(t *testing.T) {
		eng, g, bay := askingEngine(t)
		g.SetDirtyFiles(bay.Path, 2)
		notItsOwn(t, eng, bay)
		found := inspectBay(eng, "labs/"+bay.ID)
		if found.Found == nil || found.Found.Kind != manifest.BlockError || !strings.Contains(found.Found.Detail, "not closing") {
			t.Errorf("found %+v", found.Found)
		}
	})
}

// silentTmux is the tmux stand-in with a tmux that does not answer the
// session option read.
type silentTmux struct{ *tmux.Mock }

func (silentTmux) GetSessionOption(string, string) (string, error) {
	return "", errors.New("tmux show-options: signal: killed")
}

// bay doctor says that tmux did not answer, not that the session is not
// tagged.
func TestDoctorSaysTmuxDidNotAnswer(t *testing.T) {
	eng, _, _ := askingEngine(t)
	eng.Panes = panes.Tmux(silentTmux{mockOf(eng)})
	m, _ := eng.LoadManifest()
	var out bytes.Buffer
	if checkSessionMarker(eng, m.FindDock("labs"), &out) || !strings.Contains(out.String(), "tmux did not answer") || strings.Contains(out.String(), "not tagged") {
		t.Errorf("%q", out.String())
	}
}
