package headless

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// A snapshot is what bay read from a round's clone after the round:
// the clone's objects, copied as files into a bare repository that bay
// creates, and its refs, reflogs and index, read as files. Once Codex
// has started, bay runs no Git command in the clone, so the clone's
// configuration, attributes and hooks never apply to a command bay
// runs.
type snapshot struct {
	dir string
	// refs maps each ref of the clone, read from packed-refs and the
	// refs folder, to its object ID.
	refs map[string]string
	// head is HEAD's target, such as refs/heads/implement/r1, or empty
	// when HEAD is detached at headID.
	head, headID string
	// tips are object IDs the clone's reflogs and its other worktrees
	// name.
	tips []string
	// index is whether the clone's index was copied.
	index bool
}

// SnapshotDir is the bare repository that holds an implement round's
// commits, as copied from its clone.
func (r Record) SnapshotDir() string { return filepath.Join(filepath.Dir(r.Clone), "snapshot.git") }

func (s *snapshot) git(dir string, args ...string) (string, error) {
	return gitOutput(dir, append([]string{"--git-dir=" + s.dir}, args...)...)
}

// takeSnapshot makes the round's snapshot afresh.
func (r Record) takeSnapshot(dir string) (*snapshot, error) {
	source := filepath.Join(r.Clone, ".git")
	if info, err := os.Lstat(source); err != nil {
		return nil, err
	} else if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a folder", source)
	}
	if _, err := os.Lstat(filepath.Join(source, "reftable")); err == nil {
		return nil, fmt.Errorf("the clone's refs are in the reftable format, which bay does not read")
	}
	objects, err := gitOutput(dir, "--git-dir="+r.Repository, "rev-parse", "--path-format=absolute", "--git-path", "objects")
	if err != nil {
		return nil, err
	}
	format, err := gitOutput(dir, "--git-dir="+r.Repository, "rev-parse", "--show-object-format")
	if err != nil {
		return nil, err
	}
	s := &snapshot{dir: r.SnapshotDir(), refs: map[string]string{}}
	if err := os.RemoveAll(s.dir); err != nil {
		return nil, err
	}
	if _, err := gitOutput(dir, "init", "--quiet", "--bare", "--template=", "--object-format="+format, s.dir); err != nil {
		return nil, err
	}
	if _, err := s.git(dir, "config", "uploadpack.allowAnySHA1InWant", "true"); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(s.dir, "objects", "info"), 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(s.dir, "objects", "info", "alternates"), []byte(objects+"\n"), 0o644); err != nil {
		return nil, err
	}
	if err := copyObjects(filepath.Join(source, "objects"), filepath.Join(s.dir, "objects")); err != nil {
		return nil, fmt.Errorf("copying objects: %w", err)
	}
	if err := s.readRefs(source); err != nil {
		return nil, fmt.Errorf("reading refs: %w", err)
	}
	if err := s.copyIndex(source); err != nil {
		return nil, fmt.Errorf("copying the index: %w", err)
	}
	return s, nil
}

