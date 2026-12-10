package backup

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// copyUnderLock copies the folder src to dst while holding the flock on
// lockPath, so that no change that spans several files is copied half
// made. An empty lockPath takes no lock. skip, when not nil, names by
// their path within src the files and folders left out. A file or folder
// that cannot be read is left out, and warn is called with why.
func copyUnderLock(lockPath, src, dst string, skip func(rel string) bool, warn func(string)) error {
	if lockPath != "" {
		unlock, err := flockWait(lockPath, stateLockWait)
		if err != nil {
			return err
		}
		defer unlock()
	}
	return copyTree(src, dst, skip, warn)
}

// flockWait takes the flock on path, waiting up to wait for another
// holder to let it go.
func flockWait(path string, wait time.Duration) (unlock func(), err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(wait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(deadline) {
			f.Close()
			if errors.Is(err, syscall.EWOULDBLOCK) {
				return nil, fmt.Errorf("%s was held for %s", path, wait)
			}
			return nil, err
		}
		time.Sleep(20 * time.Millisecond)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}

// copyTree copies the folder src to dst: folders, regular files with
// their modes and modification times, and symbolic links. Other files are
// left out, and so are files and folders that cannot be read, for which
// warn is called.
func copyTree(src, dst string, skip func(rel string) bool, warn func(string)) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == src {
				return err
			}
			if errors.Is(err, fs.ErrPermission) {
				warn(fmt.Sprintf("not copied: %v", err))
				return filepath.SkipDir
			}
			if errors.Is(err, fs.ErrNotExist) {
				// Removed while the folder was read.
				return nil
			}
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel != "." && skip != nil && skip(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			return os.MkdirAll(target, 0o700)
		case d.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		case d.Type().IsRegular():
			err := copyFile(path, target)
			if errors.Is(err, fs.ErrPermission) {
				warn(fmt.Sprintf("not copied: %v", err))
				return nil
			}
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		return nil
	})
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, fi.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chtimes(dst, fi.ModTime(), fi.ModTime())
}

// moveTree puts every file of the folder src at the same place under dst,
// replacing a file that is there and keeping the files of dst that src
// does not have. It refuses where one holds a file and the other a folder
// at the same path. It moves files where it can, and copies them where src
// and dst are on different disks.
func moveTree(src, dst string) error {
	if _, err := os.Lstat(dst); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.Rename(src, dst); err == nil {
			return nil
		}
	}
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			if fi, err := os.Lstat(target); err == nil && !fi.IsDir() {
				return fmt.Errorf("%s is a file here and a folder in the copy", target)
			}
			mode := fs.FileMode(0o755)
			if fi, err := d.Info(); err == nil {
				mode = fi.Mode().Perm()
			}
			return os.MkdirAll(target, mode)
		}
		if fi, err := os.Lstat(target); err == nil && fi.IsDir() {
			return fmt.Errorf("%s is a folder here and a file in the copy", target)
		}
		if err := os.Rename(path, target); err == nil {
			return nil
		} else if !errors.Is(err, syscall.EXDEV) {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			_ = os.Remove(target)
			return os.Symlink(link, target)
		}
		return copyFile(path, target)
	})
}

// newerFiles returns the files under path, other than those skip names,
// that were changed after t. It stops after limit.
func newerFiles(path string, t time.Time, skip func(rel string) bool, limit int) ([]string, error) {
	var out []string
	err := filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if skip != nil {
			if rel, err := filepath.Rel(path, p); err == nil && rel != "." && skip(rel) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}
		if d.IsDir() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		if fi.ModTime().After(t) {
			out = append(out, p)
			if len(out) >= limit {
				return filepath.SkipAll
			}
		}
		return nil
	})
	return out, err
}
