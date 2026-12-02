package headless

import (
	"context"
	"errors"
	"fmt"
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
	status, err := gitOutput(worktree, "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return nil, err
	}
	return &Implementation{
		BaseCommit: commit, BaseBranch: strings.TrimPrefix(branch, "refs/heads/"),
		BaseDirty: status != "", Repository: repository,
	}, nil
}

func (r Record) cloneBase(dir string) error {
	if _, err := gitOutput(dir, "clone", "--quiet", "--shared", "--no-checkout", "--", r.Repository, r.Clone); err != nil {
		return fmt.Errorf("cloning repository: %w", err)
	}
	if _, err := cloneGitOutput(r.Clone, "checkout", "--quiet", "-b", r.ImplementBranch(), r.BaseCommit); err != nil {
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
	status, statusErr := cloneStatus(r.Clone)
	if statusErr == nil {
		r.DirtyAfter = new(status != "")
	}
	if err := errors.Join(commitErr, headErr, statusErr); err != nil {
		return fmt.Errorf("inspecting clone: %w", err)
	}
	if commit == r.BaseCommit {
		return nil
	}

	repository := "--git-dir=" + r.Repository
	staged := "refs/headless/" + r.ID()
	if _, err := gitOutput(dir, repository, "fetch", "--no-tags", "--quiet", "--no-write-fetch-head",
		"--no-auto-maintenance", "--no-recurse-submodules", r.Clone, "+"+ref+":"+staged); err != nil {
		return err
	}
	_, createErr := gitOutput(dir, repository, "update-ref", "--no-deref", ref, commit, "")
	if createErr == nil {
		r.ResultBranch = r.ImplementBranch()
	}
	_, cleanupErr := gitOutput(dir, repository, "update-ref", "-d", staged)
	return errors.Join(createErr, cleanupErr)
}

// cloneStatus disables clean filters before Git compares files with the index.
func cloneStatus(clone string) (string, error) {
	const filters = "^filter\\..*\\.(clean|process|required)$"
	names, err := cloneGitOutput(clone, "config", "--null", "--name-only", "--get-regexp", filters)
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
	return cloneGitOutput(clone, append(args, "status", "--porcelain", "--untracked-files=normal")...)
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
	cmd.Env = withoutRepositoryEnv(cmd.Environ())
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
