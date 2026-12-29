package headless

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	baygit "github.com/commonfabric/bay/internal/git"
)

func inspectBase(worktree string) (*Implementation, error) {
	repository, err := gitOutput(worktree, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil, fmt.Errorf("implement rounds need a Git repository in the bay folder: %w", err)
	}
	commit, err := gitOutput(worktree, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return nil, fmt.Errorf("implement rounds need a starting commit: %w", err)
	}
	branch, err := symbolicHead(gitOutput(worktree, "symbolic-ref", "--quiet", "--no-recurse", "HEAD"))
	if err != nil {
		return nil, err
	}
	dirty := false
	if inside, err := gitOutput(worktree, "rev-parse", "--is-inside-work-tree"); err == nil && inside == "true" {
		status, err := statusWithoutFilters(func(args ...string) (string, error) { return gitOutput(worktree, args...) })
		if err != nil {
			return nil, err
		}
		dirty = status != ""
	}
	settings, err := commitSettings(worktree)
	if err != nil {
		return nil, err
	}
	return &Implementation{
		BaseCommit: commit, BaseBranch: strings.TrimPrefix(branch, "refs/heads/"),
		BaseDirty: dirty, Repository: repository, Settings: settings,
	}, nil
}

// carriedSettings matches the repository settings an implement round's
// clone gets: those that shape its commits and line endings. Hooks,
// signing and filters are not carried.
const carriedSettings = `^(user\.(name|email)|core\.(autocrlf|eol|safecrlf|filemode|ignorecase|precomposeunicode)|i18n\.(commitencoding|logoutputencoding))$`

// commitSettings returns the carried settings that the bay's repository
// or worktree configuration sets, as key and value pairs. Settings from
// the person's global configuration reach the clone without copying.
func commitSettings(worktree string) ([][2]string, error) {
	out, err := gitOutput(worktree, "config", "--null", "--show-scope", "--get-regexp", carriedSettings)
	if gitExited(err, 1) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var settings [][2]string
	fields := strings.Split(out, "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		if scope := fields[i]; scope != "local" && scope != "worktree" {
			continue
		}
		key, value, _ := strings.Cut(fields[i+1], "\n")
		settings = append(settings, [2]string{key, value})
	}
	return settings, nil
}

func (r Record) cloneBase(dir string) error {
	if err := os.MkdirAll(r.TempDir(), 0o700); err != nil {
		return err
	}
	// The repository is the clone's remote "source", so that "origin"
	// can hold the repository's own remote-tracking refs, as the bay
	// sees them.
	if _, err := gitOutput(dir, "clone", "--quiet", "--shared", "--no-checkout", "--origin", "source", "--", r.Repository, r.Clone); err != nil {
		return fmt.Errorf("cloning repository: %w", err)
	}
	remotes, err := gitOutput(dir, "--git-dir="+r.Repository, "for-each-ref", "--format=%(refname) %(objectname) %(symref)", "refs/remotes/origin/")
	if err != nil {
		return fmt.Errorf("reading the repository's remote-tracking refs: %w", err)
	}
	var direct strings.Builder
	var symbolic [][2]string
	for line := range strings.SplitSeq(remotes, "\n") {
		fields := strings.Fields(line)
		switch len(fields) {
		case 2:
			fmt.Fprintf(&direct, "create %s %s\n", fields[0], fields[1])
		case 3:
			symbolic = append(symbolic, [2]string{fields[0], fields[2]})
		}
	}
	if direct.Len() > 0 {
		if _, err := cloneGitInput(r.Clone, direct.String(), "update-ref", "--stdin"); err != nil {
			return fmt.Errorf("copying remote-tracking refs: %w", err)
		}
	}
	for _, ref := range symbolic {
		if _, err := cloneGitOutput(r.Clone, "symbolic-ref", ref[0], ref[1]); err != nil {
			return fmt.Errorf("copying remote-tracking ref %s: %w", ref[0], err)
		}
	}
	for _, setting := range r.Settings {
		if _, err := cloneGitOutput(r.Clone, "config", "--add", setting[0], setting[1]); err != nil {
			return fmt.Errorf("copying setting %s: %w", setting[0], err)
		}
	}
	// -B, because the clone may already have a local branch of that name
	// when it is the repository's default branch.
	off, err := filtersOff(func(args ...string) (string, error) { return cloneGitOutput(r.Clone, args...) })
	if err != nil {
		return err
	}
	if _, err := cloneGitOutput(r.Clone, append(off, "checkout", "--quiet", "-B", r.ImplementBranch(), r.BaseCommit)...); err != nil {
		return fmt.Errorf("checking out starting commit: %w", err)
	}
	return nil
}

