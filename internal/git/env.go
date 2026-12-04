package git

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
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
	if name == "git" && isGuarded(args) {
		cmd.Env = append(cmd.Env, guardEnv()...)
	}
	return cmd
}

// unbounded is Command for what must not be stopped half done.
func unbounded(args ...string) *exec.Cmd { return Command(context.Background(), args...) }

// guarded counts, for each folder of a repository that bay checks and did
// not make, the checks under way. git runs in them with guardConfig, so that
// no program their own configuration names is started.
var (
	guardMu sync.Mutex
	guarded = map[string]int{}
)

// guardConfig turns off what a repository's configuration can start in
// the commands bay runs: a file system monitor, hooks, an ssh command, a
// credential helper or password prompt. GIT_ALLOW_PROTOCOL, which outranks
// every protocol setting, allows only guardProtocols, which leaves out
// git's proxy command and remote helpers. A remote on this machine cannot
// be asked, since it may be in the folder that is deleted, so a repository
// with one is kept.
// guardedCmd also names the upload program, and asCheckedOut runs no
// filter.
var guardConfig = [][2]string{
	{"core.fsmonitor", "false"},
	{"core.hooksPath", os.DevNull},
	{"core.sshCommand", "ssh"},
	{"core.askPass", ""},
	{"credential.helper", ""},
	{"protocol.allow", "never"},
	{"protocol.https.allow", "always"},
	{"protocol.ssh.allow", "always"},
	{"protocol.file.allow", "always"},
}

// guardProtocols are the transports git may use in a repository that guard
// marked. Tests add file.
var guardProtocols = "https:ssh"

// guard marks a repository's folder as one that bay did not make, until
// release is called.
func guard(path string) (release func()) {
	guardMu.Lock()
	defer guardMu.Unlock()
	guarded[path]++
	return func() {
		guardMu.Lock()
		defer guardMu.Unlock()
		if guarded[path]--; guarded[path] <= 0 {
			delete(guarded, path)
		}
	}
}

// isGuardedPath reports whether guard marked a folder.
func isGuardedPath(path string) bool {
	guardMu.Lock()
	defer guardMu.Unlock()
	return guarded[path] > 0
}

// isGuarded reports whether git's arguments name, with -C, a folder that
// guard marked.
func isGuarded(args []string) bool {
	for i, a := range args {
		if a == "-C" && i+1 < len(args) {
			return isGuardedPath(args[i+1])
		}
	}
	return false
}

// guardEnv is the environment that applies guardConfig.
func guardEnv() []string {
	env := []string{fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(guardConfig)), "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=" + guardProtocols, "GIT_ASKPASS=", "SSH_ASKPASS="}
	for i, kv := range guardConfig {
		env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, kv[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, kv[1]))
	}
	return env
}
