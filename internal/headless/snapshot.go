package headless

import (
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
	"time"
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
	limit *copyLimit
}

// Limits on what a snapshot copies: a round writes its clone's files,
// and a file can be far larger than the disk space it takes.
const (
	// A snapshot copies at most twice the size of the repository's
	// object folder, within these bounds, and leaves the larger of
	// freeMargin and freeShare of the disk free.
	snapshotMin     = 64 << 20
	snapshotMax     = 1 << 30
	freeMargin      = 10 << 30
	freeShare       = 0.05
	snapshotTime    = 10 * time.Minute
	refFileBytes    = 64 << 20
	sparseMinBlocks = 1 << 20
)

// copyLimit counts the bytes a snapshot has read and copied, against a
// total and a deadline.
type copyLimit struct {
	left     int64
	deadline time.Time
}

// newCopyLimit sets the limit for a snapshot written to folder, of a
// repository whose object folder is objects.
func newCopyLimit(folder, objects string) (*copyLimit, error) {
	var size int64
	err := filepath.WalkDir(objects, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		info, err := entry.Info()
		if err == nil {
			size += info.Size()
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("measuring the repository's objects: %w", err)
	}
	left := min(max(2*size, snapshotMin), snapshotMax)
	spare, err := spareSpace(folder)
	if err != nil {
		return nil, err
	}
	return &copyLimit{left: min(left, spare), deadline: time.Now().Add(snapshotTime)}, nil
}

// spareSpace is how many bytes may be written to the disk that holds
// folder while the larger of freeMargin and freeShare of it stays free.
// It fails when there are none.
func spareSpace(folder string) (int64, error) {
	var disk syscall.Statfs_t
	if err := syscall.Statfs(folder, &disk); err != nil {
		return 0, err
	}
	free := int64(disk.Bavail) * int64(disk.Bsize)
	margin := max(int64(freeMargin), int64(freeShare*float64(disk.Blocks)*float64(disk.Bsize)))
	if free-margin <= 0 {
		return 0, fmt.Errorf("the disk holding %s has %d bytes free, and bay leaves %d free", folder, free, margin)
	}
	return free - margin, nil
}

// open opens a regular file for reading, without following a symbolic
// link or waiting on a pipe. It refuses a file larger than max or than
// what is left of the total, and a file of more than a megabyte that
// takes less than half its size on disk.
func (l *copyLimit) open(path string, max int64) (*os.File, error) {
	if time.Now().After(l.deadline) {
		return nil, fmt.Errorf("copying took longer than %s", snapshotTime)
	}
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	switch {
	case err != nil:
	case !info.Mode().IsRegular():
		err = fmt.Errorf("%s is not a regular file", path)
	case info.Size() > max || info.Size() > l.left:
		err = fmt.Errorf("%s is %d bytes, more than bay copies", path, info.Size())
	case info.Size() >= sparseMinBlocks:
		if stat, ok := info.Sys().(*syscall.Stat_t); ok && stat.Blocks*512 < info.Size()/2 {
			err = fmt.Errorf("%s is %d bytes but takes %d on disk", path, info.Size(), stat.Blocks*512)
		}
	}
	if err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

// reader reads at most what is left of the total, and fails once the
// deadline has passed.
type limitedReader struct {
	file  *os.File
	limit *copyLimit
}

func (r limitedReader) Read(p []byte) (int, error) {
	if time.Now().After(r.limit.deadline) {
		return 0, fmt.Errorf("copying took longer than %s", snapshotTime)
	}
	if r.limit.left <= 0 {
		return 0, fmt.Errorf("the clone's files are more than bay copies")
	}
	if int64(len(p)) > r.limit.left {
		p = p[:r.limit.left]
	}
	n, err := r.file.Read(p)
	r.limit.left -= int64(n)
	return n, err
}

func (l *copyLimit) read(path string) ([]byte, error) {
	file, err := l.open(path, refFileBytes)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(limitedReader{file, l})
}

func (l *copyLimit) copy(from, to string) error {
	in, err := l.open(from, l.left)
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
	_, copyErr := io.Copy(out, limitedReader{in, l})
	return errors.Join(copyErr, out.Close())
}

// SnapshotDir is the bare repository that holds an implement round's
// commits, as copied from its clone.
func (r Record) SnapshotDir() string { return filepath.Join(filepath.Dir(r.Clone), "snapshot.git") }

// snapshotPath is the round's snapshot, or the earlier one that keep
// moved aside when keep did not finish.
func (r Record) snapshotPath() string {
	final := r.SnapshotDir()
	if _, err := os.Stat(final); errors.Is(err, os.ErrNotExist) {
		if _, err := os.Stat(final + ".old"); err == nil {
			return final + ".old"
		}
	}
	return final
}

// tidySnapshots removes what an earlier snapshot left when its process
// ended part way: temporary snapshots, and an earlier snapshot moved
// aside, which goes back into place when no snapshot replaced it. The
// caller holds the round's runner lock.
func (r Record) tidySnapshots() error {
	round := filepath.Dir(r.Clone)
	entries, err := os.ReadDir(round)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, "snapshot-") && strings.HasSuffix(name, ".git") {
			if err := os.RemoveAll(filepath.Join(round, name)); err != nil {
				return err
			}
		}
	}
	final := r.SnapshotDir()
	if r.snapshotPath() != final {
		return os.Rename(final+".old", final)
	}
	return os.RemoveAll(final + ".old")
}

func (s *snapshot) git(dir string, args ...string) (string, error) {
	return gitOutput(dir, append([]string{"--git-dir=" + s.dir}, args...)...)
}

// takeSnapshot makes a new snapshot of the round's clone in a temporary
// folder beside the round's snapshot. keep moves it into place.
func (r Record) takeSnapshot(dir string) (*snapshot, error) { return r.readClone(dir, true) }