// collectImplementation records what the round left in its clone and
// brings its branch back. It reads the clone through a snapshot, and
// returns the bring-back error and the error from inspecting the clone
// separately.
func (r *Record) collectImplementation(dir string) (bringBackErr, inspectErr error) {
	ref := "refs/heads/" + r.ImplementBranch()
	r.ResultCommit, r.HeadOnBranch, r.HeadAfter, r.Stray, r.DirtyAfter, r.Submodules = "", nil, "", "", nil, nil
	s, err := r.takeSnapshot(dir)
	if err != nil {
		return fmt.Errorf("copying the round's commits from its clone: %w", err), nil
	}
	commit := s.refs[ref]
	var commitErr error
	if commit == "" {
		commitErr = fmt.Errorf("the clone has no branch %s", r.ImplementBranch())
	} else if err := s.commit(dir, commit); err != nil {
		commitErr = fmt.Errorf("the clone lacks commit %s of branch %s: %w", commit, r.ImplementBranch(), err)
	} else if err := s.keep(*r); err != nil {
		commitErr = err
	} else {
		r.ResultCommit = commit
	}
	// A snapshot without the branch's commit is read, then removed, so
	// that an earlier snapshot holding the commits stays.
	if commitErr != nil {
		defer s.discard()
	}
	r.HeadOnBranch = new(s.head == ref)
	r.HeadAfter = strings.TrimPrefix(s.head, "refs/heads/")
	if s.head == "" && s.headID != "" {
		r.HeadAfter = "detached at " + s.headID[:7]
	}
	held := []string{r.BaseCommit}
	if r.ResultCommit != "" {
		held = append(held, r.ResultCommit)
	}
	stray, strayErr := s.strayCommits(dir, r.Repository, held...)
	r.Stray = stray
	dirty, statusErr := s.dirty(dir, r.Clone)
	if statusErr == nil {
		r.DirtyAfter = new(dirty)
	}
	var submoduleErr error
	if r.ResultCommit != "" && r.ResultCommit != r.BaseCommit {
		r.Submodules, submoduleErr = s.gitlinks(dir, r.BaseCommit, r.ResultCommit)
	}
	inspectErr = errors.Join(strayErr, statusErr, submoduleErr)
	if inspectErr != nil {
		inspectErr = fmt.Errorf("inspecting clone: %w", inspectErr)
	}
	if commitErr != nil {
		return commitErr, inspectErr
	}
	if commit == r.BaseCommit {
		return nil, inspectErr
	}
	return r.bringBack(dir, s, ref, commit), inspectErr
}

// BringBack brings a finished round's commits back, as the runner does
// at the end of a round, for a round whose commits it could not bring
// back. It holds the round's runner lock, so it runs only when no runner
// does, and it records what it did beside the round's record.
func (s Store) BringBack(id string) (Record, error) {
	r, dir, lock, err := s.lockFinished(id)
	if err != nil {
		return r, err
	}
	defer lock.Close()
	if r.ResultBranch != "" {
		return r, fmt.Errorf("round %s was brought back as %s", id, r.ResultBranch)
	}
	if _, err := os.Stat(r.Clone); err != nil {
		return r, fmt.Errorf("round %s has no clone: %w", id, err)
	}
	r.recordCollection(r.collectImplementation(dir))
	if err := writeReviewRecord(laterPath(dir), &Record{Implementation: r.Implementation}); err != nil {
		return r, err
	}
	if r.BringBackError != "" {
		return r, errors.New(r.BringBackError)
	}
	return r, nil
}

// lockFinished takes the runner lock of an implement round that no runner
// holds, and then reads its record, so that what another command did
// meanwhile is seen. It refuses a round whose recorded clone is not in the
// round's own folder.
func (s Store) lockFinished(id string) (r Record, dir string, lock *os.File, err error) {
	dir, err = filepath.Abs(s.reviewDir(id))
	if err != nil {
		return r, dir, nil, err
	}
	lock, err = openLock(runnerLock(dir), os.O_RDWR, syscall.LOCK_EX, 0)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		if r, err := s.Show(id); err == nil && !r.active() {
			return r, dir, nil, fmt.Errorf("round %s has ended, but its runner or another bay command still holds it; try again", id)
		}
		return r, dir, nil, fmt.Errorf("round %s is still running", id)
	}
	if errors.Is(err, os.ErrNotExist) {
		return r, dir, nil, fmt.Errorf("round %s not found", id)
	}
	if err != nil {
		return r, dir, nil, err
	}
	r, err = s.Show(id)
	if err == nil && r.Implementation == nil {
		err = fmt.Errorf("round %s is not an implement round", id)
	}
	// The lock covers this round's folder only, and the paths of the clone,
	// the snapshots and the temporary folder all come from the recorded one.
	if own := filepath.Join(dir, "clone"); err == nil && r.Clone != own {
		err = fmt.Errorf("round %s records its clone at %q, not in its own folder at %q, so nothing was changed", id, r.Clone, own)
	}
	if err != nil {
		lock.Close()
		return r, dir, nil, err
	}
	return r, dir, lock, nil
}

