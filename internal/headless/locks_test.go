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
	for _, mode := range []string{"close", "preview", "review"} {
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
				var lock *os.File
				lock, err = s.BeginClose(path)
				if lock != nil {
					lock.Close()
				}
			case "preview":
				err = s.CheckClose(path)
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

func TestCloseLockErrors(t *testing.T) {
	t.Parallel()
	s := NewStore(filepath.Join(t.TempDir(), "manifest.json"))
	path := t.TempDir()
	lock, err := s.BeginClose(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Close() })
	start := time.Now()
	err = s.CheckClose(path)
	if !errors.Is(err, ErrCloseBlocked) || !errors.Is(err, ErrCloseLock) {
		t.Fatalf("preview returned %v, want both close lock errors", err)
	}
	if time.Since(start) < folderLockTimeout {
		t.Fatal("preview returned before its contention timeout")
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}

	key, err := folderKey(path)
	if err != nil {
		t.Fatal(err)
	}
	file := s.folderLockPath(key)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(file, 0o700); err != nil {
		t.Fatal(err)
	}
	_, err = s.BeginClose(path)
	if !errors.Is(err, ErrCloseLock) || errors.Is(err, ErrCloseBlocked) {
		t.Fatalf("close returned %v, want a lock open error", err)
	}
	if err := s.CheckClose(path); !errors.Is(err, ErrCloseLock) || errors.Is(err, ErrCloseBlocked) {
		t.Fatalf("preview returned %v, want a lock open error", err)
	}
}

func TestReviewStoresAreIndependent(t *testing.T) {
	t.Parallel()
	path := t.TempDir()
	for range 2 {
		s := NewStore(filepath.Join(t.TempDir(), "manifest.json"))
		lock, err := s.BeginClose(path)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		number, _, err := s.allocate()
		if number != 1 || err != nil {
			t.Fatalf("first number in store = %d, %v", number, err)
		}
	}
}
