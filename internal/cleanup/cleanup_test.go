package cleanup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/manifest/manifesttest"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/commonfabric/bay/internal/panes"
	"github.com/commonfabric/bay/internal/tmux"
)

type fakeSystem struct {
	procs  []occupant.Process
	status string
	home   string
	err    error
}

func (f *fakeSystem) Processes() ([]occupant.Process, error) { return f.procs, f.err }
func (f *fakeSystem) UnixSockets(int) ([]string, error)      { return nil, nil }
func (f *fakeSystem) Getenv(int, string) (string, error)     { return "", nil }
func (f *fakeSystem) HomeDir() (string, error)               { return f.home, nil }
func (f *fakeSystem) ReadFile(path string) ([]byte, error) {
	if f.status == "" {
		return nil, fs.ErrNotExist
	}
	return fmt.Appendf(nil, `{"pid":500,"status":%q}`, f.status), nil
}

var now = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

type fixture struct {
	t        *testing.T
	eng      *engine.Engine
	git      *git.Mock
	sys      *fakeSystem
	c        *Cleaner
	item     docket.Item
	bay      *manifest.Bay
	path     string
	manifest string
	// onRead runs at each read of docket's items, numbered from 1.
	onRead func(n int)
	reads  int
	later  time.Duration // how far the clock has moved
	tmux   *tmux.Mock
}

// setup makes a bay of the item "job", which is closed as finished, marked
// for cleanup, and was closed five minutes ago. Its one pane has a shell.
func setup(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	repo := filepath.Join(dir, "labs")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	mp := filepath.Join(dir, "manifest.json")
	manifesttest.Save(mp, &manifest.Manifest{Version: manifest.CurrentVersion,
		Docks: []manifest.Dock{{Name: "labs", Path: repo, Bays: []manifest.Bay{}}}})
	g := git.NewMock()
	g.SetGlobalIgnored(true)
	tm := tmux.NewMock()
	cfg := &config.Config{Agents: map[string]config.AgentConfig{}, Docks: map[string]config.DockConfig{}}
	eng := engine.New(cfg, filepath.Join(dir, "config.toml"), mp, filepath.Join(dir, "archive.json"), panes.Tmux(tm), g)
	bay, err := eng.BayNew(engine.BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bay.Path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := eng.BaySetItem("labs", bay.ID, "job", nil, false); err != nil {
		t.Fatal(err)
	}
	// The fixture's time stands still, and the bay got its item long ago.
	if err := manifest.LockedUpdate(mp, func(m *manifest.Manifest) error {
		m.FindDock("labs").FindBayByID(bay.ID).ItemSince = now.Add(-time.Hour).Unix()
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	bay, _ = eng.BayShow("labs", bay.ID)
	pid, err := tm.GetPanePID(bay.Surfaces[0].Tmux.PaneID)
	if err != nil {
		t.Fatal(err)
	}
	finished := "finished"
	f := &fixture{t: t, eng: eng, git: g, bay: bay, path: bay.Path, manifest: mp, tmux: tm,
		sys: &fakeSystem{home: dir, procs: []occupant.Process{{PID: pid, PPID: 1, Comm: "-zsh"}}},
		item: docket.Item{Name: "job", Status: "closed", Outcome: &finished, Cleanup: "wanted",
			ClosedAt: now.Add(-5 * time.Minute).Format(time.RFC3339)}}
	f.c = &Cleaner{Engine: eng, System: f.sys, Now: func() time.Time { return now.Add(f.later) },
		Items: func() (map[string]docket.Item, error) {
			f.reads++
			if f.onRead != nil {
				f.onRead(f.reads)
			}
			return map[string]docket.Item{"job": f.item}, nil
		}}
	return f
}

// occupy puts a process of the given name in the bay's pane.
func (f *fixture) occupy(comm string) {
	root := f.sys.procs[0].PID
	f.sys.procs = append(f.sys.procs, occupant.Process{PID: 500, PPID: root, Comm: comm})
}

func (f *fixture) now() *manifest.Bay {
	m, err := f.eng.LoadManifest()
	if err != nil {
		f.t.Fatal(err)
	}
	return m.FindDock("labs").FindBayByID(f.bay.ID)
}

func (f *fixture) wantClosed() {
	f.t.Helper()
	f.c.Run()
	f.later += time.Hour // past any wait between checks
	if b := f.now(); b != nil {
		f.t.Fatalf("the bay is still there: blocked %+v", b.CloseBlocked)
	}
	if entries, err := f.eng.ListClosedEntries("labs"); err != nil || slices.ContainsFunc(entries, func(e manifest.ClosedEntry) bool { return e.Kind == manifest.ClosedKindBay }) {
		f.t.Errorf("undo-close has a bay of a closed item: %+v, %v", entries, err)
	}
	for _, c := range f.git.RemovedWorktrees() {
		for _, a := range c.Args {
			if a == "true" {
				f.t.Errorf("the worktree's removal was forced: %v", c.Args)
			}
		}
	}
}

// wantKept runs a pass and expects the bay to stay with a reason of the
// given kind, or with none when kind is "".
func (f *fixture) wantKept(kind string) *manifest.CloseBlock {
	f.t.Helper()
	f.c.Run()
	f.later += time.Hour // past any wait between checks
	b := f.now()
	if b == nil || len(f.git.RemovedWorktrees()) > 0 {
		f.t.Fatal("the bay was removed")
	}
	got := ""
	if b.CloseBlocked != nil {
		got = b.CloseBlocked.Kind
	}
	if got != kind {
		f.t.Fatalf("blocked %+v, want kind %q", b.CloseBlocked, kind)
	}
	if b.ClosingSince != 0 {
		f.t.Error("the claim on the bay was left")
	}
	return b.CloseBlocked
}

func TestClosesACleanMergedBay(t *testing.T) { setup(t).wantClosed() }

func TestAStoppingMonitorBeginsNoBay(t *testing.T) {
	f := setup(t)
	stopping := true
	f.c.Stopping = func() bool { return stopping }
	f.wantKept("")
	if n := len(f.git.Calls("Fetch")); n > 0 {
		t.Errorf("%d fetches after the stop", n)
	}
	stopping = false
	f.wantClosed()
}

// A stop asked for during the last checks, after the bay was claimed,
// starts no removal of it, and lets the claim go.
func TestAStopJustBeforeTheRemovalIsRecordedStartsNone(t *testing.T) {
	f := setup(t)
	asked := 0
	// Asked before the bay, at the start of the close, at the look before
	// the claim, and at the look before the removal is recorded.
	f.c.Stopping = func() bool { asked++; return asked >= 4 }
	f.wantKept("")
	if asked < 4 {
		t.Fatalf("stopping asked %d times, want 4", asked)
	}
}

// A stop asked for while a bay is checked starts no removal of it.
func TestAStopDuringTheChecksStartsNoRemoval(t *testing.T) {
	f := setup(t)
	asked := 0
	f.c.Stopping = func() bool { asked++; return asked > 1 }
	f.wantKept("")
	if asked < 2 {
		t.Fatalf("stopping asked %d times, want once before the bay and once before its removal", asked)
	}
}

// What the checks find is neither acted on nor recorded once the monitor
// makes no more changes.
func TestNothingIsChangedOutsideChange(t *testing.T) {
	for name, dirty := range map[string]bool{"a bay to close": false, "a bay to keep": true} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			f.git.SetDirty(f.path, dirty)
			refused := 0
			f.c.Change = func(func()) { refused++ }
			f.wantKept("")
			if refused == 0 {
				t.Error("the change was not asked for")
			}
		})
	}
}

func TestLeavesItemsThatAreNotToBeCleanedUp(t *testing.T) {
	for name, change := range map[string]func(*docket.Item){
		"open":           func(i *docket.Item) { i.Status = "open" },
		"without a mark": func(i *docket.Item) { i.Cleanup = "" },
		"kept":           func(i *docket.Item) { i.Cleanup = "kept" },
		"just closed":    func(i *docket.Item) { i.ClosedAt = now.Add(-59 * time.Second).Format(time.RFC3339) },
		"no time":        func(i *docket.Item) { i.ClosedAt = "" },
		"another item":   func(i *docket.Item) { i.Name = "other" },
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			change(&f.item)
			if name == "another item" {
				f.c.Items = func() (map[string]docket.Item, error) {
					return map[string]docket.Item{"other": f.item}, nil
				}
			}
			f.wantKept("")
			if n := len(f.git.Calls("Fetch")); n > 0 {
				t.Errorf("%d fetches for an item that is not to be cleaned up", n)
			}
		})
	}
}

func TestAnUnreadableDocketClosesNothing(t *testing.T) {
	f := setup(t)
	f.c.Items = func() (map[string]docket.Item, error) { return nil, errors.New("damaged") }
	f.wantKept("")
}

