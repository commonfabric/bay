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
	"time"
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
// not whole: it is missing or empty, entries of it are missing, or a line
// of it or of the branch's log cannot be read. What was dropped there cannot
// be told. A log that was shortened so that its entries still join up is
// taken for a whole one.
const NoLog = "no log"

// LeftBehind names the work that was in a worktree, that HEAD is no longer
// on, and that closing the worktree would lose or leave unseen. The logs of
// HEAD and of the branch that is checked out name the commits that were
// there. It names each of those that no branch, tag or remote branch holds,
// one that an amend, a rebase or a reset replaced included. It also names
// each commit that a checkout moved away from, and each local branch that
// was checked out, though a local branch holds it; a branch that is checked
// out in any worktree is left out. What is on a branch that the remote has
// now, or on the remote default branch as equal patches or as one squashed
// patch, is not named. The remote is asked only when that decides. It stops at maxLeft, so a full answer may leave some out. It also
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
	entries, whole, err := logEntries(path, "HEAD")
	if err != nil {
		return nil, err
	}
	// Each entry begins where the one before it ended, from the worktree's
	// creation to HEAD.
	at := ""
	for k, e := range entries {
		whole = whole && (k == 0 && strings.Trim(e.old, "0") == "" || k > 0 && e.old == at)
		at = e.new
	}
	whole = whole && at == head
	heads := r.remoteHeads(path)
	var left []string
	moved, names := map[string]bool{}, map[string]bool{}
	for _, e := range entries {
		if m := movedRe.FindStringSubmatch(e.message); m != nil {
			moved[e.old] = true
			names[m[1]], names[m[2]] = true, true
		}
	}
	// The branch's log goes with the branch.
	if branch != "" {
		more, readable, err := logEntries(path, "refs/heads/"+branch)
		if err != nil {
			return nil, err
		}
		whole = whole && readable
		entries = append(entries, more...)
	}
	if !whole {
		left = append(left, NoLog)
	}
	most := maxLeft + len(left)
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
		landed, err := r.landed(path, "refs/heads/"+name, heads)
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
	lost, err := outside(path, all, "^"+head, "--not", "--branches", "--tags", "--not")
	if err != nil {
		return nil, err
	}
	maps.Copy(lost, away)
	if len(lost) > 0 {
		on, err := heads()
		if err != nil {
			return nil, err
		}
		if lost, err = outside(path, lost, on...); err != nil {
			return nil, err
		}
	}
	for _, commit := range slices.Sorted(maps.Keys(lost)) {
		if len(left) >= most {
			break
		}
		landed, err := r.landed(path, commit, heads)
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

// logEntries reads git's log of a ref. readable says whether each line is an
// entry; those that are not are left out. A ref without a log has no
// entries. A log that is kept in another way than as a file is an error.
func logEntries(path, ref string) (entries []logEntry, readable bool, err error) {
	data, err := readLog(path, ref)
	if err != nil {
		return nil, false, err
	}
	readable = true
	for line := range strings.SplitSeq(string(data), "\n") {
		if line == "" {
			continue
		}
		// old new name <mail> time zone<tab>message
		info, message, _ := strings.Cut(line, "\t")
		f := strings.Fields(info)
		if len(f) < 2 || !hashRe.MatchString(f[0]) || !hashRe.MatchString(f[1]) || len(f[0]) != len(f[1]) {
			readable = false
			continue
		}
		entries = append(entries, logEntry{f[0], f[1], message})
	}
	return entries, readable, nil
}

func readLog(path, ref string) ([]byte, error) {
	logPath, err := gitOutput(path, "rev-parse", "--git-path", "logs/"+ref)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(logPath) {
		logPath = filepath.Join(path, logPath)
	}
	data, err := os.ReadFile(logPath)
	if !errors.Is(err, fs.ErrNotExist) {
		return data, err
	}
	err = localCmd("git", "-C", path, "reflog", "exists", ref).Run()
	if err == nil {
		return nil, fmt.Errorf("git's log of %s is not a file", ref)
	}
	if exit := (*exec.ExitError)(nil); !errors.As(err, &exit) || exit.ExitCode() != 1 {
		return nil, fmt.Errorf("git reflog exists %s: %w", ref, err)
	}
	return nil, nil
}

// LogState names the content of git's logs of a worktree: of its HEAD and
// of the branch that is checked out.
func (r *Real) LogState(path string) (string, error) {
	branch, err := r.CurrentBranch(path)
	if err != nil {
		return "", err
	}
	refs := []string{"HEAD"}
	if branch != "" {
		refs = append(refs, "refs/heads/"+branch)
	}
	sum := sha256.New()
	for _, ref := range refs {
		data, err := readLog(path, ref)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(sum, "%q\n", data)
	}
	return fmt.Sprintf("%x", sum.Sum(nil)), nil
}

// LocalBranchExists reports whether a local branch exists.
func (r *Real) LocalBranchExists(path, branch string) (bool, error) {
	err := localCmd("git", "-C", path, "show-ref", "--verify", "--quiet", "refs/heads/"+branch).Run()
	if exit := (*exec.ExitError)(nil); errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	return err == nil, err
}

// Held reports whether every commit of rev is on a branch that the remote
// has now, or on the remote default branch as equal patches or as one
// squashed patch.
func (r *Real) Held(path, rev string) (bool, error) {
	return r.landed(path, rev, r.remoteHeads(path))
}

// remoteHeads returns a function that gives, as revisions to leave out, the
// commits that the remotes' branches are at now, and the default branch as
// it was fetched. It asks the remotes once. A commit that has not been
// fetched holds nothing that can be told.
func (r *Real) remoteHeads(path string) func() ([]string, error) {
	return sync.OnceValues(func() ([]string, error) {
		if isGuardedPath(path) {
			return remoteTips(path)
		}
		defaultBranch, err := r.DefaultBranch(path)
		if err != nil {
			return nil, fmt.Errorf("cannot determine default branch: %w", err)
		}
		base, err := revParse(path, "refs/remotes/origin/"+defaultBranch)
		if err != nil {
			return nil, err
		}
		on := map[string]bool{"^" + base: true}
		remotes, err := gitOutput(path, "remote")
		if err != nil {
			return nil, err
		}
		for remote := range strings.FieldsSeq(remotes) {
			out, err := lsRemote(path, remote, "--heads")
			if err != nil {
				return nil, err
			}
			for line := range strings.SplitSeq(out, "\n") {
				if sha, _, ok := strings.Cut(line, "\t"); ok && hashRe.MatchString(sha) {
					on["^"+sha] = true
				}
			}
		}
		return slices.Sorted(maps.Keys(on)), nil
	})
}

// remoteTips gives, as revisions to leave out, the commits that the
// remotes' branches and tags are at now and that the repository has. It is
// remoteHeads for a repository that guard marked, which is deleted whole: a
// copy of a remote branch it holds may name a commit the remote no longer
// has. A repository with no remote holds nothing.
func remoteTips(path string) ([]string, error) {
	remotes, err := gitOutput(path, "remote")
	if err != nil {
		return nil, err
	}
	if remotes == "" {
		return nil, errors.New("it has no remote")
	}
	var tips []string
	for remote := range strings.FieldsSeq(remotes) {
		for _, kind := range []string{"--heads", "--tags"} {
			out, err := lsRemote(path, remote, kind)
			if err != nil {
				return nil, err
			}
			for line := range strings.SplitSeq(out, "\n") {
				if sha, _, ok := strings.Cut(line, "\t"); ok && hashRe.MatchString(sha) {
					tips = append(tips, sha)
				}
			}
		}
	}
	cmd := localCmd("git", "-C", path, "cat-file", "--batch-check=%(objectname)")
	var in strings.Builder
	for _, sha := range tips {
		in.WriteString(sha + "^{commit}\n")
	}
	cmd.Stdin = strings.NewReader(in.String())
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git cat-file: %w", err)
	}
	on := map[string]bool{}
	for line := range strings.SplitSeq(string(out), "\n") {
		if hashRe.MatchString(line) {
			on["^"+line] = true
		}
	}
	return slices.Sorted(maps.Keys(on)), nil
}

