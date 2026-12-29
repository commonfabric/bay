package headless

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	baygit "github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/manifest"
)

// maxShownNames is how many names each reason lists.
const maxShownNames = 10

// removedPath is where a clone is moved before it is deleted, so that a
// clone at its own path is always whole.
func (r Record) removedPath() string { return r.Clone + ".removed" }

// CloneKept reports whether the round has a clone, or a folder at the path
// where a removal moves it.
func (r Record) CloneKept() bool {
	return r.Implementation != nil && (exists(r.Clone) || exists(r.removedPath()))
}

// RemovalUnfinished reports whether a removal of the clone stopped after
// its checks and before everything was deleted. A folder at the moved
// clone's path does not tell this alone: the record must say that a removal
// began.
func (r Record) RemovalUnfinished() bool {
	return r.RemovalBegun && !exists(r.Clone) && exists(r.removedPath())
}

// CloneMoved reports whether a folder is at the moved clone's path, and no
// clone at its own, without a removal that the record says began.
func (r Record) CloneMoved() bool {
	return !r.RemovalBegun && !exists(r.Clone) && exists(r.removedPath())
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// cloneFolders are the folders that a removal deletes: bay's copies of the
// clone's commits, the round's temporary folder and the clone. The moved
// clone is last: while it exists, the removal can be run again.
func (r Record) cloneFolders() []string {
	return []string{r.SnapshotDir(), r.SnapshotDir() + ".old", r.TempDir(), r.Clone, r.removedPath()}
}

// CloneBytes is the disk space that removing the clone would free, apart
// from folders that bay may not read.
func (r Record) CloneBytes() (int64, error) {
	var total int64
	for _, folder := range r.cloneFolders() {
		err := filepath.WalkDir(folder, func(_ string, entry fs.DirEntry, err error) error {
			if err == nil {
				var info fs.FileInfo
				if info, err = entry.Info(); err == nil {
					if stat, ok := info.Sys().(*syscall.Stat_t); ok {
						total += stat.Blocks * 512
					}
				}
			}
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrPermission) {
				return nil
			}
			return err
		})
		if err != nil {
			return total, err
		}
	}
	return total, nil
}

// RemoveClone deletes a finished implement round's clone, with bay's copy
// of its commits and the round's temporary folder, and returns the disk
// space they took. The round's record, brief, events and result stay.
// Unless force is set, it refuses when the clone holds work that is
// nowhere else, or when that cannot be told. ignorable gives the patterns
// of the ignored files that may be deleted.
func (s Store) RemoveClone(id string, force bool, ignorable func(Record) ([]string, error)) (int64, error) {
	r, dir, lock, err := s.lockFinished(id)
	if err != nil {
		return 0, err
	}
	defer lock.Close()
	// The lock covers this round's folder only, and every path that is
	// checked and deleted comes from the recorded one.
	if own := filepath.Join(dir, "clone"); r.Clone != own {
		return 0, fmt.Errorf("round %s records its clone at %q, not in its own folder at %q, so nothing was removed", id, r.Clone, own)
	}
	if !r.CloneKept() {
		return 0, fmt.Errorf("round %s has no clone", id)
	}
	if !force && !r.RemovalUnfinished() {
		var losses []string
		if exists(r.Clone) {
			losses, err = r.cloneLosses(dir, ignorable)
			if err != nil {
				losses = append(losses, "what else it holds could not be checked: "+err.Error())
			}
		}
		if exists(r.removedPath()) {
			losses = append(losses, r.removedPath()+", which no removal by bay is recorded to have put there, and which was not checked")
		}
		if len(losses) > 0 {
			return 0, fmt.Errorf("the clone of round %s was not removed. It holds:\n  %s\n--force removes it anyway", id, strings.Join(losses, "\n  "))
		}
	}
	size, err := r.CloneBytes()
	if err != nil {
		return 0, err
	}
	later := func() error {
		return writeReviewRecord(laterPath(dir), &Record{Implementation: r.Implementation})
	}
	if exists(r.Clone) {
		// Recorded before the move, so that a moved clone without this
		// mark is known to be one that bay did not check.
		r.RemovalBegun = true
		if err := later(); err != nil {
			return 0, err
		}
		if err := removeTree(r.removedPath()); err != nil {
			return 0, err
		}
		if err := os.Rename(r.Clone, r.removedPath()); err != nil {
			return 0, err
		}
	}
	r.CloneRemoved = new(time.Now().UTC())
	if err := later(); err != nil {
		return 0, err
	}
	for _, folder := range r.cloneFolders() {
		if err := removeTree(folder); err != nil {
			return 0, err
		}
	}
	return size, nil
}

