package headless

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestCheckCloseLeavesMissingLockFileAbsent(t *testing.T) {
	t.Parallel()
	s := NewStore(filepath.Join(t.TempDir(), "manifest.json"))
	path := t.TempDir()
	if err := s.CheckClose(path); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.root, "folders")); !os.IsNotExist(err) {
		t.Fatalf("preview created lock storage: %v", err)
	}
}

func TestFolderLocksRetryShortContention(t *testing.T) {
	for _, mode := range []string{"close", "review"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			s := NewStore(filepath.Join(t.TempDir(), "manifest.json"))
			path := t.TempDir()
			key, err := folderKey(path)
			if err != nil {
				t.Fatal(err)
			}
			held, err := s.lockFolder(key, syscall.LOCK_EX, 0)
			if err != nil {
				t.Fatal(err)
			}
			released := make(chan error, 1)
			time.AfterFunc(150*time.Millisecond, func() { released <- held.Close() })

			switch mode {
			case "close":
				var release func()
				release, err = s.BeginClose(path)
				if release != nil {
					release()
				}
			case "review":
				var locks []*os.File
				_, locks, err = s.lockWorktree(path, key)
				closeLocks(locks)
			}
			if closeErr := <-released; closeErr != nil {
				t.Fatal(closeErr)
			}
			if err != nil {
				t.Fatalf("%s failed on short contention: %v", mode, err)
			}
		})
	}
}

func holdReview(t *testing.T, s Store, path string) func() {
	t.Helper()
	key, err := folderKey(path)
	if err != nil {
		t.Fatal(err)
	}
	_, locks, err := s.lockWorktree(path, key)
	if err != nil {
		t.Fatal(err)
	}
	return func() { closeLocks(locks) }
}

func TestCloseRefusesOnlyForRunningReview(t *testing.T) {
	t.Parallel()
	s := NewStore(filepath.Join(t.TempDir(), "manifest.json"))
	path := t.TempDir()
	stop := holdReview(t, s, path)
	start := time.Now()
	if err := s.CheckClose(path); !errors.Is(err, ErrCloseBlocked) {
		t.Fatalf("preview during a review returned %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("preview waited on the lock")
	}
	if _, err := s.BeginClose(path); !errors.Is(err, ErrCloseBlocked) {
		t.Fatalf("close during a review returned %v", err)
	}
	stop()
	release, err := s.BeginClose(path)
	if err != nil {
		t.Fatal(err)
	}
	release()
}

func TestCloseGoesOnWithoutLockStorage(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s := NewStore(filepath.Join(dir, "manifest.json"))
	if err := os.WriteFile(filepath.Join(dir, "headless"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	release, err := s.BeginClose(t.TempDir())
	if err != nil {
		t.Fatalf("close with unusable lock storage returned %v", err)
	}
	release()

	s = NewStore(filepath.Join(t.TempDir(), "manifest.json"))
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{file, filepath.Join(t.TempDir(), "missing")} {
		release, err := s.BeginClose(path)
		if err != nil {
			t.Fatalf("close of %s returned %v", path, err)
		}
		release()
		if err := s.CheckClose(path); err != nil {
			t.Fatalf("preview of %s returned %v", path, err)
		}
	}
}

func TestClosesOfOneFolderWaitForEachOther(t *testing.T) {
	t.Parallel()
	s := NewStore(filepath.Join(t.TempDir(), "manifest.json"))
	path := t.TempDir()
	release, err := s.BeginClose(path)
	if err != nil {
		t.Fatal(err)
	}
	second := make(chan error, 1)
	go func() {
		release, err := s.BeginClose(path)
		if err == nil {
			release()
		}
		second <- err
	}()
	time.Sleep(folderLockTimeout + 500*time.Millisecond)
	select {
	case err := <-second:
		t.Fatalf("second close finished while the first held the folder: %v", err)
	default:
	}
	release()
	select {
	case err := <-second:
		if err != nil {
			t.Fatalf("second close returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("second close did not finish after the first released")
	}
}

func TestCloseRemovesLockFilesOfRemovedFolder(t *testing.T) {
	t.Parallel()
	s := NewStore(filepath.Join(t.TempDir(), "manifest.json"))
	path := filepath.Join(t.TempDir(), "worktree")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	key, err := folderKey(path)
	if err != nil {
		t.Fatal(err)
	}
	release, err := s.BeginClose(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.writerLockPath(key), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	release()
	for _, file := range []string{s.folderLockPath(key), s.writerLockPath(key), s.closeMutexPath(key)} {
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Fatalf("lock file %s left after its folder was removed: %v", file, err)
		}
	}
}

func TestReviewStoresAreIndependent(t *testing.T) {
	t.Parallel()
	path := t.TempDir()
	for range 2 {
		s := NewStore(filepath.Join(t.TempDir(), "manifest.json"))
		release, err := s.BeginClose(path)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		number, _, err := s.allocate()
		if number != 1 || err != nil {
			t.Fatalf("first number in store = %d, %v", number, err)
		}
	}
}

func TestCloseWaitIsBounded(t *testing.T) {
	limit := closeWaitLimit
	closeWaitLimit = 300 * time.Millisecond
	t.Cleanup(func() { closeWaitLimit = limit })
	s := NewStore(filepath.Join(t.TempDir(), "manifest.json"))
	path := t.TempDir()
	release, err := s.BeginClose(path)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := s.CheckClose(path); !errors.Is(err, ErrCloseInProgress) || errors.Is(err, ErrCloseBlocked) {
		t.Fatalf("preview during another close returned %v", err)
	}
	start := time.Now()
	if _, err := s.BeginClose(path); !errors.Is(err, ErrCloseInProgress) {
		t.Fatalf("second close returned %v", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("second close waited %s", elapsed)
	}
}