// remoteTimeout bounds one question to a remote, and RemoteAnswerFor is how long
// its answer, or its failure, serves the questions that follow.
var (
	remoteTimeout   = 15 * time.Second
	RemoteAnswerFor = 5 * time.Second
)

type remoteAnswer struct {
	at  time.Time
	out string
	err error
}

var (
	remoteMu      sync.Mutex
	remoteAnswers = map[string]remoteAnswer{}
)

// lsRemote lists the branches (kind --heads) or tags (--tags) a remote has.
func lsRemote(path, remote, kind string) (string, error) {
	url, err := gitOutput(path, "remote", "get-url", remote)
	if err != nil {
		return "", err
	}
	repo, err := gitOutput(path, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	key := repo + "\x00" + remote + "\x00" + url + "\x00" + kind
	remoteMu.Lock()
	defer remoteMu.Unlock()
	if a, ok := remoteAnswers[key]; ok && time.Since(a.at) < RemoteAnswerFor {
		return a.out, a.err
	}
	args := []string{"-C", path, "ls-remote", kind}
	if isGuarded(args) {
		args = append(args, "--upload-pack=git-upload-pack")
	}
	out, err := bounded(remoteTimeout, "git", append(args, remote)...).Output()
	if err != nil {
		err = fmt.Errorf("git ls-remote %s: %w", remote, err)
	}
	remoteAnswers[key] = remoteAnswer{time.Now(), string(out), err}
	return string(out), err
}

// ForgetRemote makes the next question to a remote ask it anew.
func (r *Real) ForgetRemote() {
	remoteMu.Lock()
	defer remoteMu.Unlock()
	clear(remoteAnswers)
}

// operations are the files that git keeps while an operation is begun and
// not ended, with the operation's name.
var operations = []struct{ file, name string }{
	{"rebase-merge", "rebase"}, {"rebase-apply", "rebase"}, {"MERGE_HEAD", "merge"},
	{"CHERRY_PICK_HEAD", "cherry-pick"}, {"REVERT_HEAD", "revert"}, {"BISECT_LOG", "bisect"},
	{"sequencer", "cherry-pick or revert"},
}

// Doing names an operation that git has begun in a worktree and not ended,
// or "" when there is none.
func (r *Real) Doing(path string) (string, error) {
	return doing(func(file string) (string, error) {
		return gitOutput(path, "rev-parse", "--path-format=absolute", "--git-path", file)
	})
}

// DoingIn is Doing for the main worktree of the repository whose .git
// folder is dir. It runs no git command.
func DoingIn(dir string) (string, error) {
	return doing(func(file string) (string, error) { return filepath.Join(dir, file), nil })
}

func doing(gitPath func(file string) (string, error)) (string, error) {
	for _, op := range operations {
		p, err := gitPath(op.file)
		if err != nil {
			return "", err
		}
		if _, err := os.Lstat(p); err == nil {
			return op.name, nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
	}
	return "", nil
}

// hashRe matches the whole name of an object.
var hashRe = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)

// outside returns which of the commits the given revisions do not hold.
// Commits that git no longer has are left out.
func outside(path string, commits map[string]bool, revs ...string) (map[string]bool, error) {
	var in strings.Builder
	for _, rev := range revs {
		if !strings.HasPrefix(rev, "-") {
			in.WriteString(rev + "\n")
		}
	}
	any := false
	for c := range commits {
		if strings.Trim(c, "0") != "" {
			any = true
			in.WriteString(c + "\n")
		}
	}
	found := map[string]bool{}
	if !any {
		return found, nil
	}
	args := []string{"-C", path, "rev-list", "--ignore-missing", "--stdin"}
	for _, rev := range revs {
		if strings.HasPrefix(rev, "-") {
			args = append(args, rev)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), networkTimeout)
	defer cancel()
	cmd := Command(ctx, args...)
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

// landed reports whether the commits of rev are all held by heads, or are on
// the remote default branch as equal patches or as one squashed patch.
func (r *Real) landed(path, rev string, heads func() ([]string, error)) (bool, error) {
	on, err := heads()
	if err != nil {
		return false, err
	}
	commit, err := revParse(path, rev+"^{commit}")
	if err != nil {
		return false, err
	}
	key, err := landedKey(path, commit, on)
	if err != nil {
		return false, err
	}
	landedMu.Lock()
	known, ok := landedCache[key]
	landedMu.Unlock()
	if ok {
		return known, nil
	}
	lost, err := outside(path, map[string]bool{commit: true}, on...)
	if err != nil {
		return false, err
	}
	ok = len(lost) == 0
	// A repository that guard marked is deleted whole, with the copy of the
	// default branch these compare with.
	guarded := isGuardedPath(path)
	if !ok && !guarded {
		ok, err = r.equalPatches(path, commit)
	}
	if !ok && !guarded && err == nil {
		ok, err = r.squashed(path, commit)
	}
	if err != nil {
		return false, err
	}
	// The answer holds for the default branch the key names. If it moved
	// meanwhile the answer is of another, and is not kept.
	if after, err := landedKey(path, commit, r.atDefault(path, on)); err == nil && after == key {
		landedMu.Lock()
		if len(landedCache) >= maxLandedCache {
			clear(landedCache)
		}
		landedCache[key] = ok
		landedMu.Unlock()
	}
	return ok, nil
}

// equalPatches reports whether each commit of rev has a commit on the
// remote default branch with the same patch, to the byte.
func (r *Real) equalPatches(path, rev string) (bool, error) {
	defaultBranch, err := r.DefaultBranch(path)
	if err != nil {
		return false, fmt.Errorf("cannot determine default branch: %w", err)
	}
	remote := "refs/remotes/origin/" + defaultBranch
	n, err := r.unequal(path, remote, rev)
	return n == 0, err
}

// unequal counts the commits of rev that have no commit of remote with the
// same patch, to the byte. With a merge among them all are counted, because
// git cherry leaves merges out.
func (r *Real) unequal(path, remote, rev string) (int, error) {
	out, err := gitOutput(path, "rev-list", "--parents", remote+".."+rev)
	if err != nil || out == "" {
		return 0, err
	}
	lines := strings.Split(out, "\n")
	for _, line := range lines {
		if len(strings.Fields(line)) > 2 {
			return len(lines), nil
		}
	}
	if out, err = gitOutput(path, "cherry", remote, rev); err != nil {
		return 0, err
	}
	n := 0
	for line := range strings.SplitSeq(out, "\n") {
		mark, commit, _ := strings.Cut(line, " ")
		if commit == "" {
			continue
		}
		// git cherry ignores whitespace, and takes empty commits for equal.
		equal := false
		if mark == "-" {
			if equal, err = r.onDefault(path, remote, commit+"^", commit); err != nil {
				return 0, err
			}
		}
		if !equal {
			n++
		}
	}
	return n, nil
}

// landedCache holds the answers of landed. An answer depends on the commit,
// the remote branches and the repository alone, which the key names.
var (
	landedMu    sync.Mutex
	landedCache = map[string]bool{}
)

const maxLandedCache = 5000

// atDefault is heads with the default branch as it is now.
func (r *Real) atDefault(path string, heads []string) []string {
	if defaultBranch, err := r.DefaultBranch(path); err == nil {
		if base, err := revParse(path, "refs/remotes/origin/"+defaultBranch); err == nil && slices.Contains(heads, "^"+base) {
			return heads
		}
	}
	return nil
}

// landedKey names what an answer of landed depends on.
func landedKey(path, commit string, heads []string) (string, error) {
	repo, err := gitOutput(path, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	return commit + " " + repo + " " + fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(heads, " ")))), nil
}

// squashed reports whether the whole change of rev is in one commit of the
// remote default branch.
func (r *Real) squashed(path, rev string) (bool, error) {
	defaultBranch, err := r.DefaultBranch(path)
	if err != nil {
		return false, fmt.Errorf("cannot determine default branch: %w", err)
	}
	remote := "refs/remotes/origin/" + defaultBranch
	base, err := gitOutput(path, "merge-base", remote, rev)
	if err != nil {
		return false, nil // no common history
	}
	return r.onDefault(path, remote, base, rev)
}

// onDefault reports whether the change from base to rev is in one commit of
// the remote default branch, to the byte. A change of nothing is not.
func (r *Real) onDefault(path, remote, base, rev string) (bool, error) {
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
	whole, err := patchIDs(path, "diff", "--no-ext-diff", "--no-textconv", "--no-renames", base, rev)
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
	args := append([]string{"show", "-p", "--no-ext-diff", "--no-textconv", "--no-renames", "--format=commit %H"}, slices.Sorted(maps.Keys(found))...)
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
	show := Command(ctx, append([]string{"-C", path}, args...)...)
	ids := Command(ctx, "-C", path, "patch-id", "--verbatim")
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
