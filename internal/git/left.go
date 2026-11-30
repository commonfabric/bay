package git

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
)

// movedRe matches a checkout's entry in HEAD's log.
var movedRe = regexp.MustCompile(`^checkout: moving from (\S+) to (\S+)$`)

// maxLeft is the number of things LeftBehind names before it stops looking.
const maxLeft = 5

// maxSquashPaths is the number of changed files above which a squash is not
// looked for.
const maxSquashPaths = 500

// maxSquashCandidates is the number of commits above which they are not
// compared with a change.
const maxSquashCandidates = 300

// NoLog is what LeftBehind names when git's log of the worktree's HEAD is
// missing or empty, or does not begin with the worktree's creation. What
// was dropped there before cannot be told.
const NoLog = "no log"

// LeftBehind names the work that was in a worktree, that HEAD is no longer
// on, and that closing the worktree would lose or leave unseen. The logs of
// HEAD and of the branch that is checked out name the commits that were
// there. It names each of those that no branch, tag or remote branch holds,
// one that an amend, a rebase or a reset replaced included. It also names
// each commit that a checkout moved away from, and each local branch that
// was checked out, though a local branch holds it; a branch that is checked
// out in any worktree is left out. What is on a remote branch, or on the
// remote default branch as equal patches or as one squashed patch, is not
// named. It stops at maxLeft, so a full answer may leave some out. It also
// names NoLog.
func (r *Real) LeftBehind(path string) ([]string, error) {
	head, err := r.Head(path)
	if err != nil {
		return nil, err
	}
	branch, err := r.CurrentBranch(path)
	if err != nil {
		return nil, err
	}
	entries, err := logEntries(path, "HEAD")
	if err != nil {
		return nil, err
	}
	var left []string
	if len(entries) == 0 || strings.Trim(entries[0].old, "0") != "" {
		left = append(left, NoLog)
	}
	most := maxLeft + len(left)
	moved, names := map[string]bool{}, map[string]bool{}
	for _, e := range entries {
		if m := movedRe.FindStringSubmatch(e.message); m != nil {
			moved[e.old] = true
			names[m[1]], names[m[2]] = true, true
		}
	}
	// The branch's log goes with the branch.
	if branch != "" {
		more, err := logEntries(path, "refs/heads/"+branch)
		if err != nil {
			return nil, err
		}
		entries = append(entries, more...)
	}
	all := map[string]bool{}
	for _, e := range entries {
		all[e.old], all[e.new] = true, true
	}
	if len(all) == 0 {
		return left, nil
	}
	// One that git has dropped cannot be lost again. A repository that
	// cannot be read is told from that by HEAD.
	if _, err := gitOutput(path, "cat-file", "-e", head+"^{commit}"); err != nil {
		return nil, err
	}
	out, err := gitOutput(path, "for-each-ref", "--format=%(refname:lstrip=2) %(worktreepath)", "refs/heads")
	if err != nil {
		return nil, err
	}
	for line := range strings.SplitSeq(out, "\n") {
		name, checkedOut, _ := strings.Cut(line, " ")
		if len(left) >= most {
			return left, nil
		}
		if name == "" || checkedOut != "" || !names[name] {
			continue
		}
		landed, err := r.landed(path, "refs/heads/"+name)
		if err != nil {
			return nil, err
		}
		if !landed {
			left = append(left, "branch "+name)
		}
	}
	// What is in HEAD is checked with HEAD.
	away, err := outside(path, moved, "^"+head)
	if err != nil {
		return nil, err
	}
	lost, err := outside(path, all, "^"+head, "--not", "--branches", "--tags", "--remotes", "--not")
	if err != nil {
		return nil, err
	}
	maps.Copy(lost, away)
	for _, commit := range slices.Sorted(maps.Keys(lost)) {
		if len(left) >= most {
			break
		}
		landed, err := r.landed(path, commit)
		if err != nil {
			return nil, err
		}
		if !landed {
			left = append(left, commit[:min(9, len(commit))])
		}
	}
	sort.Strings(left)
	return left, nil
}

type logEntry struct{ old, new, message string }

// logEntries reads git's log of a ref. A ref without a log has no entries.
func logEntries(path, ref string) ([]logEntry, error) {
	logPath, err := gitOutput(path, "rev-parse", "--git-path", "logs/"+ref)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(logPath) {
		logPath = filepath.Join(path, logPath)
	}
	data, err := os.ReadFile(logPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var entries []logEntry
	for line := range strings.SplitSeq(string(data), "\n") {
		// old new name <mail> time zone<tab>message
		info, message, _ := strings.Cut(line, "\t")
		if f := strings.Fields(info); len(f) > 1 {
			entries = append(entries, logEntry{f[0], f[1], message})
		}
	}
	return entries, nil
}

// outside returns which of the commits the given revisions do not hold.
// Commits that git no longer has are left out.
func outside(path string, commits map[string]bool, revs ...string) (map[string]bool, error) {
	var in strings.Builder
	for c := range commits {
		if strings.Trim(c, "0") != "" {
			in.WriteString(c + "\n")
		}
	}
	found := map[string]bool{}
	if in.Len() == 0 {
		return found, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), networkTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", path, "rev-list", "--ignore-missing", "--stdin"}, revs...)...)
	cmd.Stdin = strings.NewReader(in.String())
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git rev-list: %w", err)
	}
	for c := range strings.FieldsSeq(string(out)) {
		if commits[c] {
			found[c] = true
		}
	}
	return found, nil
}

