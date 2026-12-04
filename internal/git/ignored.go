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

// Except says which ignored things may be deleted with a worktree.
type Except struct {
	// Patterns, in gitignore's syntax and relative to the worktree's root,
	// name what may be deleted.
	Patterns []string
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

// maxHashed is the size above which a file's size and time stand for its
// content.
const maxHashed = 64 << 20

// IgnoredFiles finds what git ignores in a worktree, apart from what may be
// deleted. A pattern that matches a folder excepts it only when git tracks
// nothing in it, and when each git repository in it would lose nothing (see
// loses). A submodule that is checked out is counted, because its commits
// may be nowhere else.
func (r *Real) IgnoredFiles(path string, except Except) (Ignored, error) {
	fold, err := gitOutput(path, "config", "--type=bool", "--default=false", "core.ignorecase")
	if err != nil {
		return Ignored{}, err
	}
	ps, err := CompilePatterns(except.Patterns, fold == "true")
	if err != nil {
		return Ignored{}, err
	}
	s := scan{r: r, root: path, top: path, ps: ps, checked: map[string]string{}, hash: sha256.New(), noHash: except.NoHash,
		checkout: except.Checkout, include: except.Include}
	names, err := ignoredNames(path)
	if err != nil {
		return Ignored{}, err
	}
	found, err := s.find(names, except.Files)
	if err != nil {
		return Ignored{}, err
	}
	if !s.noHash {
		found.Hash = hex.EncodeToString(s.hash.Sum(nil))
	}
	return found, nil
}

// find counts what git ignores at the scan's root, given the names git lists
// as ignored there.
func (s *scan) find(names []string, files map[string]string) (Ignored, error) {
	tracked, err := gitOutput(s.root, "ls-files", "-z", "--stage")
	if err != nil {
		return Ignored{}, err
	}
	s.tracked = map[string]bool{}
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
	for _, name := range submodules {
		// A submodule that is not checked out is an empty folder.
		if kids, err := os.ReadDir(filepath.Join(s.root, name)); err == nil && len(kids) > 0 {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	var found Ignored
	for _, name := range names {
		if want, ok := files[name]; ok {
			same, err := s.holds(name, want)
			if err != nil {
				return Ignored{}, err
			}
			if same {
				continue
			}
		}
		s.why = nil
		in, err := s.inExcepted(name)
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
		if dir {
			name = fmt.Sprintf("%s/ (%d)", name, n)
		}
		if len(s.why) > 0 {
			name += ": " + strings.Join(s.why, "; ")
		}
		found.Names = append(found.Names, name)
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

// ignoredNamesInside is ignoredNames for a repository that bay did not
// make. ls-files reads no file's content, so no filter of the
// repository's runs.
func ignoredNamesInside(path string) ([]string, error) {
	out, err := gitOutputRaw(path, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory")
	if err != nil {
		return nil, err
	}
	var names []string
	for name := range strings.SplitSeq(out, "\x00") {
		if name != "" {
			names = append(names, strings.TrimSuffix(name, "/"))
		}
	}
	return names, nil
}

type scan struct {
	r       *Real
	root    string
	top     string // the worktree's root
	prefix  string // the root's path from the worktree's root, with a trailing slash, or ""
	ps      *Patterns
	tracked map[string]bool   // folders git tracks something in
	checked map[string]string // matched folders: why one may not be deleted, or ""
	why     []string          // why matched folders of the name being counted were counted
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

// inExcepted reports whether a path that git lists as ignored may be
// deleted, by itself or by a folder it is in.
func (s *scan) inExcepted(name string) (bool, error) {
	for i := 0; i <= len(name); i++ {
		if i < len(name) && name[i] != '/' {
			continue
		}
		rel := name[:i]
		info, err := os.Lstat(filepath.Join(s.root, rel))
		if err != nil {
			return false, err
		}
		ok, err := s.excepted(rel, info.IsDir())
		if ok || err != nil {
			return ok, err
		}
	}
	return false, nil
}

// excepted reports whether the patterns let a path be deleted, apart from
// the folders it is in.
func (s *scan) excepted(rel string, isDir bool) (bool, error) {
	if !s.ps.MatchHere(s.prefix+filepath.ToSlash(rel), isDir) {
		return false, nil
	}
	if !isDir {
		return true, nil
	}
	if s.tracked[rel] {
		return false, nil
	}
	why, err := s.losesRepository(rel)
	if why != "" {
		s.why = append(s.why, why)
	}
	return why == "" && err == nil, err
}

// losesRepository says why deleting a folder would lose what a git
// repository in it holds, or "" when it would lose nothing.
func (s *scan) losesRepository(dir string) (string, error) {
	if why, ok := s.checked[dir]; ok {
		return why, nil
	}
	why := ""
	err := filepath.WalkDir(filepath.Join(s.root, dir), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !isRepository(p, d) {
			return nil
		}
		repo, err := filepath.Rel(s.root, filepath.Dir(p))
		if err != nil {
			return err
		}
		if lost := s.loses(repo, d); lost != "" {
			why = "the repository " + filepath.ToSlash(repo) + " " + lost
			return fs.SkipAll
		}
		if d.IsDir() {
			return fs.SkipDir
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	s.checked[dir] = why
	return why, nil
}

// loses says what removing a repository would lose, or "" when it would
// lose nothing. It would lose nothing when the repository has no other
// worktree, no operation begun, and a whole log; when every uncommitted
// file in it is one that a pattern naming a path inside the repository
// matches; when what it ignores may be deleted, as the worktree's ignored
// files may; and when each commit that one of its refs, apart from its
// remote branches, or its log holds is on a branch or tag of its remote.
// git runs in it with what its own configuration could start turned off.
func (s *scan) loses(repo string, mark fs.DirEntry) string {
	if mark.Name() != ".git" {
		return "cannot be checked"
	}
	path := filepath.Join(s.root, repo)
	release := guard(path)
	defer release()
	failed := func(err error) string { return "cannot be checked: " + firstLine(err.Error()) }
	// git looks in the folders above one that is not a repository.
	top, err := gitOutput(path, "rev-parse", "--path-format=absolute", "--show-toplevel")
	if err != nil {
		return "cannot be checked"
	}
	if same, err := sameFolder(top, path); err != nil || !same {
		return "cannot be checked"
	}
	worktrees, err := gitOutput(path, "worktree", "list", "--porcelain")
	if err != nil {
		return failed(err)
	}
	if strings.Count("\n"+worktrees, "\nworktree ") > 1 {
		return "has other worktrees"
	}
	doing, err := s.r.Doing(path)
	if err != nil {
		return failed(err)
	}
	if doing != "" {
		return "has a " + doing + " begun"
	}
	changes, err := s.r.Changes(path, "HEAD")
	if err != nil {
		return failed(err)
	}
	inside := s.prefix + filepath.ToSlash(repo)
	for _, name := range changes.Names {
		if !s.ps.MatchInside(inside, name) {
			return "has uncommitted files"
		}
	}
	names, err := ignoredNamesInside(path)
	if err != nil {
		return failed(err)
	}
	sub := scan{r: s.r, root: path, top: s.top, prefix: inside + "/", ps: s.ps, checked: map[string]string{}, noHash: true}
	ignored, err := sub.find(names, nil)
	if err != nil {
		return failed(err)
	}
	if ignored.Count > 0 {
		return "has ignored files that no pattern names: " + strings.Join(ignored.Names[:min(3, len(ignored.Names))], ", ")
	}
	left, err := s.r.LeftBehind(path)
	if err != nil {
		return failed(err)
	}
	if slices.Contains(left, NoLog) {
		return "has no whole log"
	}
	if len(left) > 0 {
		return "has commits that only its log names"
	}
	inBay, err := s.remoteInBay(path)
	if err != nil {
		return failed(err)
	}
	if inBay != "" {
		return "has a remote inside the bay (" + inBay + ")"
	}
	refs, err := gitOutput(path, "for-each-ref", "--format=%(refname) %(objectname) %(objecttype)")
	if err != nil {
		return failed(err)
	}
	var tags map[string]bool
	for _, line := range append([]string{"HEAD"}, strings.Split(refs, "\n")...) {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "refs/remotes/") {
			continue
		}
		ref := fields[0]
		if strings.HasPrefix(ref, "refs/tags/") && len(fields) == 3 {
			if tags == nil {
				if tags, err = remoteTags(path); err != nil {
					return failed(err)
				}
			}
			if tags[ref+" "+fields[1]] {
				continue
			}
			// An annotated tag's own object, with its message, is only here.
			if fields[2] == "tag" {
				return "has a tag its remote does not have (" + strings.TrimPrefix(ref, "refs/") + ")"
			}
		}
		held, err := s.r.Held(path, ref)
		if err != nil {
			return failed(err)
		}
		if !held {
			return "has commits its remote does not hold (" + strings.TrimPrefix(ref, "refs/") + ")"
		}
	}
	return ""
}

// remoteInBay names a remote of the repository at path whose folder is in
// the worktree being checked, which goes with it, or returns "".
func (s *scan) remoteInBay(path string) (string, error) {
	bay, err := filepath.EvalSymlinks(s.top)
	if err != nil {
		return "", err
	}
	remotes, err := gitOutput(path, "remote")
	if err != nil {
		return "", err
	}
	for remote := range strings.FieldsSeq(remotes) {
		urls, err := gitOutput(path, "remote", "get-url", "--all", remote)
		if err != nil {
			return "", err
		}
		for url := range strings.FieldsSeq(urls) {
			dir, ok := localPath(path, url)
			if !ok {
				continue
			}
			if real, err := filepath.EvalSymlinks(dir); err == nil {
				dir = real
			}
			if rel, err := filepath.Rel(bay, dir); err == nil && rel != ".." && !strings.HasPrefix(rel, "../") {
				return remote, nil
			}
		}
	}
	return "", nil
}

// localPath returns the folder that a remote's URL names on this machine,
// as git reads it: a file:// URL, or a path, which may be relative to the
// repository. Anything with a colon before its first slash is a host.
func localPath(repo, url string) (string, bool) {
	if p, ok := strings.CutPrefix(url, "file://"); ok {
		return filepath.Clean(p), true
	}
	colon, slash := strings.Index(url, ":"), strings.Index(url, "/")
	if colon >= 0 && (slash < 0 || colon < slash) {
		return "", false
	}
	if !filepath.IsAbs(url) {
		url = filepath.Join(repo, url)
	}
	return filepath.Clean(url), true
}

// remoteTags lists the tags of a repository's remotes, as "refs/tags/<name>
// <object>".
func remoteTags(path string) (map[string]bool, error) {
	remotes, err := gitOutput(path, "remote")
	if err != nil {
		return nil, err
	}
	tags := map[string]bool{}
	for remote := range strings.FieldsSeq(remotes) {
		out, err := lsRemote(path, remote, "--tags")
		if err != nil {
			return nil, err
		}
		for line := range strings.SplitSeq(out, "\n") {
			if object, ref, ok := strings.Cut(line, "\t"); ok {
				tags[ref+" "+object] = true
			}
		}
	}
	return tags, nil
}

// sameFolder reports whether two paths name the same folder.
func sameFolder(a, b string) (bool, error) {
	ia, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	ib, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	return os.SameFile(ia, ib), nil
}

// firstLine is the first line of a message.
func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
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
				ok, err := s.excepted(rel, true)
				if err != nil {
					return err
				}
				if ok {
					return fs.SkipDir
				}
			}
			return nil
		}
		if p != top {
			ok, err := s.excepted(rel, false)
			if err != nil {
				return err
			}
			if ok {
				return nil
			}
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
