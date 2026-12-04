package git

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
)

// repositoryVars are what git rev-parse --local-env-vars prints: the
// variables that say which repository, index and worktree a command is
// about. Git sets them for its hooks. GIT_ATTR_SOURCE is not among those. It
// names the commit that attributes are read from, which say how git writes
// a file.
var repositoryVars = []string{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES",
	"GIT_ATTR_SOURCE",
	"GIT_COMMON_DIR",
	"GIT_CONFIG",
	"GIT_CONFIG_COUNT",
	"GIT_CONFIG_PARAMETERS",
	"GIT_DIR",
	"GIT_GRAFT_FILE",
	"GIT_IMPLICIT_WORK_TREE",
	"GIT_INDEX_FILE",
	"GIT_NO_REPLACE_OBJECTS",
	"GIT_OBJECT_DIRECTORY",
	"GIT_PREFIX",
	"GIT_REPLACE_REF_BASE",
	"GIT_SHALLOW_FILE",
	"GIT_WORK_TREE",
}

// environ is the environment without the variables that name a repository.
func environ() []string {
	return slices.DeleteFunc(os.Environ(), func(v string) bool {
		name, _, _ := strings.Cut(v, "=")
		return slices.Contains(repositoryVars, name)
	})
}

// Command is exec.CommandContext for git, about the repository that its
// arguments name and no other.
func Command(ctx context.Context, args ...string) *exec.Cmd {
	return program(ctx, "git", args...)
}

func program(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = environ()
	return cmd
}

// unbounded is Command for what must not be stopped half done.
func unbounded(args ...string) *exec.Cmd { return Command(context.Background(), args...) }
