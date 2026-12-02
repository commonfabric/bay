package engine

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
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
	eng.SyncAll()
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
