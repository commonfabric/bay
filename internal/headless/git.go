package headless

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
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
	head, _ := gitOutput(worktree, "rev-parse", "HEAD")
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
// index or object store other than the one found from the working folder,
// as `git rev-parse --local-env-vars` prints them.
var repositoryEnv = []string{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CONFIG", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT",
	"GIT_OBJECT_DIRECTORY", "GIT_DIR", "GIT_WORK_TREE", "GIT_IMPLICIT_WORK_TREE", "GIT_GRAFT_FILE",
	"GIT_INDEX_FILE", "GIT_NO_REPLACE_OBJECTS", "GIT_REPLACE_REF_BASE", "GIT_PREFIX",
	"GIT_SHALLOW_FILE", "GIT_COMMON_DIR",
}

func withoutRepositoryEnv(env []string) []string {
	return slices.DeleteFunc(env, func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return slices.Contains(repositoryEnv, name) || strings.HasPrefix(name, "GIT_CONFIG_KEY_") || strings.HasPrefix(name, "GIT_CONFIG_VALUE_")
	})
}

func gitOutput(worktree string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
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
