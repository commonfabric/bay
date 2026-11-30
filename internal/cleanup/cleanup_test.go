package cleanup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/manifest/manifesttest"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/commonfabric/bay/internal/tmux"
)

type fakeSystem struct {
	procs  []occupant.Process
	status string
	err    error
}

func (f *fakeSystem) Processes() ([]occupant.Process, error) { return f.procs, f.err }
func (f *fakeSystem) UnixSockets(int) ([]string, error)      { return nil, nil }
func (f *fakeSystem) Getenv(int, string) (string, error)     { return "", nil }
func (f *fakeSystem) HomeDir() (string, error)               { return "/home/u", nil }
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
	eng := engine.New(cfg, filepath.Join(dir, "config.toml"), mp, filepath.Join(dir, "archive.json"), tm, g)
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
	bay, _ = eng.BayShow("labs", bay.ID)
	pid, err := tm.GetPanePID(bay.Surfaces[0].Tmux.PaneID)
	if err != nil {
		t.Fatal(err)
	}
	finished := "finished"
	f := &fixture{t: t, eng: eng, git: g, bay: bay, path: bay.Path, manifest: mp,
		sys: &fakeSystem{procs: []occupant.Process{{PID: pid, PPID: 1, Comm: "-zsh"}}},
		item: docket.Item{Name: "job", Status: "closed", Outcome: &finished, Cleanup: "wanted",
			ClosedAt: now.Add(-5 * time.Minute).Format(time.RFC3339)}}
	f.c = &Cleaner{Engine: eng, System: f.sys, Now: func() time.Time { return now },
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
	if b := f.now(); b != nil {
		f.t.Fatalf("the bay is still there: blocked %+v", b.CloseBlocked)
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

func TestWaitsAMinuteAfterTheClose(t *testing.T) {
	f := setup(t)
	f.item.ClosedAt = now.Add(-60 * time.Second).Format(time.RFC3339)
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
		{"/usr/local/bin/codex", "idle", manifest.BlockSession},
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
			f.wantKept(manifest.BlockError)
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
	for _, c := range []struct {
		home, xdg, state string
		want             bool
	}{
		{"/h", "", "", true},
		{"/h", "/h/.local/share/", "/h/.local/share/docket", true},
		{"/h", "/tmp/x", "", false},
		{"/h", "", "/tmp/x", false},
		{"", "", "", false},
	} {
		if got := Default(c.home, c.xdg, c.state); got != c.want {
			t.Errorf("Default(%q, %q, %q) = %v", c.home, c.xdg, c.state, got)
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