// laterPath holds what a later bring-back, or the removal of the clone,
// found and did. The runner writes record.json only; bay agent bring-back
// and bay agent remove-clone write this file only.
func laterPath(dir string) string { return filepath.Join(dir, "bring-back.json") }

func (r *Record) recordCollection(bringBackErr, inspectErr error) {
	r.BringBackError, r.InspectError = "", ""
	if bringBackErr != nil {
		r.BringBackError = bringBackErr.Error()
	}
	if inspectErr != nil {
		r.InspectError = inspectErr.Error()
	}
}

// bringBack creates the branch in the repository at the commit, which
// it fetches from the snapshot by its object ID. It writes no ref but the
// new branch, which it creates only if no branch has that name in any
// letter case, no worktree is on such a branch, and the repository then
// holds all of the commit's history.
func (r *Record) bringBack(dir string, s *snapshot, ref, commit string) error {
	repository := "--git-dir=" + r.Repository
	kept := fmt.Sprintf("; the commits stay in %s", r.Clone)
	branches, err := gitOutput(dir, repository, "for-each-ref", "--format=%(refname)", "refs/heads/")
	if err != nil {
		return err
	}
	for name := range strings.SplitSeq(branches, "\n") {
		if strings.EqualFold(name, ref) {
			return fmt.Errorf("branch %s already exists in the repository%s", strings.TrimPrefix(name, "refs/heads/"), kept)
		}
	}
	if _, err := gitOutput(dir, repository, "rev-parse", "--verify", "--quiet", ref); err == nil {
		return fmt.Errorf("branch %s already exists in the repository%s", r.ImplementBranch(), kept)
	}
	if _, err := gitOutput(dir, repository, "symbolic-ref", "--quiet", ref); err == nil {
		return fmt.Errorf("%s is a symbolic ref in the repository%s", ref, kept)
	}
	worktrees, err := gitOutput(dir, repository, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return err
	}
	for line := range strings.SplitSeq(worktrees, "\x00") {
		if name, ok := strings.CutPrefix(line, "branch "); ok && strings.EqualFold(name, ref) {
			return fmt.Errorf("a worktree of the repository is on the unborn branch %s%s", strings.TrimPrefix(name, "refs/heads/"), kept)
		}
	}
	// The repository may be on another disk than the snapshot.
	if _, err := spareSpace(r.Repository); err != nil {
		return fmt.Errorf("%w%s", err, kept)
	}
	_, err = gitRunFor(fetchTimeout, dir, "", repository, "-c", "fetch.bundleURI=", "-c", "fetch.fsckObjects=true",
		"-c", "protocol.file.allow=always", "fetch", "--no-tags", "--quiet", "--no-write-fetch-head",
		"--no-auto-maintenance", "--no-recurse-submodules", s.dir, commit)
	if err != nil {
		return err
	}
	if _, err := gitOutput(dir, repository, "rev-list", "--objects", "--quiet", "--missing=error", commit, "--not", "--all"); err != nil {
		return fmt.Errorf("the repository lacks part of the history of %s%s: %w", commit, kept, err)
	}
	if _, err := gitOutput(dir, repository, "update-ref", "--no-deref", ref, commit, ""); err != nil {
		return err
	}
	r.ResultBranch = r.ImplementBranch()
	return nil
}

// statusWithoutFilters runs git status with the filters that the
// repository's configuration names turned off, and without looking into
// submodules, whose configuration is not read here. The options come after
// its own, and override them.
func statusWithoutFilters(git func(args ...string) (string, error), options ...string) (string, error) {
	off, err := filtersOff(git)
	if err != nil {
		return "", err
	}
	args := append(off, "status", "--porcelain", "--untracked-files=normal", "--ignore-submodules=all")
	return git(append(args, options...)...)
}

