package git

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
)

// Changes is how a worktree differs from a commit.
type Changes struct {
	// Names are the files that differ, sorted: in the folder, or only in
	// the index.
	Names []string
	// Content names the whole content of the worktree: HEAD, the branch,
	// the index and the files, those that git ignores apart. It is the
	// same only while none of them changes.
	Content string
}

// entry is a file in a tree or in the index.
type entry struct{ mode, hash string }

// onDisk is what a worktree has at a path.
type onDisk struct {
	entry
	missing bool
	err     error
}

// Changes compares the worktree at path with rev. It reads the files
// themselves, so it depends neither on what the index remembers of them, its
// skip-worktree and assume-unchanged flags included, nor on how git status
// is configured. A file that differs from rev's only as git's filters and
// line endings make it when it is checked out does not differ. It also
// answers while a conflict is unresolved.
func (r *Real) Changes(path, rev string) (Changes, error) {
	head, err := r.Head(path)
	if err != nil {
		return Changes{}, err
	}
	branch, err := r.CurrentBranch(path)
	if err != nil {
		return Changes{}, err
	}
	ofHead := rev == "HEAD"
	if ofHead {
		rev = head
	}
	base, err := treeOf(path, rev)
	if err != nil {
		return Changes{}, err
	}
	current := base
	if !ofHead {
		if current, err = treeOf(path, head); err != nil {
			return Changes{}, err
		}
	}
	listed, err := gitOutputRaw(path, "ls-files", "-z", "-v", "-s")
	if err != nil {
		return Changes{}, err
	}
	differ := map[string]bool{}
	index := map[string]entry{}
	var submodules []string
	absent := map[string]bool{} // what a sparse checkout leaves out
	for line := range strings.SplitSeq(listed, "\x00") {
		if line == "" {
			continue
		}
		info, name, ok := strings.Cut(line, "\t")
		f := strings.Fields(info) // tag, mode, object, stage
		if !ok || len(f) != 4 {
			return Changes{}, fmt.Errorf("git ls-files: %q is not understood", line)
		}
		e := entry{f[1], f[2]}
		if f[3] != "0" {
			differ[name] = true
		}
		index[name] = e
		if e.mode == "160000" {
			submodules = append(submodules, name)
		}
		if f[0] == "S" || f[0] == "s" {
			absent[name] = true
		}
		if e != base[name] && (ofHead || e != current[name]) {
			differ[name] = true
		}
	}
	for name := range base {
		if _, ok := index[name]; ok {
			continue
		}
		if _, ok := current[name]; ok {
			differ[name] = true
		}
	}
	others, err := gitOutputRaw(path, "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return Changes{}, err
	}
	var names []string
	reported := map[string]bool{} // folders that are repositories of their own
	for name := range strings.SplitSeq(others, "\x00") {
		if name != "" {
			names = append(names, name)
		}
		if dir, ok := strings.CutSuffix(name, "/"); ok {
			reported[dir] = true
		}
	}
	untracked := slices.Clone(names)
	for name := range base {
		names = append(names, name)
	}
	for name := range index {
		names = append(names, name)
	}
	slices.Sort(names)
	names = slices.Compact(names)

	for _, name := range submodules {
		reported[name] = true
	}
	hidden, err := hiddenFolders(path, reported, untracked)
	if err != nil {
		return Changes{}, err
	}

	disk := make([]onDisk, len(names))
	var wg sync.WaitGroup
	next := make(chan int)
	for range runtime.NumCPU() {
		wg.Go(func() {
			for i := range next {
				disk[i] = readEntry(path, names[i], len(head))
			}
		})
	}
	for i := range names {
		next <- i
	}
	close(next)
	wg.Wait()

	sum := sha256.New()
	fmt.Fprintf(sum, "%q %q %q", head, branch, listed)
	for i, name := range names {
		d := disk[i]
		if d.err != nil {
			return Changes{}, d.err
		}
		fmt.Fprintf(sum, " %q %v %v", name, d.missing, d.entry)
		want, inBase := base[name]
		_, inIndex := index[name]
		switch {
		case d.missing:
			// A submodule that is not checked out, or a file that a sparse
			// checkout leaves out, has nothing here.
			if inBase && want.mode != "160000" && !absent[name] || !inBase && inIndex && !absent[name] {
				differ[name] = true
			}
		case !inBase:
			differ[name] = true
		case d.entry == want:
		case d.mode == want.mode && d.mode != "120000" && d.mode != "160000":
			same, err := asCheckedOut(path, rev, name)
			if err != nil {
				return Changes{}, err
			}
			if !same {
				differ[name] = true
			}
		default:
			differ[name] = true
		}
	}
	for _, name := range hidden {
		content, err := folderHash(filepath.Join(path, name))
		if err != nil {
			return Changes{}, err
		}
		fmt.Fprintf(sum, " hidden %q %s", name, content)
		differ[name] = true
	}
	found := Changes{Content: hex.EncodeToString(sum.Sum(nil))}
	for name := range differ {
		found.Names = append(found.Names, name)
	}
	slices.Sort(found.Names)
	return found, nil
}