// removeTree is os.RemoveAll for a tree that may hold folders without
// write permission, such as Go's module cache.
func removeTree(path string) error {
	if os.RemoveAll(path) == nil {
		return nil
	}
	// WalkDir reads a folder after it calls the function with it.
	_ = filepath.WalkDir(path, func(p string, entry fs.DirEntry, err error) error {
		if err == nil && entry.IsDir() {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	return os.RemoveAll(path)
}

// cloneLosses says, a line for each, what deleting the clone would lose.
// It runs no Git command in the clone. With an error, the lines are those
// found before it.
func (r Record) cloneLosses(dir string, ignorable func(Record) ([]string, error)) ([]string, error) {
	var losses []string
	// The caller holds the runner's lock, so a round that reads as active
	// has lost its runner.
	if r.State == BrokenOff || r.active() {
		losses = append(losses, "its runner was killed, so "+r.Program+" may still be working in it")
	}
	gitDir := filepath.Join(r.Clone, ".git")
	doing, err := baygit.DoingIn(gitDir)
	if err != nil {
		return losses, err
	}
	if doing != "" {
		losses = append(losses, "a "+doing+" that was begun and not ended")
	}
	for _, other := range []struct{ folder, what string }{
		{"modules", "the repository of a submodule, which was not checked"},
		{"worktrees", "another worktree, which was not checked"},
	} {
		entries, err := os.ReadDir(filepath.Join(gitDir, other.folder))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return losses, err
		}
		if len(entries) > 0 {
			losses = append(losses, other.what)
		}
	}
	s, err := r.borrowSnapshot(dir)
	if err != nil {
		return losses, err
	}
	defer s.discard()
	commits, err := r.commitsOnlyHere(dir, s)
	if err != nil {
		return losses, err
	}
	losses = addNames(losses, "commit", "that your repository does not have", commits)
	whole, err := s.wholeLog(gitDir)
	if err != nil {
		return losses, err
	}
	if !whole {
		losses = append(losses, "any commit dropped there, which Git has no full log of")
	}
	files, ignored, err := s.files(dir, r)
	if err != nil {
		return losses, err
	}
	losses = addNames(losses, "uncommitted file", "", files)
	patterns, err := ignorable(r)
	if err != nil {
		return losses, err
	}
	kept, err := baygit.IgnoredListed(r.Clone, ignored, baygit.Except{Patterns: patterns})
	if err != nil {
		return losses, err
	}
	if kept.Count > 0 {
		losses = append(losses, fmt.Sprintf("%s: %s", counted(kept.Count, "ignored file"), shownNames(kept.Names)))
	}
	return losses, nil
}

func addNames(losses []string, thing, where string, names []string) []string {
	if len(names) == 0 {
		return losses
	}
	what := counted(len(names), thing)
	if where != "" {
		what += " " + where
	}
	return append(losses, what+": "+shownNames(names))
}

func counted(n int, thing string) string {
	if n == 1 {
		return "1 " + thing
	}
	return fmt.Sprintf("%d %ss", n, thing)
}

func shownNames(names []string) string {
	more := len(names) - maxShownNames
	shown := make([]string, 0, maxShownNames+1)
	for _, name := range names[:min(len(names), maxShownNames)] {
		shown = append(shown, manifest.ShownName(name))
	}
	if more > 0 {
		shown = append(shown, fmt.Sprintf("and %d more", more))
	}
	return strings.Join(shown, ", ")
}

// commitsOnlyHere lists the commits that the clone or the round's kept
// snapshot holds and that no ref of the repository reaches. The commits of
// a branch that was brought back were handed over, and are not listed even
// when the repository has since deleted that branch.
func (r Record) commitsOnlyHere(dir string, s *snapshot) ([]string, error) {
	held := []string{r.BaseCommit}
	if r.ResultBranch != "" {
		held = append(held, r.ResultCommit)
	}
	found, err := s.strayCommits(dir, r.Repository, held...)
	if err != nil {
		return nil, err
	}
	commits := strings.Split(found, "\n")
	if r.ResultCommit != "" && exists(r.snapshotPath()) {
		// The clone may have lost commits that the kept snapshot holds.
		kept := &snapshot{dir: r.snapshotPath(), tips: []string{r.ResultCommit}}
		found, err := kept.strayCommits(dir, r.Repository, held...)
		if err != nil {
			return nil, err
		}
		commits = append(commits, strings.Split(found, "\n")...)
	}
	slices.Sort(commits)
	return slices.DeleteFunc(slices.Compact(commits), func(line string) bool { return line == "" }), nil
}

// wholeLog reports whether the log of the clone's HEAD tells every commit
// that was checked out there: each entry begins where the one before it
// ended, from the clone's creation to HEAD.
func (s *snapshot) wholeLog(gitDir string) (bool, error) {
	data, err := s.limit.read(filepath.Join(gitDir, "logs", "HEAD"))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	at := ""
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) < 2 || at == "" && strings.Trim(fields[0], "0") != "" || at != "" && fields[0] != at {
			return false, nil
		}
		at = fields[1]
	}
	head := s.headID
	if head == "" {
		head = s.refs[s.head]
	}
	return at != "" && at == head, nil
}

