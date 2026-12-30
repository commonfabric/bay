package git

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// refStore reads the refs of a repository from its files, so that a caller
// that asks often starts no git process. It reads only the "files" format:
// a file for each ref, and packed-refs. Whatever it cannot read for certain
// it reports as not known, and the caller asks git.
type refStore struct {
	gitDir    string // the worktree's own folder, which has its HEAD
	commonDir string // the repository's folder, which has the branches
}

// openRefs finds the ref files of the worktree or checkout at path. ok is
// false when path is not the top of one, or its refs have another format.
func openRefs(path string) (s refStore, ok bool) {
	dot := filepath.Join(path, ".git")
	info, err := os.Stat(dot)
	if err != nil {
		return s, false
	}
	s.gitDir = dot
	if !info.IsDir() {
		data, err := os.ReadFile(dot)
		if err != nil {
			return s, false
		}
		dir, isLink := strings.CutPrefix(strings.TrimRight(string(data), "\r\n"), "gitdir: ")
		if !isLink || dir == "" {
			return s, false
		}
		s.gitDir = under(path, dir)
	}
	s.commonDir = s.gitDir
	switch data, err := os.ReadFile(filepath.Join(s.gitDir, "commondir")); {
	case err == nil:
		s.commonDir = under(s.gitDir, strings.TrimRight(string(data), "\r\n"))
	case !errors.Is(err, fs.ErrNotExist):
		return s, false
	}
	if _, err := os.Lstat(filepath.Join(s.commonDir, "reftable")); !errors.Is(err, fs.ErrNotExist) {
		return s, false
	}
	return s, true
}

// under is path, taken from dir when it is relative.
func under(dir, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(dir, path)
}

// CommonDir returns the folder that the worktrees of one repository share,
// or "" when it cannot be read for path.
func CommonDir(path string) string {
	s, ok := openRefs(path)
	if !ok {
		return ""
	}
	return s.commonDir
}

// head returns the branch HEAD is on, or "" when HEAD is detached.
func (s refStore) head() (branch string, known bool) {
	file := filepath.Join(s.gitDir, "HEAD")
	if info, err := os.Lstat(file); err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return "", false
	}
	value := strings.TrimSpace(string(data))
	if isObjectID(value) {
		return "", true
	}
	return refUnder(value, "refs/heads/")
}

// remoteHead returns the default branch that refs/remotes/origin/HEAD names.
func (s refStore) remoteHead() (branch string, known bool) {
	data, err := os.ReadFile(filepath.Join(s.commonDir, "refs", "remotes", "origin", "HEAD"))
	if err != nil {
		return "", false
	}
	return refUnder(strings.TrimSpace(string(data)), "refs/remotes/origin/")
}

// refUnder returns the rest of the ref that a symbolic ref's file names,
// after prefix. A name that begins with a dot is no branch: a repository in
// another format has one in its HEAD file.
func refUnder(value, prefix string) (rest string, ok bool) {
	ref, symbolic := strings.CutPrefix(value, "ref:")
	rest, within := strings.CutPrefix(strings.TrimSpace(ref), prefix)
	if !symbolic || !within || rest == "" || strings.HasPrefix(rest, ".") {
		return "", false
	}
	return rest, true
}

// isObjectID reports whether v is a full SHA-1 or SHA-256 object ID.
func isObjectID(v string) bool {
	return (len(v) == 40 || len(v) == 64) && strings.Trim(v, "0123456789abcdef") == ""
}

// packedRefs keeps the packed-refs files that were read, by path. The zero
// value is ready to use.
type packedRefs struct {
	mu    sync.Mutex
	files map[string]packedFile
}

type packedFile struct {
	info os.FileInfo
	ids  map[string]string // the object ID of each ref, by its full name
}

// resolve returns the commit of a full ref name, or "" when the repository
// has no such ref. Git writes packed-refs before it removes a ref's own
// file, so the ref's own file is read first.
func (p *packedRefs) resolve(s refStore, ref string) (id string, known bool) {
	data, err := os.ReadFile(filepath.Join(s.commonDir, filepath.FromSlash(ref)))
	if err == nil {
		id = strings.TrimSpace(string(data))
		return id, isObjectID(id)
	}
	if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.EISDIR) && !errors.Is(err, syscall.ENOTDIR) {
		return "", false
	}
	packed, err := p.read(filepath.Join(s.commonDir, "packed-refs"))
	if errors.Is(err, fs.ErrNotExist) {
		return "", true
	}
	if err != nil {
		return "", false
	}
	id, found := packed[ref]
	return id, !found || isObjectID(id)
}

// read returns the refs of a packed-refs file. Git replaces the file as a
// whole, so the refs read before hold while the file is the same one.
func (p *packedRefs) read(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if have, ok := p.files[path]; ok && os.SameFile(have.info, info) &&
		have.info.Size() == info.Size() && have.info.ModTime().Equal(info.ModTime()) {
		return have.ids, nil
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	if p.files == nil {
		p.files = map[string]packedFile{}
	}
	ids := parsePackedRefs(string(data))
	p.files[path] = packedFile{info, ids}
	return ids, nil
}

// parsePackedRefs reads the lines "<object ID> <ref>". A line that begins
// with "#" is a header, and one that begins with "^" has the object that the
// tag of the line before it names.
func parsePackedRefs(data string) map[string]string {
	ids := make(map[string]string, strings.Count(data, "\n"))
	for line := range strings.Lines(data) {
		if line[0] == '#' || line[0] == '^' {
			continue
		}
		if id, ref, ok := strings.Cut(strings.TrimSuffix(line, "\n"), " "); ok {
			ids[ref] = id
		}
	}
	return ids
}

// ancestryKept is how long an answer about two commits is used again. The
// answer changes only when the history that the repository has does, as when
// a shallow clone is deepened.
const ancestryKept = 5 * time.Minute

type ancestryQuestion struct{ commonDir, ancestor, descendant string }

type ancestryAnswer struct {
	is bool
	at time.Time
}

// ancestry keeps git's answers to whether one commit is an ancestor of
// another. The zero value is ready to use.
type ancestry struct {
	mu      sync.Mutex
	answers map[ancestryQuestion]ancestryAnswer
}

func (a *ancestry) get(q ancestryQuestion, now time.Time) (is, ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	answer, ok := a.answers[q]
	return answer.is, ok && now.Sub(answer.at) < ancestryKept
}

func (a *ancestry) put(q ancestryQuestion, is bool, now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.answers == nil {
		a.answers = map[ancestryQuestion]ancestryAnswer{}
	}
	for old, answer := range a.answers {
		if now.Sub(answer.at) >= ancestryKept {
			delete(a.answers, old)
		}
	}
	a.answers[q] = ancestryAnswer{is, now}
}