// hiddenFolders finds what is named .git, in any case, other than the
// worktree's own, and holds a file. Git lists nothing of it, unless its folder is a repository, which
// is in reported, or is ignored, which leaves it to IgnoredFiles. Where the
// file system does not ignore case, git lists what a folder named .GIT holds.
func hiddenFolders(path string, reported map[string]bool, listed []string) ([]string, error) {
	path, err := filepath.EvalSymlinks(path) // a walk does not follow one
	if err != nil {
		return nil, err
	}
	own, err := os.Lstat(filepath.Join(path, ".git"))
	if err != nil {
		return nil, err
	}
	var found []string
	err = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && p != path {
			return nil // removed while the folder was read
		}
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(path, p)
		if err != nil {
			return err
		}
		if reported[filepath.ToSlash(rel)] && d.IsDir() {
			return fs.SkipDir
		}
		if !strings.EqualFold(d.Name(), ".git") || p == path {
			return nil
		}
		name := filepath.ToSlash(rel)
		if slices.ContainsFunc(listed, func(l string) bool { return l == name || strings.HasPrefix(l, name+"/") }) {
			return nil
		}
		info, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			return nil // removed while the folder was read
		}
		if err != nil {
			return err
		}
		holds := false
		if !os.SameFile(info, own) {
			if holds, err = holdsFile(p); err != nil {
				return err
			}
		}
		if holds {
			found = append(found, name)
		}
		if d.IsDir() {
			return fs.SkipDir
		}
		return nil
	})
	if err != nil || len(found) == 0 {
		return nil, err
	}
	ignored, err := ignoredNames(path)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(found, func(name string) bool {
		return slices.ContainsFunc(ignored, func(dir string) bool { return name == dir || strings.HasPrefix(name, dir+"/") })
	}), nil
}

// holdsFile reports whether p is, or holds, anything but folders.
func holdsFile(p string) (bool, error) {
	found := false
	err := filepath.WalkDir(p, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found, err
}

// treeOf lists the files of a commit.
func treeOf(path, rev string) (map[string]entry, error) {
	out, err := gitOutputRaw(path, "ls-tree", "-r", "-z", "--full-tree", rev)
	if err != nil {
		return nil, err
	}
	files := map[string]entry{}
	for line := range strings.SplitSeq(out, "\x00") {
		if line == "" {
			continue
		}
		info, name, ok := strings.Cut(line, "\t")
		f := strings.Fields(info) // mode, type, object
		if !ok || len(f) != 3 {
			return nil, fmt.Errorf("git ls-tree: %q is not understood", line)
		}
		files[name] = entry{f[0], f[2]}
	}
	return files, nil
}

// readEntry reads what a worktree has at name, as git would name it without
// filters. hashLen is the length of the names of the repository's objects.
func readEntry(root, name string, hashLen int) onDisk {
	p := filepath.Join(root, name)
	info, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return onDisk{missing: true}
	}
	if err != nil {
		return onDisk{err: err}
	}
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		to, err := os.Readlink(p)
		return onDisk{entry: entry{"120000", blobHash(hashLen, []byte(to))}, err: err}
	case info.Mode().IsRegular():
		mode := "100644"
		if info.Mode()&0o100 != 0 {
			mode = "100755"
		}
		sum, err := fileHash(hashLen, p, info.Size())
		return onDisk{entry: entry{mode, sum}, err: err}
	case info.IsDir():
		if _, err := os.Lstat(filepath.Join(p, ".git")); err == nil {
			if head, err := revParse(p, "HEAD"); err == nil && !strings.HasSuffix(name, "/") {
				return onDisk{entry: entry{"160000", head}}
			}
			sum, err := folderHash(p)
			return onDisk{entry: entry{"folder", sum}, err: err}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return onDisk{err: err}
		}
		kids, err := os.ReadDir(p)
		if err != nil || len(kids) == 0 {
			return onDisk{missing: true, err: err}
		}
		return onDisk{entry: entry{"folder", ""}}
	}
	return onDisk{entry: entry{"other", info.Mode().String()}}
}

func newHash(hashLen int) hash.Hash {
	if hashLen == 64 {
		return sha256.New()
	}
	return sha1.New()
}

func blobHash(hashLen int, content []byte) string {
	h := newHash(hashLen)
	fmt.Fprintf(h, "blob %d\x00", len(content))
	h.Write(content)
	return hex.EncodeToString(h.Sum(nil))
}

func fileHash(hashLen int, p string, size int64) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := newHash(hashLen)
	fmt.Fprintf(h, "blob %d\x00", size)
	n, err := io.Copy(h, f)
	if err != nil {
		return "", err
	}
	if n != size {
		return "", fmt.Errorf("%s changed while it was read", p)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// folderHash names the content of a folder that is a repository of its own.
func folderHash(p string) (string, error) {
	sum := sha256.New()
	err := filepath.WalkDir(p, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		fmt.Fprintf(sum, "%q %v ", name, info.Mode())
		if d.Type()&fs.ModeSymlink != 0 {
			to, err := os.Readlink(name)
			fmt.Fprintf(sum, "%q ", to)
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		h, err := fileHash(64, name, info.Size())
		fmt.Fprint(sum, h)
		return err
	})
	return hex.EncodeToString(sum.Sum(nil)), err
}

// asCheckedOut reports whether a file is, to the byte, what git writes when
// it checks the file out of rev. In a repository that guard marked, whose
// filters must not run, it reports false.
func asCheckedOut(path, rev, name string) (bool, error) {
	if _, ok := guarded.Load(path); ok {
		return false, nil
	}
	cmd := localCmd("git", "-C", path, "cat-file", "--filters", rev+":"+name)
	want, err := cmd.Output()
	if err != nil {
		return false, nil // a filter that cannot run says nothing
	}
	got, err := os.ReadFile(filepath.Join(path, name))
	return bytes.Equal(want, got), err
}

// gitOutputRaw is gitOutput without the trimming, and without the features
// that answer from what git remembers of the files.
func gitOutputRaw(path string, args ...string) (string, error) {
	all := append([]string{"--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false", "-C", path}, args...)
	out, err := localCmd("git", all...).Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return string(out), nil
}
