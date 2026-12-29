package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/headless"
	"github.com/commonfabric/bay/internal/manifest"
)

func reviewFolderLock(t *testing.T, dir, path string) *os.File {
	t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	stat := info.Sys().(*syscall.Stat_t)
	locks := filepath.Join(dir, "headless", "folders")
	if err := os.MkdirAll(locks, 0o700); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(filepath.Join(locks, fmt.Sprintf("%d-%d.lock", stat.Dev, stat.Ino)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { file.Close() })
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestHeadlessAutomaticCloseKeepsPending(t *testing.T) {
	defer withZeroGrace()()
	eng, dir := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	lock := reviewFolderLock(t, dir, bay.Path)
	if err := eng.Panes.ClosePane(bay.Surfaces[0].Tmux.PaneID); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	eng.SyncAll()
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("sync waited %s on a running review's lock", elapsed)
	}
	current, err := eng.BayShow("labs", bay.ID)
	if err != nil || current.PendingCloseAt == 0 {
		t.Fatalf("bay did not keep its pending close: %+v, %v", current, err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	eng.SyncAll()
	if _, err := eng.BayShow("labs", bay.ID); err == nil {
		t.Fatal("bay did not close after the review ended")
	}
}

func TestHeadlessBatchCloseSkipsBlockedBay(t *testing.T) {
	for _, mode := range []string{"clean", "all"} {
		t.Run(mode, func(t *testing.T) {
			eng, dir := testEngine(t)
			blocked, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
			if err != nil {
				t.Fatal(err)
			}
			free, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
			if err != nil {
				t.Fatal(err)
			}
			reviewFolderLock(t, dir, blocked.Path)
			for _, dryRun := range []bool{true, false} {
				var closed, skipped []string
				var err error
				if mode == "all" {
					closed, skipped, err = eng.BayCloseAll("labs", true, true, dryRun)
				} else {
					closed, skipped, err = eng.BayCloseClean("labs", true, dryRun)
				}
				if err != nil || !slices.Equal(closed, []string{"labs:" + free.ID}) ||
					len(skipped) != 1 || !strings.HasPrefix(skipped[0], "labs:"+blocked.ID+" (") ||
					!strings.Contains(skipped[0], "a review is running") {
					t.Fatalf("close (dry run %t) closed %v, skipped %v, error %v", dryRun, closed, skipped, err)
				}
			}
			if _, err := eng.BayShow("labs", blocked.ID); err != nil {
				t.Fatalf("blocked bay was removed: %v", err)
			}
			if _, err := eng.BayShow("labs", free.ID); err == nil {
				t.Fatal("unblocked bay was kept")
			}
		})
	}
}

func TestHeadlessCloseIgnoresLockStorageErrors(t *testing.T) {
	eng, dir := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "headless"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := eng.DockClose("labs", true); err != nil {
		t.Fatalf("forced dock close with unusable lock storage returned %v", err)
	}
	if _, err := eng.BayShow("labs", bay.ID); err == nil {
		t.Fatal("forced dock close kept the bay")
	}
}

func TestHeadlessCloseProtectsEmptyWorktreeParent(t *testing.T) {
	eng, dir := testEngine(t)
	for _, protected := range []bool{true, false} {
		bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
		if err != nil {
			t.Fatal(err)
		}
		parent := filepath.Dir(bay.Path)
		var lock *os.File
		if protected {
			lock = reviewFolderLock(t, dir, parent)
		}
		if err := eng.BayClose("labs", bay.ID, true); err != nil {
			t.Fatal(err)
		}
		_, err = os.Stat(parent)
		if protected {
			if err != nil {
				t.Fatalf("parent with a review lock was removed: %v", err)
			}
			if err := lock.Close(); err != nil {
				t.Fatal(err)
			}
		} else if !os.IsNotExist(err) {
			t.Fatalf("empty parent without a review lock was kept: %v", err)
		}
	}
}

func TestHeadlessCloseReportsBayClosedMeanwhile(t *testing.T) {
	eng, _ := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bay.Path, 0o700); err != nil {
		t.Fatal(err)
	}
	first, err := headless.NewStore(eng.manifestPath).BeginClose(bay.Path)
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { result <- eng.BayClose("labs", bay.ID, true) }()
	time.Sleep(300 * time.Millisecond)
	if err := eng.withManifest(func(m *manifest.Manifest) error {
		return m.FindDock("labs").RemoveBay(bay.ID)
	}); err != nil {
		t.Fatal(err)
	}
	first()
	select {
	case err := <-result:
		if !errors.Is(err, ErrBayClosedMeanwhile) {
			t.Fatalf("close of a bay closed meanwhile returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("close did not finish after the other close released the folder")
	}
}

// A close that waits for the close lock decides on what the bay holds once
// it has the lock: a file that appears while it waits stops it, for a close
// the person agreed to and for a plain close alike.
func TestACloseThatWaitsForTheLockChecksAfterIt(t *testing.T) {
	for name, appear := range map[string]func(g *git.Mock, path string){
		"agreed": func(g *git.Mock, path string) { g.SetDirtyFiles(path, 2) },
		"plain": func(g *git.Mock, path string) {
			g.SetIgnoredFiles(path, git.Ignored{Count: 1, Names: []string{"late.log"}}, nil)
		},
	} {
		t.Run(name, func(t *testing.T) {
			eng, _ := testEngine(t)
			bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(bay.Path, 0o755); err != nil {
				t.Fatal(err)
			}
			g := eng.Git.(*git.Mock)
			m, _ := eng.LoadManifest()
			dock := m.FindDock("labs")
			agreed := ""
			if name == "agreed" {
				g.SetDirtyFiles(bay.Path, 1)
				look, err := eng.LookAt(dock, dock.FindBayByID(bay.ID))
				if err != nil {
					t.Fatal(err)
				}
				agreed = look.Content
			}
			lockPath, err := worktreeLockPath(dock.FindBayByID(bay.ID), dock)
			if err != nil {
				t.Fatal(err)
			}
			release, err := headless.NewStore(eng.manifestPath).BeginClose(lockPath)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				if agreed != "" {
					done <- eng.BayCloseApproved("labs", bay.ID, agreed)
				} else {
					done <- eng.BayClose("labs", bay.ID, false)
				}
			}()
			time.Sleep(500 * time.Millisecond)
			g.Change(func() { appear(g, bay.Path) })
			release()
			if err := <-done; err == nil || len(g.RemovedWorktrees()) != 0 {
				t.Errorf("closed what appeared while it waited: %v, %d removed", err, len(g.RemovedWorktrees()))
			}
		})
	}
}

// A dock close, forced or not, finds a review running in any of its bays
// before it closes one, and closes none.
func TestDockCloseWithAReviewInALaterBayClosesNothing(t *testing.T) {
	for _, force := range []bool{false, true} {
		t.Run(fmt.Sprint("force ", force), func(t *testing.T) {
			eng, dir := testEngine(t)
			if _, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true}); err != nil {
				t.Fatal(err)
			}
			later, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
			if err != nil {
				t.Fatal(err)
			}
			reviewFolderLock(t, dir, later.Path)
			record := recordOf(t, eng)
			err = eng.DockClose("labs", force)
			if !errors.Is(err, headless.ErrCloseBlocked) || strings.Contains(err.Error(), "closed ") {
				t.Errorf("DockClose: %v", err)
			}
			if now := recordOf(t, eng); now != record {
				t.Errorf("the record was %s, and after the close %s", record, now)
			}
			if removed := eng.Git.(*git.Mock).RemovedWorktrees(); len(removed) != 0 {
				t.Errorf("worktrees removed: %v", removed)
			}
		})
	}
}