// The time of closing is in whole seconds: an item closed at 12:00:00 may
// have been closed at 12:00:00.9.
func TestWaitsAMinuteAfterTheClose(t *testing.T) {
	f := setup(t)
	f.item.ClosedAt = now.Add(-60 * time.Second).Format(time.RFC3339)
	f.c.Run()
	if f.now() == nil {
		t.Fatal("the bay went less than a minute after a close in the same second")
	}
	f = setup(t)
	f.item.ClosedAt = now.Add(-61 * time.Second).Format(time.RFC3339)
	f.wantClosed()
}

func TestFilesAndCommitsBlock(t *testing.T) {
	f := setup(t)
	f.git.SetDirtyFiles(f.path, 3)
	// A tree equal to a pushed ref does not count as clean.
	f.git.SetWorktreeMatchesRecoverableRef(f.path, "origin/x")
	if b := f.wantKept(manifest.BlockFiles); b.Short() != "3 files" || !b.NeedsPerson() {
		t.Errorf("%+v: %s", b, b.Short())
	}
	f = setup(t)
	f.git.SetUnmerged(f.path, 41)
	f.git.SetUnpushed(f.path, true)
	if b := f.wantKept(manifest.BlockCommits); b.Short() != "41 commits" || !b.NeedsPerson() {
		t.Errorf("%+v: %s", b, b.Short())
	}
}

func TestPushedIsNotMergedForAFinishedItem(t *testing.T) {
	f := setup(t)
	f.git.SetUnmerged(f.path, 1)
	f.wantKept(manifest.BlockCommits)
}

func TestPushedIsEnoughForADroppedItem(t *testing.T) {
	f := setup(t)
	dropped := "dropped"
	f.item.Outcome = &dropped
	f.git.SetUnmerged(f.path, 1)
	f.wantClosed()

	f = setup(t)
	f.item.Outcome = &dropped
	f.git.SetUnmerged(f.path, 1)
	f.git.SetUnpushed(f.path, true)
	f.wantKept(manifest.BlockCommits)
}

// withPR puts the bay on a branch whose pushed commit is in PR 7.
func withPR(f *fixture) {
	f.git.SetBranch(f.path, "work")
	f.git.SetPR(f.path, "work", "7")
	f.git.SetUnmerged(f.path, 1)
}

func TestAnOpenPRWaitsAndDoesNotNeedThePerson(t *testing.T) {
	f := setup(t)
	withPR(f)
	f.git.SetPRState(f.path, "7", "OPEN")
	if b := f.wantKept(manifest.BlockPR); b.Short() != "PR open" || b.NeedsPerson() || b.PR != "7" {
		t.Errorf("%+v", b)
	}
	f.git.SetLocalHeadInMergedPR(f.path, "7", true)
	f.wantClosed()
}

func TestAPRClosedWithoutMergingBlocks(t *testing.T) {
	f := setup(t)
	withPR(f)
	f.git.SetPRState(f.path, "7", "CLOSED")
	f.wantKept(manifest.BlockCommits)
}

func TestCommitsAheadOfAnOpenPRNeedThePerson(t *testing.T) {
	f := setup(t)
	withPR(f)
	f.git.SetPRState(f.path, "7", "OPEN")
	f.git.SetUnpushed(f.path, true)
	f.wantKept(manifest.BlockCommits)
}

func TestAFailedCheckBlocks(t *testing.T) {
	f := setup(t)
	f.git.SetFetchErr(f.path, errors.New("offline"))
	f.wantKept(manifest.BlockError)
	f = setup(t)
	f.git.SetCheckErr(f.path, errors.New("no default branch"))
	f.wantKept(manifest.BlockError)
	f = setup(t)
	withPR(f) // the state of PR 7 cannot be read
	f.wantKept(manifest.BlockError)
}

func TestAPRThatCannotBeLookedUp(t *testing.T) {
	f := setup(t)
	withPR(f)
	f.git.SetPRErr(f.path, errors.New("no gh"))
	f.wantKept(manifest.BlockError)
	// Commits that are not pushed need the person all the same.
	f.git.SetUnpushed(f.path, true)
	if b := f.wantKept(manifest.BlockCommits); b.Detail != "no gh" {
		t.Errorf("%+v", b)
	}
}

func TestSessions(t *testing.T) {
	for _, c := range []struct{ comm, status, kind string }{
		{"claude", "idle", ""},
		{"claude", "busy", manifest.BlockSession},
		{"claude", "waiting", manifest.BlockSession},
		{"claude", "", manifest.BlockSession},
	} {
		t.Run(c.comm+c.status, func(t *testing.T) {
			f := setup(t)
			f.occupy(c.comm)
			f.sys.status = c.status
			if c.kind == "" {
				f.wantClosed()
			} else if b := f.wantKept(c.kind); b.NeedsPerson() {
				t.Error("a session does not need the person")
			}
		})
	}
	f := setup(t)
	f.sys.err = errors.New("no ps")
	f.wantKept(manifest.BlockError)
}

// The reads of docket's items in a pass that closes a bay: 1 at the
// start, 2 before the bay is claimed, 3 immediately before the removal.
func TestReopenedDuringThePass(t *testing.T) {
	for _, at := range []int{2, 3} {
		f := setup(t)
		f.onRead = func(n int) {
			if n == at {
				f.item.Status, f.item.Cleanup = "open", ""
			}
		}
		f.wantKept("")
	}
}

func TestABayGivenToAnotherItemDuringThePass(t *testing.T) {
	f := setup(t)
	f.onRead = func(n int) {
		if n == 2 {
			if err := f.eng.BaySetItem("labs", f.bay.ID, "other", nil, true); err != nil {
				t.Error(err)
			}
		}
	}
	f.wantKept("")
	// Once the bay is claimed, it cannot be given to another item.
	f = setup(t)
	f.onRead = func(n int) {
		if n == 3 {
			if f.eng.BaySetItem("labs", f.bay.ID, "other", nil, true) == nil ||
				f.eng.BayClearItem("labs", f.bay.ID) == nil {
				t.Error("a bay being closed was given to another item")
			}
		}
	}
	f.wantClosed()
}

func TestABayMadeAnewDuringThePassIsNotClosed(t *testing.T) {
	f := setup(t)
	f.onRead = func(n int) {
		if n != 3 {
			return
		}
		// The same id, path and item, without the claim.
		if err := manifest.LockedUpdate(f.manifest, func(m *manifest.Manifest) error {
			m.FindDock("labs").FindBayByID(f.bay.ID).ClosingSince = 0
			return nil
		}); err != nil {
			t.Error(err)
		}
	}
	f.wantKept(manifest.BlockError)
}

func TestWorkDoneDuringThePass(t *testing.T) {
	for name, change := range map[string]func(*fixture){
		"a commit": func(f *fixture) { f.git.SetHead(f.path, "new") },
		"a file":   func(f *fixture) { f.git.SetDirtyFiles(f.path, 1); f.git.SetWorktreeMatchesRecoverableRef(f.path, "x") },
		"a turn":   func(f *fixture) { f.sys.status = "busy" },
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			f.occupy("claude")
			f.sys.status = "idle"
			f.onRead = func(n int) {
				if n == 3 {
					change(f)
				}
			}
			kind := manifest.BlockError
			if name == "a turn" {
				kind = manifest.BlockSession
			}
			f.wantKept(kind)
		})
	}
}

func TestTheReasonIsClearedWhenItNoLongerHolds(t *testing.T) {
	f := setup(t)
	f.git.SetDirtyFiles(f.path, 1)
	f.wantKept(manifest.BlockFiles)
	f.item.Status, f.item.Cleanup = "open", ""
	f.wantKept("")

	f = setup(t)
	f.git.SetDirtyFiles(f.path, 1)
	f.wantKept(manifest.BlockFiles)
	f.git.SetDirtyFiles(f.path, 0)
	f.wantClosed()
}

