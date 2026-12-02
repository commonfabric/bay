package headless

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

var ErrCloseBlocked = errors.New("a review is running in this folder or below it (see bay agent ls --all)")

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

func openLock(path string, mode int) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := flock(file, mode|syscall.LOCK_NB); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func (s Store) lockFolder(key string, mode int) (*os.File, error) {
	dir := filepath.Join(s.root, "folders")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return openLock(filepath.Join(dir, key+".lock"), mode)
}

// BeginClose locks a folder until the caller and any inheriting git process
// close the file. A missing folder returns a nil file.
func (s Store) BeginClose(path string) (*os.File, error) {
	for {
		key, err := folderKey(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		lock, err := s.lockFolder(key, syscall.LOCK_EX)
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("%s: %w", path, ErrCloseBlocked)
		}
		if err != nil {
			return nil, err
		}
		if current, err := folderKey(path); err == nil && current == key {
			return lock, nil
		}
		lock.Close()
	}
}

// CheckClose probes the same lock used to remove a worktree.
func (s Store) CheckClose(path string) error {
	lock, err := s.BeginClose(path)
	if lock != nil {
		lock.Close()
	}
	return err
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
		lock, err := s.lockFolder(key, syscall.LOCK_SH)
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
