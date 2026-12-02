package headless

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestUnpublishedReviewUsesAgeAndRunnerLock(t *testing.T) {
	t.Parallel()
	s := NewStore(filepath.Join(t.TempDir(), "manifest.json"))
	n, dir, err := s.allocate()
	if err != nil {
		t.Fatal(err)
	}
	worktree := t.TempDir()
	key, err := folderKey(worktree)
	if err != nil {
		t.Fatal(err)
	}
	start := Record{Number: n, Created: time.Now().UTC(), Folder: key, BayID: "b1"}
	reviewFiles(dir, &start)
	if err := writeReviewRecord(startupPath(dir), &start); err != nil {
		t.Fatal(err)
	}
	rows, err := s.List("b1", worktree)
	if err != nil || len(rows) != 1 || rows[0].State != Waiting || rows[0].Number != n {
		t.Fatalf("recent unpublished review in scoped list = %+v, %v", rows, err)
	}
	if err := s.Stop(t.Context(), start.ID()); err == nil {
		t.Fatal("stop reported a runner for a newly allocated review")
	}
	if _, err := os.Stat(stopPath(dir)); !os.IsNotExist(err) {
		t.Fatalf("stop left a request for a review with no runner: %v", err)
	}

	start.Created = time.Now().Add(-time.Minute)
	if err := writeReviewRecord(startupPath(dir), &start); err != nil {
		t.Fatal(err)
	}
	lock, err := openLock(runnerLock(dir), os.O_CREATE|os.O_RDWR, syscall.LOCK_EX, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Close() })
	r, err := s.Show(start.ID())
	if err != nil || r.State != Waiting {
		t.Fatalf("old unpublished review with runner lock = %+v, %v", r, err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	r, err = s.Wait(t.Context(), start.ID())
	if err != nil || r.State != BrokenOff || r.Error != "the runner did not start" {
		t.Fatalf("old unpublished review without runner lock = %+v, %v", r, err)
	}
}

func TestWaitLetsRunnerFinishPublishingTerminalRecord(t *testing.T) {
	t.Parallel()
	s := NewStore(filepath.Join(t.TempDir(), "manifest.json"))
	n, dir, err := s.allocate()
	if err != nil {
		t.Fatal(err)
	}
	lock, err := openLock(runnerLock(dir), os.O_CREATE|os.O_RDWR, syscall.LOCK_EX, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Close() })
	r := Record{Number: n, State: Done}
	if err := saveRecord(dir, &r); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Wait(ctx, r.ID()); !errors.Is(err, context.Canceled) {
		t.Fatalf("wait while runner lock is held returned %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if r, err := s.Wait(t.Context(), r.ID()); err != nil || r.State != Done {
		t.Fatalf("wait after publishing terminal record = %+v, %v", r, err)
	}
}