// copyObjects copies the loose objects and the packs of a Git object
// folder. It copies regular files only.
func copyObjects(from, to string) error {
	entries, err := os.ReadDir(from)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		switch {
		case name == "pack" && entry.IsDir():
			packs, err := os.ReadDir(filepath.Join(from, "pack"))
			if err != nil {
				return err
			}
			for _, pack := range packs {
				base, ok := strings.CutSuffix(pack.Name(), ".pack")
				if !ok || !pack.Type().IsRegular() {
					continue
				}
				if err := copyRegular(filepath.Join(from, "pack", base+".pack"), filepath.Join(to, "pack", base+".pack")); err != nil {
					return err
				}
				if err := copyRegular(filepath.Join(from, "pack", base+".idx"), filepath.Join(to, "pack", base+".idx")); err != nil {
					return err
				}
			}
		case len(name) == 2 && isHex(name) && entry.IsDir():
			loose, err := os.ReadDir(filepath.Join(from, name))
			if err != nil {
				return err
			}
			for _, object := range loose {
				if !isHex(object.Name()) || !object.Type().IsRegular() {
					continue
				}
				if err := copyRegular(filepath.Join(from, name, object.Name()), filepath.Join(to, name, object.Name())); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (s *snapshot) readRefs(source string) error {
	packed, err := readRegular(filepath.Join(source, "packed-refs"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for line := range strings.SplitSeq(string(packed), "\n") {
		id, name, ok := strings.Cut(line, " ")
		if ok && isObjectID(id) && strings.HasPrefix(name, "refs/") {
			s.refs[name] = id
		}
	}
	err = walkRegular(source, "refs", func(name string, data []byte) {
		if id := strings.TrimSpace(string(data)); isObjectID(id) {
			s.refs[name] = id
		}
	})
	if err != nil {
		return err
	}
	head, err := readRegular(filepath.Join(source, "HEAD"))
	if err != nil {
		return err
	}
	if target, ok := strings.CutPrefix(strings.TrimSpace(string(head)), "ref: "); ok {
		s.head = target
	} else if id := strings.TrimSpace(string(head)); isObjectID(id) {
		s.headID = id
	}
	addLogs := func(_ string, data []byte) {
		for line := range strings.SplitSeq(string(data), "\n") {
			if fields := strings.Fields(line); len(fields) >= 2 && isObjectID(fields[1]) {
				s.tips = append(s.tips, fields[1])
			}
		}
	}
	if err := walkRegular(source, "logs", addLogs); err != nil {
		return err
	}
	worktrees, err := os.ReadDir(filepath.Join(source, "worktrees"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, worktree := range worktrees {
		if !worktree.IsDir() {
			continue
		}
		dir := filepath.Join("worktrees", worktree.Name())
		if data, err := readRegular(filepath.Join(source, dir, "HEAD")); err == nil {
			if id := strings.TrimSpace(string(data)); isObjectID(id) {
				s.tips = append(s.tips, id)
			}
		}
		if err := walkRegular(source, filepath.Join(dir, "logs"), addLogs); err != nil {
			return err
		}
		err := walkRegular(source, filepath.Join(dir, "refs"), func(_ string, data []byte) {
			if id := strings.TrimSpace(string(data)); isObjectID(id) {
				s.tips = append(s.tips, id)
			}
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// copyIndex copies the clone's index and any shared index files it
// names, for comparing the clone's files with its index.
func (s *snapshot) copyIndex(source string) error {
	entries, err := os.ReadDir(source)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if name != "index" && !strings.HasPrefix(name, "sharedindex.") {
			continue
		}
		if err := copyRegular(filepath.Join(source, name), filepath.Join(s.dir, name)); err != nil {
			return err
		}
		if name == "index" {
			s.index = true
		}
	}
	return nil
}

// walkRegular calls visit with the name, relative to root, and contents
// of each regular file under root/sub. A missing folder has no files.
func walkRegular(root, sub string, visit func(name string, data []byte)) error {
	err := filepath.WalkDir(filepath.Join(root, sub), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		data, err := readRegular(path)
		if err != nil {
			return err
		}
		name, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		visit(filepath.ToSlash(name), data)
		return nil
	})
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// openRegular opens a file for reading only when it is a regular file,
// without following a symbolic link or waiting on a pipe.
func openRegular(path string) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = fmt.Errorf("%s is not a regular file", path)
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func readRegular(path string) ([]byte, error) {
	file, err := openRegular(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(file)
}

func copyRegular(from, to string) error {
	in, err := openRegular(from)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o444)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	return errors.Join(copyErr, out.Close())
}

func isHex(s string) bool {
	_, err := hex.DecodeString(s)
	return err == nil && s != ""
}

func isObjectID(s string) bool { return (len(s) == 40 || len(s) == 64) && isHex(s) }

// commit returns the object ID of a commit that the snapshot holds.
func (s *snapshot) commit(dir, id string) error {
	_, err := s.git(dir, "rev-parse", "--verify", "--quiet", id+"^{commit}")
	return err
}

// strayCommits lists, one per line, the commits that the clone's refs,
// reflogs and HEADs reach, that neither the held commits nor the
// repository's refs reach, and that the repository does not store.
func (s *snapshot) strayCommits(dir, repository string, held ...string) (string, error) {
	repositoryRefs, err := gitOutput(dir, "--git-dir="+repository, "for-each-ref", "--format=%(objectname)")
	if err != nil {
		return "", err
	}
	var input strings.Builder
	for _, id := range s.refs {
		fmt.Fprintln(&input, id)
	}
	for _, id := range s.tips {
		fmt.Fprintln(&input, id)
	}
	if s.headID != "" {
		fmt.Fprintln(&input, s.headID)
	}
	fmt.Fprintln(&input, "--not")
	for _, id := range held {
		fmt.Fprintln(&input, id)
	}
	// A blank line would end Git's reading of its input.
	if repositoryRefs != "" {
		fmt.Fprintln(&input, repositoryRefs)
	}
	ids, err := gitRun(dir, input.String(), "--git-dir="+s.dir, "rev-list", "--ignore-missing", "--stdin")
	if err != nil || ids == "" {
		return "", err
	}
	// The repository may store a commit that no ref of it reaches.
	known, err := gitRun(dir, ids+"\n", "--git-dir="+repository, "cat-file", "--batch-check=%(objectname) %(objecttype)")
	if err != nil {
		return "", err
	}
	var only strings.Builder
	scanner := bufio.NewScanner(strings.NewReader(known))
	for scanner.Scan() {
		if fields := strings.Fields(scanner.Text()); len(fields) == 2 && fields[1] == "missing" {
			fmt.Fprintln(&only, fields[0])
		}
	}
	if only.Len() == 0 {
		return "", nil
	}
	return gitRun(dir, only.String(), "--git-dir="+s.dir, "log", "--oneline", "--no-decorate", "--no-show-signature", "--no-walk=unsorted", "--stdin")
}

// dirty reports whether the clone's files differ from its index, with
// the snapshot's configuration, which the round cannot write.
func (s *snapshot) dirty(dir, clone string) (bool, error) {
	if !s.index {
		return false, fmt.Errorf("the clone has no index")
	}
	head := s.headID
	if head == "" {
		head = s.refs[s.head]
	}
	if head == "" {
		return false, fmt.Errorf("the clone's HEAD names no commit")
	}
	// Staged changes are those between the index and the clone's HEAD.
	if _, err := s.git(dir, "update-ref", "--no-deref", "HEAD", head); err != nil {
		return false, err
	}
	status, err := statusWithoutFilters(func(args ...string) (string, error) {
		return gitOutput(dir, append([]string{"--git-dir=" + s.dir, "--work-tree=" + clone, "-c", "core.bare=false"}, args...)...)
	})
	return status != "", err
}

// gitlinks lists the paths at which the commit records a submodule
// commit that the starting commit does not.
func (s *snapshot) gitlinks(dir, base, commit string) ([]string, error) {
	out, err := s.git(dir, "diff-tree", "-r", "-z", "--no-renames", base, commit)
	if err != nil {
		return nil, err
	}
	var paths []string
	fields := bytes.Split([]byte(out), []byte{0})
	for i := 0; i+1 < len(fields); i += 2 {
		meta := strings.Fields(string(fields[i]))
		if len(meta) == 5 && meta[1] == "160000" && meta[4] != "D" {
			paths = append(paths, string(fields[i+1]))
		}
	}
	return paths, nil
}
