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
	"time"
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
	return &Implementation{
		BaseCommit: commit, BaseBranch: strings.TrimPrefix(branch, "refs/heads/"),
		BaseDirty: dirty, Repository: repository,
	}, nil
}

func (r Record) cloneBase(dir string) error {
	if err := os.MkdirAll(r.TempDir(), 0o700); err != nil {
		return err
	}
	if _, err := gitOutput(dir, "clone", "--quiet", "--shared", "--no-checkout", "--", r.Repository, r.Clone); err != nil {
		return fmt.Errorf("cloning repository: %w", err)
	}
	// -B, because the clone may already have a local branch of that name
	// when it is the repository's default branch.
	if _, err := cloneGitOutput(r.Clone, "checkout", "--quiet", "-B", r.ImplementBranch(), r.BaseCommit); err != nil {
		return fmt.Errorf("checking out starting commit: %w", err)
	}
	return nil
}

func (r *Record) collectImplementation(dir string) error {
	ref := "refs/heads/" + r.ImplementBranch()
	commit, commitErr := cloneGitOutput(r.Clone, "rev-parse", "--verify", ref+"^{commit}")
	r.ResultCommit = commit
	head, headErr := symbolicHead(cloneGitOutput(r.Clone, "symbolic-ref", "--quiet", "--no-recurse", "HEAD"))
	if headErr == nil {
		r.HeadOnBranch = new(head == ref)
	}
	status, statusErr := statusWithoutFilters(func(args ...string) (string, error) { return cloneGitOutput(r.Clone, args...) })
	if statusErr == nil {
		r.DirtyAfter = new(status != "")
	}
	if commitErr != nil || commit == r.BaseCommit {
		return errors.Join(commitErr, inspectErr(headErr, statusErr))
	}
	return errors.Join(r.bringBack(dir, ref, commit), inspectErr(headErr, statusErr))
}

func inspectErr(errs ...error) error {
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("inspecting clone: %w", err)
	}
	return nil
}

// bringBack creates the branch in the repository at the commit read from
// the clone. It fetches that commit, not the branch, so a later change
// to the clone's branch is not taken, and it writes no ref but the new
// branch, which it creates only if no ref of that name exists.
func (r *Record) bringBack(dir, ref, commit string) error {
	repository := "--git-dir=" + r.Repository
	if _, err := gitOutput(dir, repository, "rev-parse", "--verify", "--quiet", ref); err == nil {
		return fmt.Errorf("branch %s already exists in the repository; the commits stay in %s", r.ImplementBranch(), r.Clone)
	}
	if _, err := gitOutput(dir, repository, "symbolic-ref", "--quiet", ref); err == nil {
		return fmt.Errorf("%s is a symbolic ref in the repository; the commits stay in %s", ref, r.Clone)
	}
	if _, err := gitOutput(dir, repository, "-c", "uploadpack.allowAnySHA1InWant=true", "fetch", "--no-tags", "--quiet",
		"--no-write-fetch-head", "--no-auto-maintenance", "--no-recurse-submodules", r.Clone, commit); err != nil {
		return err
	}
	if _, err := gitOutput(dir, repository, "update-ref", "--no-deref", ref, commit, ""); err != nil {
		return err
	}
	r.ResultBranch = r.ImplementBranch()
	return nil
}

// statusWithoutFilters runs git status with the clean and process
// filters that the repository's configuration names turned off, and
// without looking into submodules, whose configuration is not read here.
func statusWithoutFilters(git func(args ...string) (string, error)) (string, error) {
	const filters = "^filter\\..*\\.(clean|process|required)$"
	names, err := git("config", "--null", "--name-only", "--get-regexp", filters)
	if err != nil && !gitExited(err, 1) {
		return "", err
	}
	var args []string
	for name := range strings.SplitSeq(names, "\x00") {
		if name == "" {
			continue
		}
		if strings.Contains(name, "=") {
			return "", fmt.Errorf("cannot disable Git filter %q", name)
		}
		var value string
		if strings.HasSuffix(name, ".required") {
			value = "false"
		}
		args = append(args, "-c", name+"="+value)
	}
	return git(append(args, "status", "--porcelain", "--untracked-files=normal", "--ignore-submodules=all")...)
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

func cloneGitOutput(clone string, args ...string) (string, error) {
	location := []string{"--git-dir=" + filepath.Join(clone, ".git"), "--work-tree=" + clone}
	return gitOutput(clone, append(location, args...)...)
}

func gitOutput(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	flags := []string{"--no-optional-locks", "--no-replace-objects", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null"}
	cmd := exec.CommandContext(ctx, "git", append(flags, args...)...)
	cmd.Dir = dir
	cmd.Env = slices.DeleteFunc(withoutRepositoryEnv(cmd.Environ()), func(entry string) bool {
		return strings.HasPrefix(entry, "GIT_CONFIG=")
	})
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
