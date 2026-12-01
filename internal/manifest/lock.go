package manifest

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// WithLock runs fn while holding the manifest's process-wide file lock.
func WithLock(path string, fn func() error) error {
	return withLock(path, 0, fn)
}

// WithExistingLock takes a lock without creating its file or directory.
func WithExistingLock(path string, fn func() error) error {
	return withFileLock(path, 0, os.O_RDWR, fn)
}

// ErrLocked means that another process held the lock for the whole wait.
var ErrLocked = errors.New("the manifest is locked by another process")

// withLock is WithLock that gives up with ErrLocked after wait. A wait of 0
// has no limit.
func withLock(path string, wait time.Duration, fn func() error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("creating manifest dir: %w", err)
	}
	return withFileLock(path, wait, os.O_CREATE|os.O_RDWR, fn)
}

func withFileLock(path string, wait time.Duration, flags int, fn func() error) error {
	unlock, err := lockFile(path+".lock", wait, flags)
	if err != nil {
		return fmt.Errorf("acquiring manifest lock: %w", err)
	}
	defer unlock()
	return fn()
}

func lockFile(path string, wait time.Duration, flags int) (func(), error) {
	f, err := os.OpenFile(path, flags, 0o644)
	if err != nil {
		return nil, err
	}
	how := syscall.LOCK_EX
	if wait > 0 {
		how |= syscall.LOCK_NB
	}
	deadline := time.Now().Add(wait)
	for err = syscall.Flock(int(f.Fd()), how); err != nil; err = syscall.Flock(int(f.Fd()), how) {
		if wait > 0 && errors.Is(err, syscall.EWOULDBLOCK) {
			if time.Now().Before(deadline) {
				time.Sleep(20 * time.Millisecond)
				continue
			}
			err = ErrLocked
		}
		f.Close()
		return nil, err
	}
	return func() {
		syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}

// TryLock returns a held exclusive lock. Close the file to release it,
// including when its descriptor is inherited by a child.
func TryLock(path string, create bool) (*os.File, error) {
	flags := os.O_RDWR
	if create {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
		flags |= os.O_CREATE
	}
	f, err := os.OpenFile(path+".lock", flags, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrLocked
		}
		return nil, err
	}
	return f, nil
}
