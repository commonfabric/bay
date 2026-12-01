package headless

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/manifest"
)

var ErrCloseBlocked = errors.New("the bay cannot be closed")

func WorktreePath(path string) string {
	if path == "" {
		return ""
	}
	path = filepath.Clean(config.ExpandPath(path))
	if !filepath.IsAbs(path) {
		return path
	}
	var suffix []string
	for {
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return resolved
		}
		parent := filepath.Dir(path)
		if parent == path {
			return path
		}
		suffix = append(suffix, filepath.Base(path))
		path = parent
	}
}

func (s Store) closeLock(kind, name string, create bool) (*os.File, error) {
	path := filepath.Join(filepath.Dir(s.path), "closing", fmt.Sprintf("%s-%x", kind, sha256.Sum256([]byte(name))))
	return manifest.TryLock(path, create)
}

func (s Store) checkCloseLock(kind, name string) error {
	lock, err := s.closeLock(kind, name, false)
	switch {
	case errors.Is(err, manifest.ErrLocked):
		return fmt.Errorf("%s %q is closing", kind, name)
	case errors.Is(err, os.ErrNotExist):
		return nil
	case err != nil:
		return err
	}
	return lock.Close()
}

// The caller holds the store lock when checking or creating reservations.
func (s Store) checkClosing(dock, worktree string) error {
	if dock != "" {
		if err := s.checkCloseLock("dock", dock); err != nil {
			return err
		}
	}
	for path := worktree; path != ""; path = filepath.Dir(path) {
		if err := s.checkCloseLock("worktree", path); err != nil {
			return err
		}
		if filepath.Dir(path) == path {
			break
		}
	}
	return nil
}

func (s Store) BeginDockClose(dock string) (lock *os.File, err error) {
	err = manifest.WithLock(s.path, func() error {
		lock, err = s.closeLock("dock", dock, true)
		return err
	})
	return lock, err
}

func (s Store) checkClose(worktree string, rs *records, table processTable) error {
	if err := s.checkClosing("", worktree); err != nil {
		return err
	}
	for _, record := range rs.Agents {
		if worktree == "" || !config.IsPathUnder(WorktreePath(record.Worktree), worktree) {
			continue
		}
		for _, round := range record.Rounds {
			round.checkProcesses(table)
			if round.Active() {
				return fmt.Errorf("agent %q has a round in progress; stop it first", record.Name)
			}
		}
	}
	return nil
}

// CheckClose uses the same check as BeginClose for previews.
func (s Store) CheckClose(path string) error {
	return s.reserveClose(path, nil)
}

// BeginClose returns the reservation descriptor for the closer and Git child.
func (s Store) BeginClose(path string) (*os.File, error) {
	var lock *os.File
	err := s.reserveClose(path, &lock)
	return lock, err
}

func (s Store) reserveClose(path string, lock **os.File) error {
	worktree := WorktreePath(path)
	err := s.inspect(func(rs *records, table processTable) error {
		if err := s.checkClose(worktree, rs, table); err != nil {
			return err
		}
		if lock != nil {
			var err error
			*lock, err = s.closeLock("worktree", worktree, true)
			return err
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("%w: %w", ErrCloseBlocked, err)
	}
	return nil
}

// ReleaseClose keeps a completed close successful if closing the descriptor
// reports an error. Git holds its own copy until it exits.
func ReleaseClose(lock *os.File) {
	if err := lock.Close(); err != nil {
		fmt.Fprintf(os.Stderr, "releasing close reservation %s: %v\n", lock.Name(), err)
	}
}
