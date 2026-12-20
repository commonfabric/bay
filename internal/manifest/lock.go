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

// TryLock is WithLock that does not wait: it returns ErrLocked when another
// holder has the lock.
func TryLock(path string, fn func() error) error {
	return withLock(path, time.Nanosecond, fn)
}

// ErrLocked means that another process held the lock for the whole wait.
var ErrLocked = errors.New("the manifest is locked by another process")

// withLock is WithLock that gives up with ErrLocked after wait. A wait of 0
// has no limit.
func withLock(path string, wait time.Duration, fn func() error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("creating manifest dir: %w", err)
	}
	unlock, err := lockFile(path+".lock", wait)
	if err != nil {
		return fmt.Errorf("acquiring manifest lock: %w", err)
	}
	defer unlock()
	return fn()
}

func lockFile(path string, wait time.Duration) (func(), error) {
	return lockFileHow(path, wait, syscall.LOCK_EX)
}

// lockFileHow takes the lock on the file at path, exclusive or shared as
// how says (syscall.LOCK_EX or LOCK_SH).
func lockFileHow(path string, wait time.Duration, how int) (func(), error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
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
