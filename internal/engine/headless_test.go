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
	if err := eng.Tmux.KillPane(bay.Surfaces[0].Tmux.PaneID); err != nil {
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
					!strings.Contains(skipped[0], "a headless round is running") {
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

// The close checks run under the close lock, so a round that ends during
// a close cannot change what they saw. A running round refuses the close
// before any check reads the worktree.
func TestHeadlessCloseTakesItsLockBeforeTheSafetyChecks(t *testing.T) {
	eng, dir := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Branch: "fix/held"})
	if err != nil {
		t.Fatal(err)
	}
	reviewFolderLock(t, dir, bay.Path)
	if err := eng.BayClose("labs", bay.ID, false); !errors.Is(err, headless.ErrCloseBlocked) {
		t.Fatalf("close during a round returned %v", err)
	}
	g := eng.Git.(*git.Mock)
	for _, method := range []string{"IsDirty", "HasUnpushedCommits", "BranchLanded"} {
		if calls := g.Calls(method); len(calls) != 0 {
			t.Errorf("close read the worktree with %s before taking its lock: %v", method, calls)
		}
	}
}
