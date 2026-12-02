package headless

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// ErrCloseBlocked reports that a round holds the folder or one below it.
var ErrCloseBlocked = errors.New("a headless round is running in this folder or below it (see bay agent ls --all)")

// ErrCloseInProgress reports that another close of the same folder has
// held it for longer than closeWaitLimit.
var ErrCloseInProgress = errors.New("another close of this folder is in progress")

const folderLockTimeout = 2 * time.Second

var closeWaitLimit = 30 * time.Second

var errBayClosing = errors.New("the bay is closing")

var errWriterBusy = errors.New("another implement round is running in this worktree")

var errGitDirChanged = errors.New("the worktree's git folder changed while the round waited")

// gitDirKey returns the worktree's own git folder and its key.
func gitDirKey(worktree string) (string, string, error) {
	gitDir, err := OwnGitDir(worktree)
	if err != nil {
		return "", "", err
	}
	key, err := folderKey(gitDir)
	return gitDir, key, err
}

// SameFolder reports whether two paths name the same folder.
func SameFolder(a, b string) bool {
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	return err == nil && os.SameFile(ai, bi)
}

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

func (s Store) writerLockPath(key string) string {
	return filepath.Join(s.root, "folders", key+".writer")
}

// lockWriter takes the lock of a worktree's own git folder, by the
// folder's key. One implement round holds it at a time.
func (s Store) lockWriter(key string, flags int, timeout time.Duration) (*os.File, error) {
	if flags&os.O_CREATE != 0 {
		if err := os.MkdirAll(filepath.Dir(s.writerLockPath(key)), 0o700); err != nil {
			return nil, err
		}
	}
	file, err := openLock(s.writerLockPath(key), flags, syscall.LOCK_EX, timeout)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil, errWriterBusy
	}
	return file, err
}

// CheckWriter probes for a running implement round without creating a lock file.
func (s Store) CheckWriter(worktree string) error {
	gitDir, err := OwnGitDir(worktree)
	if err != nil {
		return err
	}
	key, err := folderKey(gitDir)
	if err != nil {
		return err
	}
	file, err := s.lockWriter(key, os.O_RDWR, 0)
	closeFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (s Store) lockFolder(key string, mode int, timeout time.Duration) (*os.File, error) {
	path := s.folderLockPath(key)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	for {
		file, err := openLock(path, os.O_CREATE|os.O_RDWR, mode, timeout)
		if err != nil || sameFile(file, path) {
			return file, err
		}
		// A close removed the lock file after this one opened it.
		file.Close()
	}
}

func sameFile(file *os.File, path string) bool {
	held, err := file.Stat()
	if err != nil {
		return false
	}
	current, err := os.Stat(path)
	return err == nil && os.SameFile(held, current)
}

func (s Store) closeMutexPath(key string) string {
	return filepath.Join(s.root, "folders", key+".close")
}

// BeginClose protects a folder that the caller is about to remove. It
// returns ErrCloseBlocked when a running round holds the folder, and
// ErrCloseInProgress when another close has held it for closeWaitLimit.
// Otherwise it returns a release function, never another error: when the
// folder or the lock files cannot be read or made, the close goes on
// without a lock. Closes of the same folder wait for one another. Both locks
// belong to the calling process alone and end with it. Release removes
// the lock files once the folder is gone.
func (s Store) BeginClose(path string) (release func(), err error) {
	for {
		key, err := folderKey(path)
		if err != nil {
			return func() {}, nil
		}
		if err := os.MkdirAll(filepath.Join(s.root, "folders"), 0o700); err != nil {
			return func() {}, nil
		}
		mutex, err := openLock(s.closeMutexPath(key), os.O_CREATE|os.O_RDWR, syscall.LOCK_EX, closeWaitLimit)
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("%s: %w", path, ErrCloseInProgress)
		}
		if err != nil || !sameFile(mutex, s.closeMutexPath(key)) {
			// Without the mutex the close goes on without waiting for
			// other closes of the folder.
			closeFile(mutex)
			mutex = nil
		}
		lock, err := s.lockFolder(key, syscall.LOCK_EX, folderLockTimeout)
		if errors.Is(err, syscall.EWOULDBLOCK) {
			closeFile(mutex)
			return nil, fmt.Errorf("%s: %w", path, ErrCloseBlocked)
		}
		if err != nil {
			lock = nil
		}
		if current, err := folderKey(path); err != nil || current == key {
			return func() {
				if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
					if lock != nil {
						os.Remove(s.folderLockPath(key))
					}
					if mutex != nil {
						os.Remove(s.closeMutexPath(key))
					}
				}
				closeFile(lock)
				closeFile(mutex)
			}, nil
		}
		closeFile(lock)
		closeFile(mutex)
	}
}

func closeFile(file *os.File) {
	if file != nil {
		file.Close()
	}
}

// CheckClose reports ErrCloseInProgress when another close holds the
// folder, and ErrCloseBlocked when a running round does. It waits for
// nothing, creates no lock file, and reports no other error.
func (s Store) CheckClose(path string) error {
	key, err := folderKey(path)
	if err != nil {
		return nil
	}
	mutex, err := openLock(s.closeMutexPath(key), os.O_RDWR, syscall.LOCK_EX, 0)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return fmt.Errorf("%s: %w", path, ErrCloseInProgress)
	}
	closeFile(mutex)
	lock, err := openLock(s.folderLockPath(key), os.O_RDWR, syscall.LOCK_EX, 0)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return fmt.Errorf("%s: %w", path, ErrCloseBlocked)
	}
	closeFile(lock)
	return nil
}

// RemoveEmptyFolder removes an empty folder unless a running round
// holds it.
func (s Store) RemoveEmptyFolder(path string) error {
	if err := s.CheckClose(path); err != nil {
		return err
	}
	release, err := s.BeginClose(path)
	if err != nil {
		return err
	}
	defer release()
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