func TestABranchThatIsNotCheckedOutBlocks(t *testing.T) {
	f := setup(t)
	if err := manifest.LockedUpdate(f.manifest, func(m *manifest.Manifest) error {
		m.FindDock("labs").FindBayByID(f.bay.ID).Worktree.Branch = "elsewhere"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.wantKept(manifest.BlockError)
}

func TestDefault(t *testing.T) {
	// base resolves the temporary folder, which is itself behind a symlink.
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mk := func(home string) Data {
		share := filepath.Join(base, home, ".local", "share")
		for _, d := range []string{"bay", "docket"} {
			if err := os.MkdirAll(filepath.Join(share, d), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		m := filepath.Join(share, "bay", "manifest.json")
		if err := os.WriteFile(m, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		return Data{RealHome: filepath.Join(base, "real"), Home: filepath.Join(base, home), Manifest: m, Docket: filepath.Join(share, "docket")}
	}
	scratch := mk("scratch")
	real := mk("real")
	with := func(change func(*Data)) Data {
		d := real
		change(&d)
		return d
	}
	share := filepath.Join(base, "real", ".local", "share")
	linked := filepath.Join(base, "linked")
	if err := os.Symlink(scratch.Docket, linked); err != nil {
		t.Fatal(err)
	}
	sameLinked := filepath.Join(base, "same")
	if err := os.Symlink(real.Docket, sameLinked); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		d    Data
		want bool
	}{
		"the user's own":                 {real, true},
		"set to the usual":               {with(func(d *Data) { d.XDGDataHome, d.DocketState = share+"/", share+"/docket" }), true},
		"a scratch home":                 {scratch, false},
		"a scratch home set to itself":   {with(func(d *Data) { *d = scratch; d.XDGDataHome = filepath.Dir(filepath.Dir(scratch.Manifest)) }), false},
		"a scratch home, the real files": {with(func(d *Data) { d.Home = scratch.Home }), false},
		"other XDG_DATA_HOME":            {with(func(d *Data) { d.XDGDataHome = "/tmp/x" }), false},
		"other DOCKET_STATE":             {with(func(d *Data) { d.DocketState = "/tmp/x" }), false},
		"a copied manifest":              {with(func(d *Data) { d.Manifest = scratch.Manifest }), false},
		"a copied docket":                {with(func(d *Data) { d.Docket = scratch.Docket }), false},
		"a link to a copied docket":      {with(func(d *Data) { d.Docket = linked }), false},
		"a link to the real docket":      {with(func(d *Data) { d.Docket = sameLinked }), true},
		"no manifest":                    {with(func(d *Data) { d.Manifest = filepath.Join(base, "none") }), false},
		"no home":                        {with(func(d *Data) { d.Home = "" }), false},
		"no user":                        {with(func(d *Data) { d.RealHome = "" }), false},
	} {
		if got := Default(c.d); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestABayAnotherMonitorIsClosingIsNotMarkedAsFailed(t *testing.T) {
	f := setup(t)
	err := manifest.LockedUpdateMaybe(f.manifest, func(m *manifest.Manifest) (bool, error) {
		m.FindDock("labs").FindBayByID(f.bay.ID).ClosingSince = time.Now().Unix()
		return true, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	f.c.Run()
	if bay := f.now(); bay == nil || bay.CloseBlocked != nil || bay.ClosingSince == 0 {
		t.Errorf("%+v", bay)
	}
}

// child adds a process below another.
func (f *fixture) child(pid, ppid int, comm string) {
	f.sys.procs = append(f.sys.procs, occupant.Process{PID: pid, PPID: ppid, Comm: comm, Start: now})
}

func (f *fixture) root() int { return f.sys.procs[0].PID }

func TestProgramsInAPaneKeepTheBay(t *testing.T) {
	for name, c := range map[string]struct {
		set    func(f *fixture)
		detail string // "" when the bay is closed
	}{
		"an idle shell":       {func(f *fixture) {}, ""},
		"its forked copy":     {func(f *fixture) { f.child(600, f.root(), "-zsh") }, ""},
		"an ended program":    {func(f *fixture) { f.child(600, f.root(), "<defunct>") }, ""},
		"login":               {func(f *fixture) { f.sys.procs[0].Comm = "login"; f.child(600, f.root(), "-zsh") }, ""},
		"an editor":           {func(f *fixture) { f.child(600, f.root(), "/usr/bin/vim") }, "running vim"},
		"a script":            {func(f *fixture) { f.child(600, f.root(), "zsh") }, "running zsh"},
		"a program in a copy": {func(f *fixture) { f.child(600, f.root(), "-zsh"); f.child(601, 600, "sleep") }, "running zsh"},
		"an editor below login": {func(f *fixture) {
			f.sys.procs[0].Comm = "login"
			f.child(600, f.root(), "-zsh")
			f.child(601, 600, "vim")
		}, "running vim"},
		"a program and no shell":  {func(f *fixture) { f.sys.procs[0].Comm = "less" }, "running less"},
		"a pane with no process":  {func(f *fixture) { f.sys.procs[0].PID = 99999 }, "session unknown"},
		"claude and its server":   {func(f *fixture) { f.occupy("claude"); f.sys.status = "idle"; f.child(600, 500, "gopls") }, ""},
		"claude running a shell":  {func(f *fixture) { f.occupy("claude"); f.sys.status = "idle"; f.child(600, 500, "/bin/zsh") }, "running zsh"},
		"claude, another program": {func(f *fixture) { f.occupy("claude"); f.sys.status = "idle"; f.child(600, 500, "node") }, "running node"},
		"claude beside an editor": {func(f *fixture) { f.occupy("claude"); f.sys.status = "idle"; f.child(600, f.root(), "vim") }, "running vim"},
		"two claudes, one working": {func(f *fixture) {
			f.occupy("claude")
			f.sys.status = "idle" // the record is of 500
			f.child(501, f.root(), "claude")
		}, "session unknown"},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			c.set(f)
			if c.detail == "" {
				f.wantClosed()
			} else if b := f.wantKept(manifest.BlockSession); b.Detail != c.detail {
				t.Errorf("%q, want %q", b.Detail, c.detail)
			}
		})
	}
}

func TestAPaneBayHasNoRecordOfKeepsTheBay(t *testing.T) {
	f := setup(t)
	pane, err := f.tmux.SplitWindow(f.bay.Surfaces[0].Tmux.WindowID, "h", f.path, false)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := f.tmux.GetPanePID(pane)
	if err != nil || pid == f.root() {
		t.Fatal(pid, err)
	}
	f.child(pid, 1, "vim")
	if b := f.wantKept(manifest.BlockSession); b.Detail != "running vim" {
		t.Errorf("%+v", b)
	}
	f.sys.procs[1].Comm = "-zsh"
	f.wantClosed()
}

func (f *fixture) change(do func(b *manifest.Bay)) {
	if err := manifest.LockedUpdate(f.manifest, func(m *manifest.Manifest) error {
		do(m.FindDock("labs").FindBayByID(f.bay.ID))
		return nil
	}); err != nil {
		f.t.Error(err)
	}
}

func TestAWindowBeingStartedKeepsTheBay(t *testing.T) {
	f := setup(t)
	f.change(func(b *manifest.Bay) { b.PendingSurfaces = []manifest.PendingLaunch{{}} })
	f.wantKept(manifest.BlockSession)
}

func TestAWindowAddedDuringThePass(t *testing.T) {
	add := func(b *manifest.Bay) {
		b.Surfaces = append(b.Surfaces, manifest.Surface{ID: 9, Name: "new", Type: manifest.SurfaceTypeAgent})
	}
	pending := func(b *manifest.Bay) { b.PendingSurfaces = []manifest.PendingLaunch{{}} }
	for name, do := range map[string]func(*manifest.Bay){"a window": add, "one being started": pending} {
		for _, at := range []int{2, 3} {
			t.Run(fmt.Sprint(name, at), func(t *testing.T) {
				f := setup(t)
				f.onRead = func(n int) {
					if n == at {
						f.change(do)
					}
				}
				f.c.Run()
				if f.now() == nil || len(f.git.RemovedWorktrees()) > 0 {
					t.Error("the bay was removed")
				}
				// What came before the claim stops the close before it.
				if at == 2 && f.reads != 2 {
					t.Errorf("%d reads of docket's items", f.reads)
				}
			})
		}
	}
}

// An agent started in a later bay while an earlier one is looked at.
func TestSessionsAreReadAnewForEachBay(t *testing.T) {
	f := setup(t)
	f.onRead = func(n int) {
		if n == 2 { // after the first look at the bay's panes
			f.occupy("claude")
			f.sys.status = "busy"
		}
	}
	f.wantKept(manifest.BlockSession)
	// A window the manifest got after the pass began is looked at too.
	f = setup(t)
	f.onRead = func(n int) {
		if n != 1 {
			return
		}
		win, err := f.tmux.NewWindow("labs", "late", f.path)
		if err != nil {
			t.Fatal(err)
		}
		panes, _ := f.tmux.ListPanes(win)
		f.child(panes[0].PID, 1, "vim")
		f.c.Engine.Git = addOnFetch{f.git, func() {
			f.change(func(b *manifest.Bay) {
				b.Surfaces = append(b.Surfaces, manifest.Surface{ID: 9, Name: "late",
					Tmux: &manifest.TmuxAttrs{WindowID: win, PaneID: panes[0].ID}})
			})
		}}
	}
	if b := f.wantKept(manifest.BlockSession); b.Detail != "running vim" {
		t.Errorf("%+v", b)
	}
}

// addOnFetch changes the bay while its commits are being checked.
type addOnFetch struct {
	*git.Mock
	do func()
}

func (a addOnFetch) Fetch(path string) error { a.do(); return a.Mock.Fetch(path) }

func TestAClaimedBayGetsNoWindow(t *testing.T) {
	f := setup(t)
	f.onRead = func(n int) {
		if n == 3 {
			if err := f.eng.SurfaceAdd(engine.SurfaceAddOptions{DockName: "labs", BayName: f.bay.ID, Type: manifest.SurfaceTypeShell}); !errors.Is(err, manifest.ErrBayClosing) {
				t.Errorf("a window was added to a bay being closed: %v", err)
			}
		}
	}
	f.wantClosed()
}

func TestACommitPushedAfterTheCheckStopsTheClose(t *testing.T) {
	f := setup(t)
	f.c.Engine.Git = addOnFetch{f.git, func() { f.git.SetHead(f.path, "later") }}
	f.wantKept(manifest.BlockError)
}

func TestAHomeBayIsNotClosed(t *testing.T) {
	f := setup(t)
	f.change(func(b *manifest.Bay) { b.Type = manifest.BayTypeHome })
	f.c.Run()
	if f.now() == nil || f.now().CloseBlocked != nil {
		t.Errorf("%+v", f.now())
	}
	asked := false
	err := f.eng.CloseForItem(engine.ItemClose{Dock: "labs", Bay: f.bay.ID, Item: "job", Path: f.path,
		Still: func(*manifest.Dock, *manifest.Bay) error {
			asked = true
			return nil
		}})
	if err == nil || asked {
		t.Errorf("CloseForItem went on with a home bay: %v", err)
	}
}

func TestAPRMergedIntoAnotherBranchIsNotMerged(t *testing.T) {
	f := setup(t)
	withPR(f)
	f.git.SetLocalHeadInMergedPR(f.path, "7", true)
	f.git.SetPRState(f.path, "7", "MERGED")
	f.git.SetPRBaseOther(f.path)
	f.wantKept(manifest.BlockCommits)
}

func TestADroppedItemsBranchMustBeOnTheRemoteNow(t *testing.T) {
	f := setup(t)
	dropped := "dropped"
	f.item.Outcome = &dropped
	f.git.SetUnmerged(f.path, 1)
	f.git.SetRemoteGone(f.path)
	f.wantKept(manifest.BlockCommits)
}

func TestABlockedBayIsCheckedLessAndLessOften(t *testing.T) {
	f := setup(t)
	withPR(f)
	f.git.SetPRState(f.path, "7", "OPEN")
	for range 60 {
		f.c.Run()
		f.later += time.Minute
	}
	if n := len(f.git.Calls("Fetch")); n < 4 || n > 9 {
		t.Errorf("%d fetches in an hour", n)
	}
	before := len(f.git.Calls("Fetch"))
	f.git.SetHead(f.path, "other")
	f.c.Run()
	if len(f.git.Calls("Fetch")) != before+1 {
		t.Error("a changed bay is not checked at once")
	}
}

// rollout writes a Codex session file whose last turn events are given.
func (f *fixture) rollout(name, cwd string, written time.Time, source string, events ...string) {
	f.t.Helper()
	dir := filepath.Join(f.sys.home, ".codex", "sessions", "2026", "11", "29")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		f.t.Fatal(err)
	}
	text := fmt.Sprintf(`{"type":"session_meta","payload":{"cwd":%q,"source":%s}}`+"\n", cwd, source)
	for _, e := range events {
		text += fmt.Sprintf(`{"type":"event_msg","payload":{"type":%q}}`+"\n", e)
	}
	p := filepath.Join(dir, name+".jsonl")
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Chtimes(p, written, written); err != nil {
		f.t.Fatal(err)
	}
}

func TestCodex(t *testing.T) {
	const cli, exec, sub = `"cli"`, `"exec"`, `{"subagent":"review"}`
	after := now.Add(time.Minute)
	for name, c := range map[string]struct {
		in     bool // Codex runs in the pane
		set    func(f *fixture)
		detail string
	}{
		"idle":    {true, func(f *fixture) { f.rollout("a", f.path, after, cli, "task_started", "task_complete") }, ""},
		"aborted": {true, func(f *fixture) { f.rollout("a", f.path, after, cli, "task_started", "turn_aborted") }, ""},
		"no turn": {true, func(f *fixture) { f.rollout("a", f.path, after, cli) }, ""},
		"working": {true, func(f *fixture) { f.rollout("a", f.path, after, cli, "task_started") }, "Codex working"},
		"second":  {true, func(f *fixture) { f.rollout("a", f.path, after, cli, "task_started", "task_complete", "task_started") }, "Codex working"},
		"beneath": {true, func(f *fixture) { f.rollout("a", f.path+"/sub", after, cli, "task_started") }, "Codex working"},
		"not newest": {true, func(f *fixture) {
			f.rollout("a", f.path, after, cli, "task_started")
			f.rollout("b", f.path, after.Add(time.Minute), cli, "task_started", "task_complete")
		}, "Codex working"},
		"exec": {true, func(f *fixture) {
			f.rollout("a", f.path, after, exec, "task_started")
			f.rollout("b", f.path, after, cli)
		}, "Codex working"},
		"subagent": {true, func(f *fixture) {
			f.rollout("a", f.path, after, sub, "task_started")
			f.rollout("b", f.path, after, cli)
		}, "Codex working"},
		"no rollout":    {true, func(f *fixture) {}, "Codex unknown"},
		"another place": {true, func(f *fixture) { f.rollout("a", f.path+"-2", after, cli, "task_started") }, "Codex unknown"},
		"only an older": {true, func(f *fixture) { f.rollout("a", f.path, now.Add(-time.Hour), cli, "task_started", "task_complete") }, "Codex unknown"},
		"elsewhere working here": {false, func(f *fixture) {
			f.child(700, 1, "codex")
			f.rollout("a", f.path, after, cli, "task_started")
		}, "Codex working"},
		"cut off before any codex": {false, func(f *fixture) {
			f.child(700, 1, "codex")
			f.rollout("a", f.path, now.Add(-time.Hour), cli, "task_started")
		}, ""},
		"cut off, no codex": {false, func(f *fixture) { f.rollout("a", f.path, after, cli, "task_started") }, ""},
		"idle, running a program": {true, func(f *fixture) {
			f.rollout("a", f.path, after, cli)
			f.child(601, 600, "sleep")
		}, "running sleep"},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			if c.in {
				f.child(600, f.root(), "/usr/local/bin/codex")
			}
			c.set(f)
			if c.detail == "" {
				f.wantClosed()
			} else if b := f.wantKept(manifest.BlockSession); b.Detail != c.detail {
				t.Errorf("%q, want %q", b.Detail, c.detail)
			}
		})
	}
	// A turn that starts after a pass is seen by the next.
	f := setup(t)
	f.child(600, f.root(), "codex")
	f.rollout("a", f.path, after, cli, "task_started")
	f.wantKept(manifest.BlockSession)
	f.rollout("a", f.path, after, cli, "task_started", "task_complete")
	f.wantClosed()
}

func TestRecoverLeavesAClaimedBay(t *testing.T) {
	f := setup(t)
	f.change(func(b *manifest.Bay) { b.ClosingSince = time.Now().Unix() })
	if err := f.tmux.KillWindow(f.bay.Surfaces[0].Tmux.WindowID); err != nil {
		t.Fatal(err)
	}
	f.tmux.Calls = nil
	_, _ = f.eng.DockRecover("labs")
	for _, c := range f.tmux.Calls {
		if c.Method == "NewWindow" && len(c.Args) > 2 && c.Args[2] == f.path {
			t.Errorf("a window was started in a bay being closed: %v", c.Args)
		}
	}
}

// reuse gives the bay's recorded window and pane ids to another window, as
// a tmux server does after it restarts. The other window is in the given
// session and was started in cwd.
func (f *fixture) reuse(sessionName, cwd string) (window string) {
	f.t.Helper()
	if sessionName != "labs" {
		if err := f.tmux.NewSession(sessionName); err != nil {
			f.t.Fatal(err)
		}
	}
	win, err := f.tmux.NewWindow(sessionName, "other", cwd)
	if err != nil {
		f.t.Fatal(err)
	}
	panes, _ := f.tmux.ListPanes(win)
	f.sys.procs = []occupant.Process{{PID: panes[0].PID, PPID: 1, Comm: "-zsh"}}
	f.change(func(b *manifest.Bay) {
		b.Surfaces[0].Tmux.WindowID, b.Surfaces[0].Tmux.PaneID = win, panes[0].ID
	})
	return win
}

func TestReusedWindowIDsAreNotKilled(t *testing.T) {
	for _, c := range []struct{ session, dir string }{{"_docket", "/elsewhere"}, {"labs", "/elsewhere"}, {"_docket", ""}} {
		f := setup(t)
		dir := c.dir
		if dir == "" {
			dir = f.path // another session's window, started in the bay
		}
		win := f.reuse(c.session, dir)
		if b := f.wantKept(manifest.BlockSession); b.Detail != "session unknown" {
			t.Errorf("%+v: %+v", c, b)
		}
		if ok, _ := f.tmux.WindowExists(win); !ok {
			t.Errorf("%+v: another window was killed", c)
		}
	}
	// A window whose recorded pane is gone, and which has another, is not
	// shown to be the bay's.
	f := setup(t)
	win := f.reuse("labs", "/elsewhere")
	f.change(func(b *manifest.Bay) { b.Surfaces[0].Tmux.PaneID = "%999" })
	f.wantKept(manifest.BlockSession)
	if ok, _ := f.tmux.WindowExists(win); !ok {
		t.Error("another window was killed")
	}
}

// A session without the dock's marker is not the dock's.
func TestAWindowInASessionThatIsNotTheDocksIsNotKilled(t *testing.T) {
	f := setup(t)
	if err := f.tmux.SetSessionOption("labs", tmux.SessionIDOption, "another"); err != nil {
		t.Fatal(err)
	}
	f.wantKept(manifest.BlockSession)
}

// swapTmux makes the recorded pane another bay's after n listings.
type swapTmux struct {
	*tmux.Mock
	n       int
	renames int
}

func (s *swapTmux) ListPanes(win string) ([]tmux.Pane, error) {
	s.n--
	panes, err := s.Mock.ListPanes(win)
	if s.n < 0 {
		for i := range panes {
			panes[i].StartPath = "/elsewhere"
		}
	}
	return panes, err
}

func (s *swapTmux) RenameWindow(win, name string) error {
	s.renames++
	return s.Mock.RenameWindow(win, name)
}

// The ids are checked when the bay is first looked at, before it is
// claimed, twice before it is removed, and before the window is killed.
func TestWindowIDsReusedDuringThePass(t *testing.T) {
	for n := range 5 {
		f := setup(t)
		sw := &swapTmux{Mock: f.tmux, n: n}
		f.eng.Panes = panes.Tmux(sw)
		f.c.Run()
		if ok, _ := f.tmux.WindowExists(f.bay.Surfaces[0].Tmux.WindowID); !ok {
			t.Errorf("after %d listings the window was killed", n)
		}
		if removed := len(f.git.RemovedWorktrees()) > 0; removed != (n == 4) {
			t.Errorf("after %d listings: removed %v", n, removed)
		}
	}
	f := setup(t)
	sw := &swapTmux{Mock: f.tmux, n: 100}
	f.eng.Panes = panes.Tmux(sw)
	f.wantClosed()
	if ok, _ := f.tmux.WindowExists(f.bay.Surfaces[0].Tmux.WindowID); ok {
		t.Error("the bay's own window is left")
	}
	if sw.renames > 0 {
		t.Error("cleanup renamed windows")
	}
}

// Only the recorded window's id, or only the pane's, is another's now.
func TestAReusedWindowOrPaneIDAlone(t *testing.T) {
	for name, change := range map[string]func(*manifest.TmuxAttrs){
		"window": func(a *manifest.TmuxAttrs) { a.PaneID = "%999" },
		"pane":   func(a *manifest.TmuxAttrs) { a.WindowID = "@999" },
	} {
		f := setup(t)
		win := f.reuse("_docket", "/elsewhere")
		f.change(func(b *manifest.Bay) { change(b.Surfaces[0].Tmux) })
		if b := f.wantKept(manifest.BlockSession); b.Detail != "session unknown" {
			t.Errorf("%s: %+v", name, b)
		}
		if ok, _ := f.tmux.WindowExists(win); !ok {
			t.Errorf("%s: another window was killed", name)
		}
	}
}

func TestIgnoredFilesKeepTheBay(t *testing.T) {
	found := git.Ignored{Count: 3, Names: []string{".env", "out/ (2)"}, Hash: "x"}
	for _, outcome := range []string{"finished", "dropped"} {
		f := setup(t)
		f.item.Outcome = &outcome
		f.git.SetIgnoredFiles(f.path, found, nil)
		b := f.wantKept(manifest.BlockIgnored)
		if b.Short() != "3 ignored files" || !b.NeedsPerson() || b.IgnoredNames != ".env\nout/ (2)" {
			t.Errorf("%+v", b)
		}
		// Merged or pushed commits leave the ignored files as the reason.
		f.git.SetUnmerged(f.path, 1)
		withPR(f)
		f.git.SetLocalHeadInMergedPR(f.path, "7", true)
		f.wantKept(manifest.BlockIgnored)
		f.git.SetLocalHeadInMergedPR(f.path, "7", false)
		f.git.SetPRState(f.path, "7", "OPEN")
		if outcome == "dropped" {
			f.wantKept(manifest.BlockIgnored)
		}
		f.git.SetLocalHeadInMergedPR(f.path, "7", true)
		f.git.SetIgnoredFiles(f.path, git.Ignored{}, nil)
		f.wantClosed()
	}
	f := setup(t)
	f.git.SetIgnoredFiles(f.path, git.Ignored{}, errors.New("cannot be read"))
	f.wantKept(manifest.BlockError)
	if f.reads != 1 {
		t.Error("the close went on after ignored files could not be read")
	}
	// The content that must not change after the question has them in it.
	f = setup(t)
	m, _ := f.eng.LoadManifest()
	dock := m.FindDock("labs")
	var contents []string
	for _, hash := range []string{"a", "b"} {
		f.git.SetIgnoredFiles(f.path, git.Ignored{Hash: hash}, nil)
		look, err := f.eng.LookAt(dock, dock.FindBayByID(f.bay.ID))
		if err != nil {
			t.Fatal(err)
		}
		contents = append(contents, look.Content)
	}
	if contents[0] == contents[1] {
		t.Error("a change of an ignored file does not change the content")
	}
	// Added after the check, and before the removal.
	for _, at := range []int{2, 3} {
		f := setup(t)
		f.onRead = func(n int) {
			if n == at {
				f.git.SetIgnoredFiles(f.path, found, nil)
			}
		}
		f.wantKept(manifest.BlockError)
	}
	// More names than a reason holds.
	f = setup(t)
	many := git.Ignored{Count: 40}
	for k := range 40 {
		many.Names = append(many.Names, fmt.Sprint("f", k))
	}
	f.git.SetIgnoredFiles(f.path, many, nil)
	if b := f.wantKept(manifest.BlockIgnored); !strings.HasSuffix(b.IgnoredNames, "f29\nand 10 more") {
		t.Errorf("%+v", b)
	}
}

func TestBayignoreComesFromConfig(t *testing.T) {
	yes := true
	for _, trusted := range []bool{false, true} {
		f := setup(t)
		m, _ := f.eng.LoadManifest()
		write := func(dir, text string) {
			if err := os.WriteFile(filepath.Join(dir, config.BayignoreFilename), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		write(m.FindDock("labs").Path, "/fromrepo\n")
		write(f.path, "/frombay\n")
		d := config.DockConfig{Bayignore: []string{"fromdock/"}}
		if trusted {
			d.TrustRepoBayToml = &yes
		}
		f.eng.Config.Docks["labs"] = d
		f.wantClosed()
		args := strings.Join(f.git.Calls("IgnoredFiles")[0].Args, " ")
		if !strings.Contains(args, "fromdock/") || !strings.Contains(args, "node_modules/") ||
			!strings.Contains(args, "/fromrepo") || strings.Contains(args, "frombay") {
			t.Errorf("trusted %v: %s", trusted, args)
		}
	}
}

func TestTheRebuildableKeyKeepsTheBay(t *testing.T) {
	f := setup(t)
	f.eng.Config.Docks["labs"] = config.DockConfig{Rebuildable: []string{"target"}}
	f.wantKept(manifest.BlockError)
	yes := true
	f = setup(t)
	m, _ := f.eng.LoadManifest()
	if err := os.WriteFile(filepath.Join(m.FindDock("labs").Path, config.RepoLocalFilename), []byte(`rebuildable = ["target"]`), 0o644); err != nil {
		t.Fatal(err)
	}
	f.eng.Config.Docks["labs"] = config.DockConfig{TrustRepoBayToml: &yes}
	f.wantKept(manifest.BlockError)
}

func TestTheWaitCountsFromWhenTheBayGotTheItem(t *testing.T) {
	f := setup(t)
	f.change(func(b *manifest.Bay) { b.ItemSince = now.Add(-59 * time.Second).Unix() })
	f.c.Run()
	if f.now() == nil {
		t.Fatal("a bay that was just given the item was closed")
	}
	f.change(func(b *manifest.Bay) { b.ItemSince = now.Add(-60 * time.Second).Unix() })
	f.wantClosed()
	// Setting the item, again or anew, starts the wait.
	f = setup(t)
	before := time.Now().Unix()
	if err := f.eng.BaySetItem("labs", f.bay.ID, "job", nil, false); err != nil || f.now().ItemSince < before {
		t.Errorf("%v %+v", err, f.now())
	}
	bay, err := f.eng.BayNew(engine.BayNewOptions{Dock: "labs", Shell: true, Item: "other"})
	if err != nil || bay.ItemSince < before {
		t.Errorf("%v %+v", err, bay)
	}
}

func TestReclosedWithAnotherOutcomeDuringThePass(t *testing.T) {
	for _, at := range []int{2, 3} {
		for name, change := range map[string]func(i *docket.Item){
			"outcome": func(i *docket.Item) { finished := "finished"; i.Outcome = &finished },
			"time":    func(i *docket.Item) { i.ClosedAt = now.Add(-2 * time.Minute).Format(time.RFC3339) },
		} {
			f := setup(t)
			dropped := "dropped"
			f.item.Outcome = &dropped
			f.onRead = func(n int) {
				if n == at {
					change(&f.item)
				}
			}
			f.c.Run()
			if f.now() == nil || len(f.git.RemovedWorktrees()) > 0 {
				t.Errorf("%s at %d: the bay was removed", name, at)
			}
		}
	}
}

// noPanes is a tmux that cannot be asked for its panes.
type noPanes struct{ *tmux.Mock }

func (noPanes) ListAllPanes() ([]tmux.Pane, error) { return nil, errors.New("no server") }

func TestATmuxThatCannotBeAskedKeepsTheBay(t *testing.T) {
	f := setup(t)
	f.eng.Panes = panes.Tmux(noPanes{f.tmux})
	f.wantKept(manifest.BlockError)
	f = setup(t)
	if err := f.tmux.KillSession("labs"); err != nil {
		t.Fatal(err)
	}
	if b := f.wantKept(manifest.BlockSession); b.Detail != "session unknown" {
		t.Errorf("%+v", b)
	}
	// The dock's session, without the bay's window.
	f = setup(t)
	if _, err := f.tmux.NewWindow("labs", "x", "/elsewhere"); err != nil {
		t.Fatal(err)
	}
	f.change(func(b *manifest.Bay) { b.Surfaces[0].Tmux.WindowID, b.Surfaces[0].Tmux.PaneID = "@999", "%999" })
	f.wantKept(manifest.BlockSession)
	// A bay with no recorded window has none that could be unknown.
	f = setup(t)
	f.change(func(b *manifest.Bay) { b.Surfaces = nil })
	f.wantClosed()
}

func TestAKeptBayCostsLittle(t *testing.T) {
	f := setup(t)
	f.git.SetIgnoredFiles(f.path, git.Ignored{Count: 1, Names: []string{".env"}}, nil)
	ps := &countPS{fakeSystem: f.sys}
	f.c.System = ps
	for range 60 {
		f.c.Run()
		f.later += time.Minute
	}
	if n := len(f.git.Calls("IgnoredFiles")); n > 9 {
		t.Errorf("the ignored files were read %d times in an hour", n)
	}
	if ps.n > 9 {
		t.Errorf("the processes were listed %d times in an hour", ps.n)
	}
}

type countPS struct {
	*fakeSystem
	n int
}

func (c *countPS) Processes() ([]occupant.Process, error) { c.n++; return c.fakeSystem.Processes() }

// A rollout whose size and time are what they were is not read again in the
// first look, and is in the last one.
func TestTheLastLookReadsCodexAnew(t *testing.T) {
	f := setup(t)
	f.child(600, f.root(), "codex")
	at := now.Add(time.Minute)
	f.rollout("a", f.path, at, `"cli"`, "task_started", "turn_aborted")
	if b := f.c.sessions(f.dock(), f.now(), &pass{}); b != nil {
		t.Fatalf("%+v", b)
	}
	// The same size and time: "task_complete" is one letter longer, and
	// "task_started" is as long as "turn_aborted".
	f.rollout("a", f.path, at, `"cli"`, "task_started", "task_started")
	if b := f.c.sessions(f.dock(), f.now(), &pass{}); b != nil {
		t.Fatalf("the file was read again: %+v", b)
	}
	f.c.Run()
	if b := f.now(); b == nil || b.CloseBlocked == nil || b.CloseBlocked.Detail != "Codex working" {
		t.Errorf("%+v", b)
	}
}

func (f *fixture) dock() *manifest.Dock {
	m, err := f.eng.LoadManifest()
	if err != nil {
		f.t.Fatal(err)
	}
	return m.FindDock("labs")
}

// One window is the bay's, and another that it records is not.
func TestOneOfTwoWindowsIsAnothers(t *testing.T) {
	for name, attrs := range map[string]func(win, pane string) manifest.TmuxAttrs{
		"window": func(win, pane string) manifest.TmuxAttrs { return manifest.TmuxAttrs{WindowID: win, PaneID: "%999"} },
		"pane":   func(win, pane string) manifest.TmuxAttrs { return manifest.TmuxAttrs{WindowID: "@999", PaneID: pane} },
	} {
		f := setup(t)
		if err := f.tmux.NewSession("_docket"); err != nil {
			t.Fatal(err)
		}
		win, _ := f.tmux.NewWindow("_docket", "view", "/elsewhere")
		panes, _ := f.tmux.ListPanes(win)
		a := attrs(win, panes[0].ID)
		f.change(func(b *manifest.Bay) {
			b.Surfaces = append(b.Surfaces, manifest.Surface{ID: 9, Name: "more", Tmux: &a})
		})
		if b := f.wantKept(manifest.BlockSession); b.Detail != "session unknown" {
			t.Errorf("%s: %+v", name, b)
		}
	}
	// One that tmux does not have is gone, and the other is looked at.
	f := setup(t)
	f.change(func(b *manifest.Bay) {
		b.Surfaces = append(b.Surfaces, manifest.Surface{ID: 9, Name: "more", Tmux: &manifest.TmuxAttrs{WindowID: "@999", PaneID: "%999"}})
	})
	f.wantClosed()
}

// readsIgnored counts the questions about ignored files that read them.
type readsIgnored struct {
	*git.Mock
	n *int
}

func (r readsIgnored) IgnoredFiles(path string, re git.Except) (git.Ignored, error) {
	if !re.NoHash {
		*r.n++
	}
	return r.Mock.IgnoredFiles(path, re)
}

func TestCleanupReadsNoIgnoredFile(t *testing.T) {
	f := setup(t)
	n := 0
	f.eng.Git = readsIgnored{f.git, &n}
	f.wantClosed()
	if n != 0 {
		t.Errorf("%d times", n)
	}
	f = setup(t)
	f.eng.Git = readsIgnored{f.git, &n}
	if _, err := f.eng.LookAt(f.dock(), f.now()); err != nil || n != 2 {
		t.Errorf("what is shown does not include the content: %d %v", n, err)
	}
}

// onRemove replaces the removal of the worktree.
type onRemove struct {
	*git.Mock
	do func() error
}

func (o onRemove) RemoveWorktree(string, string, bool) error { return o.do() }

func TestAMonitorThatDiesAfterItRemovedTheWorktree(t *testing.T) {
	f := setup(t)
	f.eng.Git = onRemove{f.git, func() error {
		if err := os.RemoveAll(f.path); err != nil {
			t.Fatal(err)
		}
		panic("the monitor dies")
	}}
	func() {
		defer func() { _ = recover() }()
		f.c.Run()
	}()
	f.eng.Git = f.git
	if b := f.now(); b == nil || b.RemovingSince == 0 || b.ClosingSince == 0 {
		t.Fatalf("%+v", b)
	}
	// While the claim holds, the bay is left.
	f.c.Run()
	if f.now() == nil {
		t.Fatal("a claimed bay was closed")
	}
	f.change(func(b *manifest.Bay) { b.ClosingSince -= 1000 })
	f.wantClosed()
	if ok, _ := f.tmux.WindowExists(f.bay.Surfaces[0].Tmux.WindowID); ok {
		t.Error("the window is left")
	}
}

func TestAMissingFolderIsNotTakenForARemovedWorktree(t *testing.T) {
	for name, set := range map[string]func(*fixture){
		"git has it":          func(f *fixture) { f.git.SetWorktreeListed(f.repo(), true, nil) },
		"git cannot be asked": func(f *fixture) { f.git.SetWorktreeListed(f.repo(), false, errors.New("no")) },
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			if err := os.RemoveAll(f.path); err != nil {
				t.Fatal(err)
			}
			f.change(func(b *manifest.Bay) { b.RemovingSince = 1 })
			set(f)
			f.wantKept(manifest.BlockError)
			if ok, _ := f.tmux.WindowExists(f.bay.Surfaces[0].Tmux.WindowID); !ok {
				t.Error("the window was ended")
			}
			// git is asked again immediately before.
			f.git.SetWorktreeListed(f.repo(), false, nil)
			f.onRead = func(int) { f.git.SetWorktreeListed(f.repo(), f.reads > 1, nil) }
			f.wantKept(manifest.BlockError)
			f.onRead = nil
			f.git.SetWorktreeListed(f.repo(), false, nil)
			f.wantClosed()
		})
	}
}

func (f *fixture) repo() string { return filepath.Join(filepath.Dir(f.manifest), "labs") }

// sequence answers each call of a check in turn, the last answer for good.
type sequence struct {
	*git.Mock
	listed []bool
	left   []error
}

func (s *sequence) WorktreeListed(string, string) (bool, error) {
	got := s.listed[0]
	if len(s.listed) > 1 {
		s.listed = s.listed[1:]
	}
	return got, nil
}

func (s *sequence) LeftBehind(path string) ([]string, error) {
	if len(s.left) == 0 {
		return s.Mock.LeftBehind(path)
	}
	got := s.left[0]
	s.left = s.left[1:]
	return nil, got
}

func TestEachLookAsksAgain(t *testing.T) {
	// Before the claim, and immediately before the record is removed.
	for _, listed := range [][]bool{{true, false}, {false, true}} {
		f := setup(t)
		_ = os.RemoveAll(f.path)
		f.change(func(b *manifest.Bay) { b.RemovingSince = 1 })
		f.eng.Git = &sequence{Mock: f.git, listed: listed}
		f.wantKept(manifest.BlockError)
	}
	f := setup(t)
	f.eng.Git = &sequence{Mock: f.git, left: []error{errors.New("no")}}
	f.wantKept(manifest.BlockError)
}

func TestWhatWasLeftBehindKeepsTheBay(t *testing.T) {
	f := setup(t)
	f.git.SetLeftBehind(f.path, []string{"abc1234", "branch feature"}, nil)
	b := f.wantKept(manifest.BlockLeft)
	if b.Left != 2 || b.LeftNames != "abc1234\nbranch feature" || b.Short() != "2 old commits" || !b.NeedsPerson() {
		t.Errorf("%+v", b)
	}
	f = setup(t)
	f.git.SetLeftBehind(f.path, nil, errors.New("no"))
	f.wantKept(manifest.BlockError)
	// Left behind after the check.
	f = setup(t)
	f.onRead = func(n int) {
		if n == 3 {
			f.git.SetLeftBehind(f.path, []string{"abc1234"}, nil)
		}
	}
	f.wantKept(manifest.BlockError)
	// Commits in a merged PR say nothing about what was left behind.
	f = setup(t)
	f.git.SetLeftBehind(f.path, []string{"abc1234"}, nil)
	f.git.SetUnmerged(f.path, 1)
	f.git.SetBranch(f.path, "work")
	f.git.SetPR(f.path, "work", "7")
	f.git.SetLocalHeadInMergedPR(f.path, "7", true)
	f.change(func(b *manifest.Bay) { b.Worktree.Branch = "work" })
	f.wantKept(manifest.BlockLeft)
}

func TestAFailedRemovalIsNotTakenForAnUnfinishedOne(t *testing.T) {
	f := setup(t)
	f.eng.Git = onRemove{f.git, func() error { return errors.New("no") }}
	if b := f.wantKept(manifest.BlockError); b.Detail == "" || f.now().RemovingSince != 0 {
		t.Errorf("%+v", f.now())
	}
}

func TestTheReasonOfAnEmptiedBayLastsThroughAPass(t *testing.T) {
	ignored := git.Ignored{Count: 1, Names: []string{".env"}}
	for _, item := range []string{"job", ""} {
		for name, c := range map[string]struct {
			kind   string
			found  git.Ignored
			pushed int
			want   string
		}{
			"ignored":                           {manifest.BlockIgnored, ignored, 0, manifest.BlockIgnored},
			"ignored and pushed":                {manifest.BlockIgnored, ignored, 1, manifest.BlockIgnored},
			"ignored no longer":                 {manifest.BlockIgnored, git.Ignored{}, 0, ""},
			"ignored no longer, and pushed":     {manifest.BlockIgnored, git.Ignored{}, 1, ""},
			"files no longer, ignored":          {manifest.BlockFiles, ignored, 0, manifest.BlockIgnored},
			"commits that are pushed now":       {manifest.BlockCommits, git.Ignored{}, 1, ""},
			"files no longer, ignored, commits": {manifest.BlockFiles, ignored, 1, manifest.BlockIgnored},
		} {
			f := setup(t)
			f.item.Status, f.item.Cleanup = "open", ""
			f.git.SetIgnoredFiles(f.path, c.found, nil)
			f.git.SetUnmerged(f.path, c.pushed)
			f.change(func(b *manifest.Bay) {
				b.Surfaces, b.Item = nil, item
				b.CloseBlocked = &manifest.CloseBlock{Kind: c.kind, Ignored: 1, IgnoredNames: ".env"}
			})
			f.c.Run()
			b := f.now()
			if b == nil {
				t.Fatalf("%s: the bay was removed", name)
			}
			got := ""
			if b.CloseBlocked != nil {
				got = b.CloseBlocked.Kind
			}
			if got != c.want {
				t.Errorf("%q, %s: %q, want %q", item, name, got, c.want)
			}
		}
	}
}

func TestAWorktreeWithoutAFullLogIsKept(t *testing.T) {
	for _, outcome := range []string{"finished", "dropped"} {
		f := setup(t)
		f.item.Outcome = &outcome
		f.git.SetLeftBehind(f.path, []string{git.NoLog}, nil)
		b := f.wantKept(manifest.BlockLeft)
		if b.Short() != "no log" || b.Left != 0 || b.LeftNames != "" || !b.NoLog || !b.NeedsPerson() {
			t.Errorf("%+v", b)
		}
		// Commits in a merged PR say nothing about what was dropped.
		f = setup(t)
		f.item.Outcome = &outcome
		f.git.SetLeftBehind(f.path, []string{git.NoLog}, nil)
		f.git.SetUnmerged(f.path, 1)
		withPR(f)
		f.git.SetLocalHeadInMergedPR(f.path, "7", true)
		f.wantKept(manifest.BlockLeft)
		f = setup(t)
		f.item.Outcome = &outcome
		f.git.SetLeftBehind(f.path, []string{"abc1234", git.NoLog}, nil)
		if b := f.wantKept(manifest.BlockLeft); b.Short() != "1 old commit" || b.LeftNames != "abc1234" || !b.NoLog {
			t.Errorf("%+v", b)
		}
	}
	// Lost between the check and the removal.
	f := setup(t)
	f.onRead = func(n int) {
		if n == 3 {
			f.git.SetLeftBehind(f.path, []string{git.NoLog}, nil)
		}
	}
	f.wantKept(manifest.BlockError)
}

func TestAnOldCommitReasonOfAnEmptiedBayLasts(t *testing.T) {
	for _, left := range [][]string{{"abc1234"}, {git.NoLog}, nil} {
		f := setup(t)
		f.item.Status, f.item.Cleanup = "open", ""
		f.git.SetLeftBehind(f.path, left, nil)
		f.change(func(b *manifest.Bay) {
			b.Surfaces = nil
			b.CloseBlocked = &manifest.CloseBlock{Kind: manifest.BlockLeft, Left: 1}
		})
		f.c.Run()
		b := f.now()
		if b == nil || (b.CloseBlocked != nil) != (left != nil) {
			t.Errorf("%v: %+v", left, b)
		}
	}
}

func TestAnOperationBegunKeepsTheBay(t *testing.T) {
	f := setup(t)
	f.git.SetDoing(f.path, "rebase")
	if b := f.wantKept(manifest.BlockDoing); b.Short() != "rebase begun" || !b.NeedsPerson() {
		t.Errorf("%+v", b)
	}
	// With commits in a merged PR.
	f = setup(t)
	withPR(f)
	f.git.SetLocalHeadInMergedPR(f.path, "7", true)
	f.git.SetHeld(f.path, false, nil)
	f.git.SetDoing(f.path, "rebase")
	if b := f.wantKept(manifest.BlockDoing); b.Commits != 0 || b.Unheld {
		t.Errorf("%+v", b)
	}
	// Begun between the check and the removal.
	f = setup(t)
	f.onRead = func(n int) {
		if n == 3 {
			f.git.SetDoing(f.path, "merge")
		}
	}
	f.wantKept(manifest.BlockError)
}

// A bay whose panes are not shown to be bay's, as after a tmux restart, is
// kept with a reason that needs the person and says what to do. Git and the
// remote are not asked, and the record is not written again on the next
// pass.
func TestABayWhosePanesAreNotBaysNeedsThePerson(t *testing.T) {
	f := setup(t)
	_ = f.tmux.SetSessionOption("labs", tmux.SessionIDOption, "another")
	_ = f.tmux.SetPaneOption(f.bay.Surfaces[0].Tmux.PaneID, tmux.PaneSurfaceOption, "")
	asked := func() int {
		n := 0
		for _, m := range []string{"UnmergedCommits", "HasUnpushedCommits", "Fetch", "Changes", "LeftBehind", "IgnoredFiles", "PRForBranch"} {
			n += len(f.git.Calls(m))
		}
		return n
	}
	f.c.Run()
	b := f.now()
	if b == nil || b.CloseBlocked == nil || b.CloseBlocked.Kind != manifest.BlockPanes || !b.CloseBlocked.NeedsPerson() ||
		!strings.Contains(b.CloseBlocked.Detail, "`bay recover`") {
		t.Fatalf("%+v", b)
	}
	if n := asked(); n != 0 {
		t.Errorf("git was asked %d times", n)
	}
	before, err := os.Stat(f.manifest)
	if err != nil {
		t.Fatal(err)
	}
	f.later += 10 * time.Second
	f.tmux.Calls = nil
	f.c.Run()
	for _, call := range f.tmux.Calls {
		if call.Method == "GetPaneOption" {
			t.Errorf("the panes were asked about again within a minute: %v", call)
		}
	}
	after, err := os.Stat(f.manifest)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("the record was written again")
	}
}

func TestAnItemClosedInTheListWaitsTenSeconds(t *testing.T) {
	for _, c := range []struct {
		by    *docket.ClosedBy
		after time.Duration
		kept  bool
	}{
		{&docket.ClosedBy{By: "owner", Via: "list"}, 10 * time.Second, true},
		{&docket.ClosedBy{By: "owner", Via: "list"}, 11 * time.Second, false},
		{&docket.ClosedBy{By: "owner"}, 11 * time.Second, true},
		{&docket.ClosedBy{By: "agent", Via: "list"}, 11 * time.Second, true},
		{nil, 11 * time.Second, true},
		{&docket.ClosedBy{By: "agent"}, 61 * time.Second, false},
	} {
		f := setup(t)
		f.item.ClosedBy = c.by
		f.item.ClosedAt = now.Add(-c.after).Format(time.RFC3339)
		f.c.Run()
		if b := f.now(); (b != nil) != c.kept {
			t.Errorf("%+v, %v after the close: kept %v", c.by, c.after, b != nil)
		}
	}
	// The minute after the bay was given the item still holds.
	f := setup(t)
	f.item.ClosedBy = &docket.ClosedBy{By: "owner", Via: "list"}
	f.change(func(b *manifest.Bay) { b.ItemSince = now.Add(-59 * time.Second).Unix() })
	f.c.Run()
	if f.now() == nil {
		t.Error("a bay that was just given the item was closed")
	}
}

// pass runs a pass every 3 seconds for the given time.
func (f *fixture) passes(d time.Duration) {
	for end := f.later + d; f.later < end; f.later += 3 * time.Second {
		f.c.Run()
	}
}

func TestAKeptBayIsLookedAtOnceAMinute(t *testing.T) {
	f := setup(t)
	f.git.SetDirtyFiles(f.path, 3)
	// Looks at 0, 1, 2 and 3 minutes; the checks wait 1, 2 and 4 minutes.
	f.passes(4 * time.Minute)
	if n := len(f.git.Calls("StatusCount")); n < 4 || n > 5 {
		t.Errorf("git status ran %d times in four minutes", n)
	}
	// The files that kept it are cleared: it goes at the next look.
	f.git.SetDirtyFiles(f.path, 0)
	f.passes(LookAgain)
	if f.now() != nil {
		t.Error("the bay stayed after its files were cleared")
	}
	f = setup(t)
	ps := &countPS{fakeSystem: f.sys}
	f.c.System = ps
	f.sys.err = errors.New("no ps")
	f.passes(2 * time.Minute)
	if ps.n < 2 || ps.n > 3 {
		t.Errorf("the processes were listed %d times in two minutes", ps.n)
	}
}

func TestAWorkingSessionIsLookedAtAgain(t *testing.T) {
	for _, c := range []struct {
		by   *docket.ClosedBy
		wait time.Duration // from the end of the turn to the next look
	}{
		{&docket.ClosedBy{By: "owner", Via: "list"}, 3 * time.Second},
		{&docket.ClosedBy{By: "agent"}, LookAgain},
		{nil, LookAgain},
	} {
		f := setup(t)
		f.item.ClosedBy = c.by
		f.occupy("claude")
		f.sys.status = "busy"
		f.c.Run()
		if b := f.now(); b == nil || b.CloseBlocked == nil || b.CloseBlocked.Kind != manifest.BlockSession {
			t.Fatalf("%+v: the bay was not kept for its session", c.by)
		}
		f.later += 3 * time.Second
		f.sys.status = "idle"
		f.passes(c.wait - 3*time.Second)
		if f.now() == nil {
			t.Errorf("%+v: the bay went within %v of the turn's end", c.by, c.wait)
		}
		f.passes(3 * time.Second)
		if f.now() != nil {
			t.Errorf("%+v: the bay stayed %v after the turn's end", c.by, c.wait)
		}
	}
}

func TestAStartingWindowIsLookedAtAgainSoon(t *testing.T) {
	f := setup(t)
	f.item.ClosedBy = &docket.ClosedBy{By: "owner", Via: "list"}
	f.change(func(b *manifest.Bay) { b.PendingSurfaces = []manifest.PendingLaunch{{}} })
	f.c.Run()
	f.change(func(b *manifest.Bay) { b.PendingSurfaces = nil })
	f.later += 3 * time.Second
	f.c.Run()
	if f.now() != nil {
		t.Error("the bay stayed after its window started")
	}
}

func TestAProgramInAPaneIsLookedAtOnceAMinute(t *testing.T) {
	f := setup(t)
	f.item.ClosedBy = &docket.ClosedBy{By: "owner", Via: "list"}
	f.occupy("vim")
	ps := &countPS{fakeSystem: f.sys}
	f.c.System = ps
	f.passes(2 * time.Minute)
	if b := f.now(); b == nil || b.CloseBlocked == nil || b.CloseBlocked.Kind != manifest.BlockSession {
		t.Fatal("the bay was not kept for the program in its pane")
	}
	if ps.n < 2 || ps.n > 3 {
		t.Errorf("the processes were listed %d times in two minutes", ps.n)
	}
}

// closedInList marks the item as closed in the list long enough ago.
func (f *fixture) closedInList() {
	f.item.ClosedBy = &docket.ClosedBy{By: "owner", Via: "list"}
	f.item.ClosedAt = now.Add(f.later - ListWait - time.Second).Format(time.RFC3339)
}

func TestGitIsNotReadWhileTheSessionWorks(t *testing.T) {
	f := setup(t)
	f.closedInList()
	f.occupy("claude")
	f.sys.status = "busy"
	f.passes(time.Minute)
	// Only the first look, before the session was known to work.
	if n, h := len(f.git.Calls("StatusCount")), len(f.git.Calls("Head")); n != 1 || h != 1 {
		t.Errorf("git status ran %d times and rev-parse %d times in a minute of work", n, h)
	}
	f.sys.status = "idle"
	f.passes(3 * time.Second)
	if f.now() != nil {
		t.Error("the bay stayed after the turn ended")
	}
}

func TestAWorkingCodexIsLookedAtAgainSoon(t *testing.T) {
	const cli = `"cli"`
	after := now.Add(time.Minute)
	f := setup(t)
	f.closedInList()
	f.child(600, f.root(), "codex")
	f.rollout("a", f.path, after, cli, "task_started")
	f.c.Run()
	if b := f.now(); b == nil || b.CloseBlocked == nil || b.CloseBlocked.Detail != codexWorking {
		t.Fatalf("not kept for Codex: %+v", b)
	}
	f.later += 3 * time.Second
	f.rollout("a", f.path, after, cli, "task_started", "task_complete")
	f.c.Run()
	if f.now() != nil {
		t.Error("the bay stayed a pass after the Codex turn ended")
	}
}

func TestAnItemClosedAgainIsLookedAtAnew(t *testing.T) {
	f := setup(t)
	f.item.ClosedBy = &docket.ClosedBy{By: "agent"}
	f.occupy("claude")
	f.sys.status = "busy"
	f.c.Run()
	// Reopened and closed again in the list, with the session idle.
	f.later += 20 * time.Second
	f.item.ClosedBy = &docket.ClosedBy{By: "owner", Via: "list"}
	f.item.ClosedAt = now.Add(f.later - ListWait - time.Second).Format(time.RFC3339)
	f.sys.status = "idle"
	f.c.Run()
	if f.now() != nil {
		t.Error("the bay of an item closed again waited for the earlier close's look")
	}
}
