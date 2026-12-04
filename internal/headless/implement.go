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
// brings its branch back. It returns the bring-back error and the error
// from inspecting the clone separately.
func (r *Record) collectImplementation(dir string) (bringBackErr, inspectErr error) {
	ref := "refs/heads/" + r.ImplementBranch()
	commit, commitErr := cloneGitOutput(r.Clone, "rev-parse", "--verify", ref+"^{commit}")
	r.ResultCommit = commit
	head, headErr := symbolicHead(cloneGitOutput(r.Clone, "symbolic-ref", "--quiet", "--no-recurse", "HEAD"))
	if headErr == nil {
		r.HeadOnBranch = new(head == ref)
		r.HeadAfter = strings.TrimPrefix(head, "refs/heads/")
		if head == "" {
			if at, err := cloneGitOutput(r.Clone, "rev-parse", "--short", "HEAD"); err == nil {
				r.HeadAfter = "detached at " + at
			}
		}
	}
	keep := []string{r.BaseCommit}
	if commitErr == nil {
		keep = append(keep, ref)
	}
	stray, strayErr := r.strayCommits(keep...)
	r.Stray = stray
	status, statusErr := statusWithoutFilters(func(args ...string) (string, error) { return cloneGitOutput(r.Clone, args...) })
	if statusErr == nil {
		r.DirtyAfter = new(status != "")
	}
	inspectErr = errors.Join(headErr, statusErr, strayErr)
	if inspectErr != nil {
		inspectErr = fmt.Errorf("inspecting clone: %w", inspectErr)
	}
	if commitErr != nil {
		return commitErr, inspectErr
	}
	if commit == r.BaseCommit {
		return nil, inspectErr
	}
	return r.bringBack(dir, ref, commit), inspectErr
}

// strayCommits lists the commits made in the clone that neither its
// round branch nor the repository holds: on other branches or tags, at
// a detached HEAD, or only in a reflog.
func (r Record) strayCommits(held ...string) (string, error) {
	args := []string{"log", "--oneline", "--no-show-signature", "--branches", "--tags", "--reflog", "HEAD", "--not"}
	args = append(append(args, held...), "--remotes", "--")
	return cloneGitOutput(r.Clone, args...)
}

// BringBack brings a finished round's commits back, as the runner does
// at the end of a round, for a round whose commits it could not bring
// back. It holds the round's runner lock, so it runs only when no runner
// does, and it records what it did beside the round's record.
func (s Store) BringBack(id string) (Record, error) {
	dir, err := filepath.Abs(s.reviewDir(id))
	if err != nil {
		return Record{}, err
	}
	lock, err := openLock(runnerLock(dir), os.O_RDWR, syscall.LOCK_EX, 0)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return Record{}, fmt.Errorf("round %s is still running", id)
	}
	if err != nil {
		return Record{}, err
	}
	defer lock.Close()
	// Read under the lock, so that a bring-back that finished meanwhile
	// is seen.
	r, err := s.Show(id)
	if err != nil {
		return r, err
	}
	if r.Implementation == nil {
		return r, fmt.Errorf("round %s is not an implement round", id)
	}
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

// laterPath holds what a later bring-back found and did. The runner
// writes record.json only; bay agent bring-back writes this file only.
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

// bringBack creates the branch in the repository at the commit read from
// the clone. It fetches that commit, not the branch, so a later change
// to the clone's branch is not taken, and it writes no ref but the new
// branch, which it creates only if no ref of that name exists, no
// worktree has it checked out, and the repository holds all of the
// commit's history.
func (r *Record) bringBack(dir, ref, commit string) error {
	repository := "--git-dir=" + r.Repository
	if _, err := gitOutput(dir, repository, "rev-parse", "--verify", "--quiet", ref); err == nil {
		return fmt.Errorf("branch %s already exists in the repository; the commits stay in %s", r.ImplementBranch(), r.Clone)
	}
	if _, err := gitOutput(dir, repository, "symbolic-ref", "--quiet", ref); err == nil {
		return fmt.Errorf("%s is a symbolic ref in the repository; the commits stay in %s", ref, r.Clone)
	}
	worktrees, err := gitOutput(dir, repository, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return err
	}
	if slices.Contains(strings.Split(worktrees, "\x00"), "branch "+ref) {
		return fmt.Errorf("a worktree of the repository is on the unborn branch %s; the commits stay in %s", r.ImplementBranch(), r.Clone)
	}
	if _, err := gitOutput(dir, repository, "-c", "uploadpack.allowAnySHA1InWant=true", "-c", "fetch.bundleURI=",
		"fetch", "--no-tags", "--quiet", "--no-write-fetch-head", "--no-auto-maintenance", "--no-recurse-submodules",
		r.Clone, commit); err != nil {
		return err
	}
	if _, err := gitOutput(dir, repository, "rev-list", "--objects", "--quiet", "--missing=error", commit, "--not", "--all"); err != nil {
		return fmt.Errorf("the repository lacks part of the history of %s; the commits stay in %s: %w", commit, r.Clone, err)
	}
	if _, err := gitOutput(dir, repository, "update-ref", "--no-deref", ref, commit, ""); err != nil {
		return err
	}
	r.ResultBranch = r.ImplementBranch()
	return nil
}

// statusWithoutFilters runs git status with the filters that the
// repository's configuration names turned off, and without looking into
// submodules, whose configuration is not read here.
func statusWithoutFilters(git func(args ...string) (string, error)) (string, error) {
	off, err := filtersOff(git)
	if err != nil {
		return "", err
	}
	return git(append(off, "status", "--porcelain", "--untracked-files=normal", "--ignore-submodules=all")...)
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

// CommitSummary reads the commits and ancestry of the recorded result.
func (r Record) CommitSummary() (log string, rewound bool, err error) {
	if r.ResultCommit == "" || r.BaseCommit == r.ResultCommit {
		return "", false, nil
	}
	log, logErr := cloneGitOutput(r.Clone, "log", "--oneline", "--no-show-signature", r.BaseCommit+".."+r.ResultCommit, "--")
	_, ancestryErr := cloneGitOutput(r.Clone, "merge-base", "--is-ancestor", r.BaseCommit, r.ResultCommit)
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

const gitTimeout = 30 * time.Second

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
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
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
	cmd.WaitDelay = checkInterval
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