// borrowSnapshot is takeSnapshot, except that the snapshot reads the
// clone's objects where they are. It needs little disk space and lasts no
// longer than the clone, so it is not kept.
func (r Record) borrowSnapshot(dir string) (*snapshot, error) { return r.readClone(dir, false) }

func (r Record) readClone(dir string, copyObjects bool) (s *snapshot, err error) {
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
	if err := r.tidySnapshots(); err != nil {
		return nil, err
	}
	limit := &copyLimit{left: snapshotMax, deadline: time.Now().Add(snapshotTime)}
	alternates := objects + "\n"
	if copyObjects {
		if limit, err = newCopyLimit(filepath.Dir(r.Clone), objects); err != nil {
			return nil, err
		}
	} else {
		alternates += filepath.Join(source, "objects") + "\n"
	}
	temp, err := os.MkdirTemp(filepath.Dir(r.Clone), "snapshot-*.git")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(temp)
		}
	}()
	s = &snapshot{dir: temp, refs: map[string]string{}, limit: limit}
	if _, err := gitOutput(dir, "init", "--quiet", "--bare", "--template=", "--object-format="+format, s.dir); err != nil {
		return nil, err
	}
	if _, err := s.git(dir, "config", "uploadpack.allowAnySHA1InWant", "true"); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(s.dir, "objects", "info"), 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(s.dir, "objects", "info", "alternates"), []byte(alternates), 0o644); err != nil {
		return nil, err
	}
	if copyObjects {
		if err := s.copyObjects(filepath.Join(source, "objects"), filepath.Join(s.dir, "objects")); err != nil {
			return nil, fmt.Errorf("copying objects: %w", err)
		}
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
func (s *snapshot) copyObjects(from, to string) error {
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
				if err := s.limit.copy(filepath.Join(from, "pack", base+".pack"), filepath.Join(to, "pack", base+".pack")); err != nil {
					return err
				}
				if err := s.limit.copy(filepath.Join(from, "pack", base+".idx"), filepath.Join(to, "pack", base+".idx")); err != nil {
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
				if err := s.limit.copy(filepath.Join(from, name, object.Name()), filepath.Join(to, name, object.Name())); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (s *snapshot) readRefs(source string) error {
	packed, err := s.limit.read(filepath.Join(source, "packed-refs"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for line := range strings.SplitSeq(string(packed), "\n") {
		id, name, ok := strings.Cut(line, " ")
		if ok && isObjectID(id) && strings.HasPrefix(name, "refs/") {
			s.refs[name] = id
		}
	}
	err = walkRegular(s.limit, source, "refs", func(name string, data []byte) {
		if id := strings.TrimSpace(string(data)); isObjectID(id) {
			s.refs[name] = id
		}
	})
	if err != nil {
		return err
	}
	head, err := s.limit.read(filepath.Join(source, "HEAD"))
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
	if err := walkRegular(s.limit, source, "logs", addLogs); err != nil {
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
		if data, err := s.limit.read(filepath.Join(source, dir, "HEAD")); err == nil {
			if id := strings.TrimSpace(string(data)); isObjectID(id) {
				s.tips = append(s.tips, id)
			}
		}
		if err := walkRegular(s.limit, source, filepath.Join(dir, "logs"), addLogs); err != nil {
			return err
		}
		err := walkRegular(s.limit, source, filepath.Join(dir, "refs"), func(_ string, data []byte) {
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
		if err := s.limit.copy(filepath.Join(source, name), filepath.Join(s.dir, name)); err != nil {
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
func walkRegular(limit *copyLimit, root, sub string, visit func(name string, data []byte)) error {
	err := filepath.WalkDir(filepath.Join(root, sub), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		data, err := limit.read(path)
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

// keep moves the snapshot into place as the round's snapshot, in place
// of any earlier one.
func (s *snapshot) keep(r Record) error {
	final := r.SnapshotDir()
	old := final + ".old"
	if err := os.RemoveAll(old); err != nil {
		return err
	}
	if err := os.Rename(final, old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(s.dir, final); err != nil {
		// Readers use the earlier snapshot at old meanwhile.
		return err
	}
	s.dir = final
	// What is left at old is removed before the next snapshot.
	os.RemoveAll(old)
	return nil
}

// discard removes a snapshot that was not kept.
func (s *snapshot) discard() error { return os.RemoveAll(s.dir) }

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
// reflogs and HEADs reach and that neither the held commits nor the
// repository's refs reach.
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
	return gitRun(dir, input.String(), "--git-dir="+s.dir, "log", "--oneline", "--no-decorate", "--no-show-signature", "--ignore-missing", "--stdin")
}

// dirty reports whether the clone's files differ from its index, or its
// index from its HEAD.
func (s *snapshot) dirty(dir, clone string) (bool, error) {
	status, err := s.status(dir, clone)
	return status != "", err
}

// status runs git status on the clone's files, with the snapshot's
// configuration, which the round cannot write.
func (s *snapshot) status(dir, clone string, options ...string) (string, error) {
	if !s.index {
		return "", fmt.Errorf("the clone has no index")
	}
	head := s.headID
	if head == "" {
		head = s.refs[s.head]
	}
	if head == "" {
		return "", fmt.Errorf("the clone's HEAD names no commit")
	}
	// Staged changes are those between the index and the clone's HEAD.
	if _, err := s.git(dir, "update-ref", "--no-deref", "HEAD", head); err != nil {
		return "", err
	}
	return statusWithoutFilters(func(args ...string) (string, error) {
		return gitOutput(dir, append([]string{"--git-dir=" + s.dir, "--work-tree=" + clone, "-c", "core.bare=false"}, args...)...)
	}, options...)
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
