package git

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
)

// Ignored is what a worktree holds that git ignores and that cannot be
// made again: removing the worktree loses it.
type Ignored struct {
	Count int      // how many files
	Names []string // what git lists, with the files in each folder counted
	Hash  string   // of the files' names and content
}

// Rebuildable says which ignored things can be made again.
type Rebuildable struct {
	// Dirs are the names of folders that a build or an install makes, at
	// any depth.
	Dirs []string
	// Files are the whole content of files at the worktree's root.
	Files map[string]string
	// Checkout is the checkout that files are copied from into a new
	// worktree, and Include is the name of the file there whose patterns
	// say which. A file of the worktree that is a regular file, that a
	// pattern matches, that git does not track in the checkout, and whose
	// content is that of the checkout's file now, can be copied again.
	Checkout, Include string
	// NoHash leaves the files unread, and Ignored.Hash empty.
	NoHash bool
}

// SubmoduleNote is what the list of ignored files says of a submodule that
// is checked out. Its files are counted, and their content is compared, but
// whether its commits and files are anywhere else is not looked at.
const SubmoduleNote = "a submodule: its own commits and files were not checked"

// maxHashed is the size above which a file's size and time stand for its
// content.
const maxHashed = 64 << 20

// IgnoredFiles finds what git ignores in a worktree, apart from what can be
// made again. A folder with a rebuildable name counts as one only when it
// is a folder, not a symlink, git tracks nothing in it, and it holds no git
// repository. A nested repository, and a submodule that is checked out, are
// counted, because their commits may be nowhere else.
func (r *Real) IgnoredFiles(path string, rebuildable Rebuildable) (Ignored, error) {
	tracked, err := gitOutput(path, "ls-files", "-z", "--stage")
	if err != nil {
		return Ignored{}, err
	}
	s := scan{root: path, dirs: map[string]bool{}, tracked: map[string]bool{}, hash: sha256.New(), noHash: rebuildable.NoHash,
		checkout: rebuildable.Checkout, include: rebuildable.Include}
	for _, name := range rebuildable.Dirs {
		s.dirs[name] = true
	}
	var submodules []string
	for entry := range strings.SplitSeq(tracked, "\x00") {
		info, name, ok := strings.Cut(entry, "\t")
		if !ok {
			continue
		}
		for dir := filepath.Dir(name); dir != "."; dir = filepath.Dir(dir) {
			s.tracked[dir] = true
		}
		if strings.HasPrefix(info, "160000 ") {
			s.tracked[name] = true
			submodules = append(submodules, name)
		}
	}
	names, err := ignoredNames(path)
	if err != nil {
		return Ignored{}, err
	}
	for _, name := range submodules {
		// A submodule that is not checked out is an empty folder.
		if kids, err := os.ReadDir(filepath.Join(path, name)); err == nil && len(kids) > 0 {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	var found Ignored
	for _, name := range names {
		if want, ok := rebuildable.Files[name]; ok {
			same, err := s.holds(name, want)
			if err != nil {
				return Ignored{}, err
			}
			if same {
				continue
			}
		}
		in, err := s.inRebuildable(name)
		if err != nil {
			return Ignored{}, err
		}
		if in {
			continue
		}
		n, dir, err := s.count(name)
		if err != nil {
			return Ignored{}, err
		}
		if n == 0 {
			continue
		}
		found.Count += n
		switch {
		case slices.Contains(submodules, name):
			name += "/ (" + SubmoduleNote + ")"
		case dir:
			name = fmt.Sprintf("%s/ (%d)", name, n)
		}
		found.Names = append(found.Names, name)
	}
	if !s.noHash {
		found.Hash = hex.EncodeToString(s.hash.Sum(nil))
	}
	return found, nil
}

// ignoredNames lists the files and folders that git ignores in a worktree.
func ignoredNames(path string) ([]string, error) {
	out, err := gitOutput(path, "--no-optional-locks", "status", "--porcelain", "-z", "--ignored=matching", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	var names []string
	for entry := range strings.SplitSeq(out, "\x00") {
		if name, ok := strings.CutPrefix(entry, "!! "); ok {
			names = append(names, strings.TrimSuffix(name, "/"))
		}
	}
	return names, nil
}

type scan struct {
	root    string
	dirs    map[string]bool // rebuildable names
	tracked map[string]bool // folders git tracks something in
	hash    hash.Hash
	noHash  bool

	checkout, include string
	copied            map[string]bool // what the patterns match; nil before they are asked
}

// isCopy reports whether a file is the same as the checkout's file that it
// was copied from. The patterns are asked once, and only when the checkout
// has a file of the same name and size.
func (s *scan) isCopy(rel string, d fs.DirEntry) (bool, error) {
	if s.checkout == "" || !d.Type().IsRegular() {
		return false, nil
	}
	src := filepath.Join(s.checkout, rel)
	from, err := os.Lstat(src)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	info, err := d.Info()
	if err != nil {
		return false, err
	}
	// A file is not a copy of itself, as in the checkout.
	if !from.Mode().IsRegular() || from.Size() != info.Size() || os.SameFile(from, info) {
		return false, nil
	}
	if s.copied == nil {
		s.copied = map[string]bool{}
		_, err := os.Stat(filepath.Join(s.checkout, s.include))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
		if err == nil {
			names, err := lsFilesMatching(s.checkout, s.include, "--others")
			if err != nil {
				return false, err
			}
			for _, name := range names {
				s.copied[name] = true
			}
		}
	}
	if !s.copied[filepath.ToSlash(rel)] {
		return false, nil
	}
	return sameContent(src, filepath.Join(s.root, rel))
}

// sameContent reports whether two files hold the same bytes.
func sameContent(a, b string) (bool, error) {
	fa, err := os.Open(a)
	if err != nil {
		return false, err
	}
	defer fa.Close()
	fb, err := os.Open(b)
	if err != nil {
		return false, err
	}
	defer fb.Close()
	var bufA, bufB [64 << 10]byte
	for {
		n, errA := io.ReadFull(fa, bufA[:])
		m, errB := io.ReadFull(fb, bufB[:])
		if n != m || !bytes.Equal(bufA[:n], bufB[:m]) {
			return false, nil
		}
		ended := func(err error) bool { return err == io.EOF || err == io.ErrUnexpectedEOF }
		switch {
		case errA != nil && !ended(errA):
			return false, errA
		case errB != nil && !ended(errB):
			return false, errB
		case errA != nil || errB != nil:
			return errA != nil && errB != nil, nil
		}
	}
}

// holds reports whether a regular file's whole content is want.
func (s *scan) holds(name, want string) (bool, error) {
	info, err := os.Lstat(filepath.Join(s.root, name))
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() != int64(len(want)) {
		return false, nil
	}
	data, err := os.ReadFile(filepath.Join(s.root, name))
	return string(data) == want, err
}

// inRebuildable reports whether name is, or is in, a rebuildable folder.
func (s *scan) inRebuildable(name string) (bool, error) {
	for dir := name; dir != "." && dir != ""; dir = filepath.Dir(dir) {
		if ok, err := s.rebuildable(dir); ok || err != nil {
			return ok, err
		}
	}
	return false, nil
}

// rebuildable reports whether name is a folder that can be made again.
func (s *scan) rebuildable(name string) (bool, error) {
	if !s.dirs[filepath.Base(name)] || s.tracked[name] {
		return false, nil
	}
	info, err := os.Lstat(filepath.Join(s.root, name))
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, nil
	}
	found := false
	err = filepath.WalkDir(filepath.Join(s.root, name), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if isRepository(p, d) {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return !found, err
}

// isRepository reports whether an entry marks its folder as a repository,
// a worktree, or a bare repository.
func isRepository(p string, d fs.DirEntry) bool {
	if strings.EqualFold(d.Name(), ".git") {
		return true
	}
	if d.Name() != "HEAD" || d.IsDir() {
		return false
	}
	for _, kid := range []string{"objects", "refs"} {
		if info, err := os.Stat(filepath.Join(filepath.Dir(p), kid)); err != nil || !info.IsDir() {
			return false
		}
	}
	return true
}

// count counts and hashes the files of name, and says whether it is a folder.
func (s *scan) count(name string) (n int, dir bool, err error) {
	top := filepath.Join(s.root, name)
	err = filepath.WalkDir(top, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(s.root, p)
		if err != nil {
			return err
		}
		if d.IsDir() {
			dir = dir || p == top
			if p != top {
				ok, err := s.rebuildable(rel)
				if err != nil {
					return err
				}
				if ok {
					return fs.SkipDir
				}
			}
			return nil
		}
		same, err := s.isCopy(rel, d)
		if err != nil {
			return err
		}
		if same {
			return nil
		}
		n++
		if s.noHash {
			return nil
		}
		return s.add(p, rel, d)
	})
	return n, dir, err
}

// add adds a file's name and content to the hash.
func (s *scan) add(p, rel string, d fs.DirEntry) error {
	info, err := d.Info()
	if err != nil {
		return err
	}
	fmt.Fprintf(s.hash, "%q %v %d ", rel, info.Mode(), info.Size())
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		to, err := os.Readlink(p)
		if err != nil {
			return err
		}
		fmt.Fprintf(s.hash, "%q\n", to)
	case info.Mode().IsRegular() && info.Size() <= maxHashed:
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		sum := sha256.New()
		if _, err := io.Copy(sum, f); err != nil {
			return err
		}
		fmt.Fprintf(s.hash, "%x\n", sum.Sum(nil))
	default:
		fmt.Fprintf(s.hash, "%d\n", info.ModTime().UnixNano())
	}
	return nil
}