// files lists the clone's uncommitted files, and what Git ignores there.
// It changes the snapshot's configuration and index.
func (s *snapshot) files(dir string, r Record) (uncommitted []string, listing baygit.Listing, err error) {
	// These come from the repository, and shape line endings.
	for _, setting := range r.Settings {
		if _, err := s.git(dir, "config", "--add", setting[0], setting[1]); err != nil {
			return nil, listing, err
		}
	}
	if listing.Stage, err = s.git(dir, "ls-files", "-z", "--stage"); err != nil {
		return nil, listing, err
	}
	fold, err := s.git(dir, "config", "--type=bool", "--default=false", "core.ignorecase")
	if err != nil {
		return nil, listing, err
	}
	listing.Fold = fold == "true"
	uncommitted, listing.Ignored, err = s.changedAndIgnored(dir, r.Clone)
	if err != nil {
		return nil, listing, err
	}
	// The clone's index can tell Git to take a changed file as unchanged.
	// One made from HEAD holds no such flag.
	if err := os.Remove(filepath.Join(s.dir, "index")); err != nil {
		return nil, listing, err
	}
	if _, err := s.git(dir, "read-tree", "HEAD"); err != nil {
		return nil, listing, err
	}
	more, _, err := s.changedAndIgnored(dir, r.Clone)
	if err != nil {
		return nil, listing, err
	}
	uncommitted = append(uncommitted, more...)
	slices.Sort(uncommitted)
	return slices.Compact(uncommitted), listing, nil
}

func (s *snapshot) changedAndIgnored(dir, clone string) (changed, ignored []string, err error) {
	status, err := s.status(dir, clone, "-z", "--no-renames", "--untracked-files=all", "--ignored=matching")
	if err != nil {
		return nil, nil, err
	}
	for entry := range strings.SplitSeq(status, "\x00") {
		if len(entry) < 4 {
			continue
		}
		if name := entry[3:]; strings.HasPrefix(entry, "!! ") {
			ignored = append(ignored, strings.TrimSuffix(name, "/"))
		} else {
			changed = append(changed, name)
		}
	}
	return changed, ignored, nil
}