// filtersOff returns the options that turn off each clean, smudge and
// process filter that the configuration names.
func filtersOff(git func(args ...string) (string, error)) ([]string, error) {
	const filters = "^filter\\..*\\.(clean|smudge|process|required)$"
	names, err := git("config", "--null", "--name-only", "--get-regexp", filters)
	if err != nil && !gitExited(err, 1) {
		return nil, err
	}
	var args []string
	for name := range strings.SplitSeq(names, "\x00") {
		if name == "" {
			continue
		}
		if strings.Contains(name, "=") {
			return nil, fmt.Errorf("cannot disable Git filter %q", name)
		}
		var value string
		if strings.HasSuffix(name, ".required") {
			value = "false"
		}
		args = append(args, "-c", name+"="+value)
	}
	return args, nil
}

func symbolicHead(head string, err error) (string, error) {
	if gitExited(err, 1) {
		return "", nil
	}
	return head, err
}

// CommitSummary reads the commits and ancestry of the recorded result
// from the round's snapshot, or from the repository once the snapshot was
// removed with the clone.
func (r Record) CommitSummary() (log string, rewound bool, err error) {
	if r.ResultCommit == "" || r.BaseCommit == r.ResultCommit {
		return "", false, nil
	}
	s := snapshot{dir: r.snapshotPath()}
	dir := filepath.Dir(r.Clone)
	if r.CloneRemoved != nil {
		s.dir = r.Repository
	}
	log, logErr := s.git(dir, "log", "--oneline", "--no-decorate", "--no-show-signature", r.BaseCommit+".."+r.ResultCommit, "--")
	_, ancestryErr := s.git(dir, "merge-base", "--is-ancestor", r.BaseCommit, r.ResultCommit)
	if gitExited(ancestryErr, 1) {
		return log, true, logErr
	}
	return log, false, errors.Join(logErr, ancestryErr)
}

// repositoryEnv lists the variables that redirect Git's repository discovery
// or object and ref lookups. Configuration variables are kept.
var repositoryEnv = []string{
	"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_COMMON_DIR", "GIT_IMPLICIT_WORK_TREE",
	"GIT_GRAFT_FILE", "GIT_SHALLOW_FILE", "GIT_NO_REPLACE_OBJECTS", "GIT_REPLACE_REF_BASE",
	"GIT_PREFIX", "GIT_NAMESPACE", "GIT_REFERENCE_BACKEND", "GIT_QUARANTINE_PATH",
}

func withoutRepositoryEnv(env []string) []string {
	return slices.DeleteFunc(env, func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return slices.Contains(repositoryEnv, name)
	})
}

func gitExited(err error, code int) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == code
}

const (
	gitTimeout   = 30 * time.Second
	fetchTimeout = 15 * time.Minute
	// gitOutputDelay is how long bay reads a git command's output after
	// the command ends.
	gitOutputDelay = 5 * time.Second
)

func cloneGitInput(clone, input string, args ...string) (string, error) {
	location := []string{"--git-dir=" + filepath.Join(clone, ".git"), "--work-tree=" + clone}
	return gitRun(clone, input, append(location, args...)...)
}

func cloneGitOutput(clone string, args ...string) (string, error) {
	location := []string{"--git-dir=" + filepath.Join(clone, ".git"), "--work-tree=" + clone}
	return gitOutput(clone, append(location, args...)...)
}

func gitOutput(dir string, args ...string) (string, error) {
	return gitRun(dir, "", args...)
}

func gitRun(dir, input string, args ...string) (string, error) {
	return gitRunFor(gitTimeout, dir, input, args...)
}

func gitRunFor(timeout time.Duration, dir, input string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	flags := []string{"--no-optional-locks", "--no-replace-objects", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null"}
	cmd := baygit.Command(ctx, append(flags, args...)...)
	cmd.Dir = dir
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	cmd.Env = slices.DeleteFunc(withoutRepositoryEnv(cmd.Env), func(entry string) bool {
		return strings.HasPrefix(entry, "GIT_CONFIG=")
	})
	// A clone's promisor remote would otherwise run its transport for a
	// missing object.
	cmd.Env = append(cmd.Env, "GIT_NO_LAZY_FETCH=1")
	// Git's output can arrive after it exits on a loaded machine; the
	// delay bounds only a pipe that a left-behind child holds open.
	cmd.WaitDelay = gitOutputDelay
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), ctx.Err())
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			return "", fmt.Errorf("git %s: %s: %w", strings.Join(args, " "), strings.TrimSpace(string(exit.Stderr)), err)
		}
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}