// landed reports whether the commits of rev are all on remote branches, or
// on the remote default branch as equal patches or as one squashed patch.
func (r *Real) landed(path, rev string) (bool, error) {
	key, err := landedKey(path, rev)
	if err != nil {
		return false, err
	}
	landedMu.Lock()
	known, ok := landedCache[key]
	landedMu.Unlock()
	if ok {
		return known, nil
	}
	ok, err = r.revLanded(path, rev)
	if !ok && err == nil {
		ok, err = r.squashed(path, rev)
	}
	if err != nil {
		return false, err
	}
	// The answer holds for the refs the key names. If they moved meanwhile
	// it is of other refs, and is not kept.
	if after, err := landedKey(path, rev); err == nil && after == key {
		landedMu.Lock()
		if len(landedCache) >= maxLandedCache {
			clear(landedCache)
		}
		landedCache[key] = ok
		landedMu.Unlock()
	}
	return ok, nil
}

// landedCache holds the answers of landed. An answer depends on the commit,
// the remote branches and the repository alone, which the key names.
var (
	landedMu    sync.Mutex
	landedCache = map[string]bool{}
)

const maxLandedCache = 5000

// landedKey names what an answer of landed depends on.
func landedKey(path, rev string) (string, error) {
	commit, err := gitOutput(path, "rev-parse", "--verify", rev+"^{commit}")
	if err != nil {
		return "", err
	}
	repo, err := gitOutput(path, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	refs, err := gitOutput(path, "for-each-ref", "--format=%(refname) %(objectname) %(symref)", "refs/remotes")
	if err != nil {
		return "", err
	}
	return commit + " " + repo + " " + fmt.Sprintf("%x", sha256.Sum256([]byte(refs))), nil
}

// squashed reports whether the whole change of rev is in one commit of the
// remote default branch.
func (r *Real) squashed(path, rev string) (bool, error) {
	defaultBranch, err := r.DefaultBranch(path)
	if err != nil {
		return false, fmt.Errorf("cannot determine default branch: %w", err)
	}
	remote := "origin/" + defaultBranch
	base, err := gitOutput(path, "merge-base", remote, rev)
	if err != nil {
		return false, nil // no common history
	}
	out, err := gitOutput(path, "diff", "--no-ext-diff", "--no-renames", "--name-only", "-z", base, rev)
	if err != nil {
		return false, err
	}
	var paths []string
	for p := range strings.SplitSeq(out, "\x00") {
		if p != "" {
			paths = append(paths, ":(top,literal)"+p)
		}
	}
	if len(paths) == 0 || len(paths) > maxSquashPaths {
		return false, nil
	}
	whole, err := patchIDs(path, "diff", "--no-ext-diff", "--no-renames", base, rev)
	if err != nil || len(whole) != 1 {
		return false, err
	}
	// The squash touches each changed file, so only commits that touch the
	// first and the last are read. A commit that also changes other files
	// still holds the whole of this change.
	var found map[string]bool
	for _, p := range []string{paths[0], paths[len(paths)-1]} {
		out, err := gitOutput(path, "rev-list", "--no-merges", "--full-history", base+".."+remote, "--", p)
		if err != nil {
			return false, err
		}
		here := map[string]bool{}
		for _, c := range strings.Fields(out) {
			if found == nil || found[c] {
				here[c] = true
			}
		}
		found = here
	}
	if len(found) == 0 || len(found) > maxSquashCandidates {
		return false, nil
	}
	args := append([]string{"show", "-p", "--no-ext-diff", "--no-renames", "--format=commit %H"}, slices.Sorted(maps.Keys(found))...)
	ids, err := patchIDs(path, append(append(args, "--"), paths...)...)
	if err != nil {
		return false, err
	}
	for id := range whole {
		return ids[id], nil
	}
	return false, nil
}

// patchIDs returns the ids of the patches that a git command prints.
func patchIDs(path string, args ...string) (map[string]bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), networkTimeout)
	defer cancel()
	show := exec.CommandContext(ctx, "git", append([]string{"-C", path}, args...)...)
	ids := exec.CommandContext(ctx, "git", "-C", path, "patch-id", "--stable")
	pipe, err := show.StdoutPipe()
	if err != nil {
		return nil, err
	}
	ids.Stdin = pipe
	if err := show.Start(); err != nil {
		return nil, err
	}
	out, idErr := ids.Output()
	showErr := show.Wait()
	if err := errors.Join(idErr, showErr); err != nil {
		return nil, fmt.Errorf("git patch-id: %w", err)
	}
	found := map[string]bool{}
	for line := range strings.SplitSeq(string(out), "\n") {
		if id, _, ok := strings.Cut(line, " "); ok {
			found[id] = true
		}
	}
	return found, nil
}

// WorktreeListed reports whether git still lists a worktree at path. git
// lists one whose folder is missing until it is pruned.
func (r *Real) WorktreeListed(repoPath, path string) (bool, error) {
	out, err := gitOutput(repoPath, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return false, err
	}
	// The folder may not exist, so its parent is resolved.
	real := func(p string) string {
		if dir, err := filepath.EvalSymlinks(filepath.Dir(p)); err == nil {
			return filepath.Join(dir, filepath.Base(p))
		}
		return filepath.Clean(p)
	}
	for field := range strings.SplitSeq(out, "\x00") {
		if p, ok := strings.CutPrefix(field, "worktree "); ok && (filepath.Clean(p) == filepath.Clean(path) || real(p) == real(path)) {
			return true, nil
		}
	}
	return false, nil
}
