package docketwrite

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// lockWait is how long a command waits for docket's lock.
var lockWait = 8 * time.Second

// withLock runs fn while it holds the lock that every docket command that
// writes holds.
func withLock(dir string, fn func() error) error {
	err := WithLock(dir, lockWait, fn)
	if errors.Is(err, ErrLocked) {
		return fmt.Errorf("another docket command has held the lock for %s; nothing was changed, try again", lockWait)
	}
	return err
}

// ErrLocked is what WithLock returns when it did not get the lock in time.
var ErrLocked = errors.New("docket's lock is held")

// WithLock runs fn while it holds docket's lock on the folder dir. It waits
// at most wait for the lock, and tries once when wait is 0.
func WithLock(dir string, wait time.Duration, fn func() error) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_WRONLY|os.O_APPEND|os.O_CREATE|syscall.O_NOFOLLOW, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	for deadline := time.Now().Add(wait); ; time.Sleep(20 * time.Millisecond) {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return fn()
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			return fmt.Errorf("docket's lock: %w", err)
		}
		if !time.Now().Before(deadline) {
			return ErrLocked
		}
	}
}

// writeFile replaces a file in one step, and makes its folder.
func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp%d", path, os.Getpid())
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return errors.Join(err, os.RemoveAll(tmp))
	}
	return os.Rename(tmp, path)
}

// encode is the value as JSON with a line break at its end.
func encode(value any, indent string) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", indent)
	err := e.Encode(value)
	return b.Bytes(), err
}

// appendLine adds the value to a file of one JSON value a line.
func appendLine(path string, value any) error {
	data, err := encode(value, "")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE|syscall.O_NOFOLLOW, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}
