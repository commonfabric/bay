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
	"unicode/utf8"
)

// ImplementRoots returns the extra writable roots for a linked worktree.
func ImplementRoots(worktree string) ([]string, error) {
	if !filepath.IsAbs(worktree) {
		return nil, fmt.Errorf("headless implement rounds require an absolute worktree path (got %q)", worktree)
	}
	gitDir, err := gitDirPath(worktree, "--git-dir")
	if err != nil {
		return nil, err
	}
	common, err := gitDirPath(worktree, "--git-common-dir")
	if err != nil {
		return nil, err
	}
	if gitDir == common {
		return nil, fmt.Errorf("headless implement rounds require a linked git worktree: its git directory is the shared git directory")
	}
	if inside, err := gitOutput(worktree, "rev-parse", "--is-inside-work-tree"); err != nil || inside != "true" {
		return nil, fmt.Errorf("headless implement rounds require a folder inside a linked git worktree, not inside a git directory")
	}
	roots := []string{filepath.Join(common, "objects"), filepath.Join(common, "refs"), filepath.Join(common, "logs")}
	// A repository that keeps its refs in the reftable format writes
	// branch updates there.
	if info, err := os.Stat(filepath.Join(common, "reftable")); err == nil && info.IsDir() {
		roots = append(roots, filepath.Join(common, "reftable"))
	}
	return append(roots, gitDir), nil
}

// OwnGitDir returns the worktree's own git folder, which holds its index
// and HEAD. Two folders in one worktree have the same one.
func OwnGitDir(worktree string) (string, error) {
	return gitDirPath(worktree, "--git-dir")
}

func gitDirPath(worktree, flag string) (string, error) {
	path, err := gitOutput(worktree, "rev-parse", "--path-format=absolute", flag)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(path) || !utf8.ValidString(path) {
		return "", fmt.Errorf("git rev-parse %s returned an invalid absolute path %q", flag, path)
	}
	return filepath.EvalSymlinks(path)
}

func worktreeHead(worktree string) string {
	head, _ := gitOutput(worktree, "rev-parse", "--verify", "--quiet", "--end-of-options", "HEAD^{commit}")
	return head
}

// Commits returns the oneline log for the HEADs recorded by the runner.
func (r Record) Commits() (string, error) {
	if r.HeadAfter == "" || r.HeadBefore == r.HeadAfter {
		return "", nil
	}
	if r.HeadBefore == "" {
		// The branch had no commit when the round started.
		return gitOutput(r.Worktree, "log", "--oneline", "--end-of-options", r.HeadAfter, "--")
	}
	return gitOutput(r.Worktree, "log", "--oneline", "--end-of-options", r.HeadBefore+".."+r.HeadAfter, "--")
}

// repositoryEnv lists the variables that point git at a repository,
// work tree, index or object store other than the one found from the
// working folder. Configuration variables are kept.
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

// gitTimeout bounds each git call, so a stalled git cannot keep a round
// and its locks open.
const gitTimeout = 30 * time.Second

func gitOutput(worktree string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = worktree
	cmd.Env = withoutRepositoryEnv(cmd.Environ())
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			return "", fmt.Errorf("git %s: %s: %w", strings.Join(args, " "), strings.TrimSpace(string(exit.Stderr)), err)
		}
		return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}
