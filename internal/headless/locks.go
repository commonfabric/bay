package headless

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

var ErrCloseLock = errors.New("could not lock folder for close")

var ErrCloseBlocked = fmt.Errorf("%w: a review is running in this folder or below it (see bay agent ls --all)", ErrCloseLock)

const folderLockTimeout = 2 * time.Second

var errBayClosing = errors.New("the bay is closing")

func folderKey(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%q is not a folder", path)
	}
	stat := info.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%d-%d", stat.Dev, stat.Ino), nil
}

func flock(file *os.File, mode int) error {
	for {
		err := syscall.Flock(int(file.Fd()), mode)
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}

func openLock(path string, flags, mode int, timeout time.Duration) (*os.File, error) {
	file, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	for {
		err := flock(file, mode|syscall.LOCK_NB)
		if err == nil {
			return file, nil
		}
		remaining := time.Until(deadline)
		if !errors.Is(err, syscall.EWOULDBLOCK) || remaining <= 0 {
			file.Close()
			return nil, err
		}
		time.Sleep(min(checkInterval, remaining))
	}
}

func (s Store) folderLockPath(key string) string {
	return filepath.Join(s.root, "folders", key+".lock")
}

func (s Store) lockFolder(key string, mode int, timeout time.Duration) (*os.File, error) {
	path := s.folderLockPath(key)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	return openLock(path, os.O_CREATE|os.O_RDWR, mode, timeout)
}

func closeLockError(path string, err error) error {
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return fmt.Errorf("%s: %w", path, ErrCloseBlocked)
	}
	return fmt.Errorf("%s: %w: %w", path, ErrCloseLock, err)
}

// BeginClose locks a folder until the caller and any inheriting git process
// close the file. A missing folder returns a nil file.
func (s Store) BeginClose(path string) (*os.File, error) {
	return s.beginClose(path, folderLockTimeout)
}

func (s Store) beginClose(path string, timeout time.Duration) (*os.File, error) {
	for {
		key, err := folderKey(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, closeLockError(path, err)
		}
		lock, err := s.lockFolder(key, syscall.LOCK_EX, timeout)
		if err != nil {
			return nil, closeLockError(path, err)
		}
		if current, err := folderKey(path); err == nil && current == key {
			return lock, nil
		}
		lock.Close()
	}
}

// CheckClose probes the close lock without creating a lock file.
func (s Store) CheckClose(path string) error {
	key, err := folderKey(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return closeLockError(path, err)
	}
	lock, err := openLock(s.folderLockPath(key), os.O_RDWR, syscall.LOCK_EX, folderLockTimeout)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return closeLockError(path, err)
	}
	if err := lock.Close(); err != nil {
		return closeLockError(path, err)
	}
	return nil
}

// RemoveEmptyFolder removes a directory only while its close lock is held.
func (s Store) RemoveEmptyFolder(path string) error {
	lock, err := s.beginClose(path, 0)
	if lock == nil {
		return err
	}
	defer lock.Close()
	return os.Remove(path)
}

func (s Store) lockWorktree(path, expected string) (_ string, _ []*os.File, err error) {
	var locks []*os.File
	defer func() {
		if err != nil {
			closeLocks(locks)
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.EWOULDBLOCK) {
				err = errBayClosing
			}
		}
	}()

	physical, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", nil, err
	}
	for dir := physical; ; dir = filepath.Dir(dir) {
		key, err := folderKey(dir)
		if err != nil {
			return "", nil, err
		}
		if dir == physical && key != expected {
			return "", nil, errBayClosing
		}
		lock, err := s.lockFolder(key, syscall.LOCK_SH, folderLockTimeout)
		if err != nil {
			return "", nil, err
		}
		locks = append(locks, lock)
		if filepath.Dir(dir) == dir {
			break
		}
	}
	// Check both the requested folder and the resolved path Codex will use.
	for _, dir := range []string{path, physical} {
		if key, err := folderKey(dir); err != nil || key != expected {
			return "", nil, errBayClosing
		}
	}
	return physical, locks, nil
}

func closeLocks(locks []*os.File) {
	for _, lock := range locks {
		lock.Close()
	}
}
