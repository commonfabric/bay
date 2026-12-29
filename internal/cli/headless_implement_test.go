package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/headless"
	"github.com/commonfabric/bay/internal/manifest"
)

type implementFixture struct {
	reviewFixture
	gitPath string
	repo    string
	bay     string
}

func newImplementFixture(t *testing.T, mode string) implementFixture {
	t.Helper()
	f := newReviewFixture(t, mode, false)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(git, filepath.Join(f.dir, "bin", "git")); err != nil {
		t.Fatal(err)
	}
	f.env = slices.DeleteFunc(f.env, func(entry string) bool { return strings.HasPrefix(entry, "GIT_") })
	f.setenv("GIT_CONFIG_NOSYSTEM", "1")
	f.setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	f.setenv("GIT_AUTHOR_NAME", "Bay Fixture")
	f.setenv("GIT_AUTHOR_EMAIL", "bay@example.test")
	f.setenv("GIT_COMMITTER_NAME", "Bay Fixture")
	f.setenv("GIT_COMMITTER_EMAIL", "bay@example.test")
	return implementFixture{f, git, filepath.Join(f.dir, "repository"), filepath.Join(f.dir, "worktree")}
}

func (f implementFixture) git(dir string, args ...string) string {
	f.t.Helper()
	cmd := exec.Command(f.gitPath, append([]string{"-C", dir}, args...)...)
	cmd.Env = f.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (f implementFixture) initRepository() (parent, base string) {
	f.t.Helper()
	if err := os.Mkdir(f.repo, 0o700); err != nil {
		f.t.Fatal(err)
	}
	f.git(f.repo, "init", "-q", "-b", "main")
	f.git(f.repo, "commit", "--allow-empty", "-m", "initial commit")
	parent = f.git(f.repo, "rev-parse", "HEAD")
	f.git(f.repo, "worktree", "add", "-b", "bay-branch", f.bay)
	f.write("worktree/tracked", "committed contents\n")
	f.git(f.bay, "add", "tracked")
	f.git(f.bay, "commit", "-m", "starting commit")
	base = f.git(f.bay, "rev-parse", "HEAD")
	return parent, base
}

func (f implementFixture) startImplement(args ...string) *exec.Cmd {
	return f.start(append([]string{"codex", "--role", "implement"}, args...)...)
}

func (f implementFixture) checkAbsent(path string) {
	f.t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		f.t.Fatalf("expected %s to be absent, stat returned %v", path, err)
	}
}

func TestHeadlessImplementRefusesWithoutRepositoryOrCommit(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-none")
	f.run(f.startImplement(), "need a Git repository", false)
	f.checkAbsent(filepath.Join(f.dir, "data", "bay", "headless"))
	f.git(f.bay, "init", "-q")
	f.run(f.startImplement(), "need a starting commit", false)
	f.checkAbsent(filepath.Join(f.dir, "data", "bay", "headless"))
}

func TestHeadlessImplementCloneFailureAfterGate(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-none")
	f.initRepository()
	if err := os.Symlink(buildHeadlessHelper(t), filepath.Join(f.dir, "bin", "load-gate")); err != nil {
		t.Fatal(err)
	}
	f.run(f.startImplement(), "r1\n", true)
	f.waitForFile("at-gate")
	r := f.show("r1")
	if r.Implementation == nil || r.State != headless.Waiting || r.Clone == "" {
		t.Fatalf("waiting round = %+v, implementation = %+v", r, r.Implementation)
	}
	f.checkAbsent(r.Clone)
	if err := os.Rename(f.repo, f.repo+"-moved"); err != nil {
		t.Fatal(err)
	}
	f.write("admit", "")
	f.run(f.command("agent", "wait", "r1", "--timeout", "30s"), "cloning repository", false)
	r = f.show("r1")
	if r.State != headless.Failed || r.ExitCode != nil || r.Started != nil || r.ConversationID != "" {
		t.Fatalf("round after clone failure = %+v", r)
	}
	f.checkAbsent(r.EventsPath)
	f.run(f.command("agent", "show", "r1"), "Clone: "+r.Clone, true)
}

func TestHeadlessImplementBringsBackOnlyCloneCommits(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-two")
	_, base := f.initRepository()
	f.git(f.repo, "branch", "other-bay")
	f.write("repository/stashed", "stash content\n")
	f.git(f.repo, "stash", "push", "--include-untracked", "-m", "existing stash")
	f.write("worktree/tracked", "dirty contents\n")
	f.write("worktree/local-only", "uncommitted file\n")
	refs := f.git(f.repo, "show-ref")
	stash := f.git(f.repo, "stash", "list")
	status := f.git(f.bay, "status", "--porcelain")
	index := f.git(f.bay, "rev-parse", "--path-format=absolute", "--git-path", "index")
	beforeIndex, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}

	start := f.startImplement("--model", "model-test")
	for _, key := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY"} {
		start.Env = append(start.Env, key+"="+filepath.Join(f.dir, "wrong", key))
	}
	if got := f.run(start, "r1", true); got != "r1\n" {
		t.Fatalf("start output = %q", got)
	}
	f.write("release", "")
	f.run(f.command("agent", "wait", "r1"), "result.md", true)
	r := f.show("r1")
	common := f.git(f.bay, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if r.Implementation == nil || r.State != headless.Done || r.Role != headless.Implement ||
		r.BaseCommit != base || r.BaseBranch != "bay-branch" || !r.BaseDirty || r.Repository != common ||
		r.HeadOnBranch == nil || !*r.HeadOnBranch || r.DirtyAfter == nil || *r.DirtyAfter ||
		r.ResultBranch != "implement/r1" || r.BringBackError != "" {
		t.Fatalf("implement round = %+v, implementation = %+v", r, r.Implementation)
	}
	if got := f.git(f.repo, "rev-parse", r.ResultBranch); got != r.ResultCommit || got == base {
		t.Fatalf("imported tip = %s, record = %+v", got, r.Implementation)
	}
	f.checkAbsent(filepath.Join(r.Clone, "local-only"))
	if data, err := os.ReadFile(filepath.Join(r.Clone, "tracked")); err != nil || string(data) != "committed contents\n" {
		t.Fatalf("tracked file in clone = %q, %v", data, err)
	}
	var gotRefs []string
	for line := range strings.SplitSeq(f.git(f.repo, "show-ref"), "\n") {
		if line != r.ResultCommit+" refs/heads/implement/r1" {
			gotRefs = append(gotRefs, line)
		}
	}
	if strings.Join(gotRefs, "\n") != refs || f.git(f.repo, "stash", "list") != stash {
		t.Fatalf("repository refs or stash changed: %v", gotRefs)
	}
	if data, err := os.ReadFile(index); err != nil || !slices.Equal(data, beforeIndex) {
		t.Fatalf("bay index changed: %v", err)
	}
	if f.git(f.bay, "symbolic-ref", "--short", "HEAD") != "bay-branch" ||
		f.git(f.bay, "status", "--porcelain") != status ||
		f.read("worktree/tracked") != "dirty contents\n" || f.read("worktree/local-only") != "uncommitted file\n" {
		t.Fatal("bay worktree changed")
	}
	show := f.run(f.command("agent", "show", "r1"), "second implementation commit", true)
	for _, want := range []string{
		"Starting commit " + base + " (bay-branch)",
		"the bay had uncommitted changes, which the round did not see",
		"first implementation commit", "Branch brought back: implement/r1", "Clone: " + r.Clone,
	} {
		if !strings.Contains(show, want) {
			t.Errorf("show missing %q:\n%s", want, show)
		}
	}
	f.run(f.command("agent", "ls"), "r1\tdone\tlabs/b1001\timplement\t-\tmodel-test\n", true)
}

func TestHeadlessImplementWithoutCommitReportsDirtyDetachedClone(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-dirty")
	_, base := f.initRepository()
	f.git(f.bay, "checkout", "--detach")
	refs := f.git(f.repo, "show-ref")
	f.run(f.startImplement("--bay", "b1001", "--dock", "labs"), "r1\n", true)
	f.write("release", "")
	f.run(f.command("agent", "wait", "r1"), "result.md", true)
	r := f.show("r1")
	if r.Implementation == nil || r.BaseBranch != "" || r.BaseDirty || r.ResultCommit != base ||
		r.DirtyAfter == nil || !*r.DirtyAfter || r.HeadOnBranch == nil || *r.HeadOnBranch ||
		r.ResultBranch != "" || r.BringBackError != "" {
		t.Fatalf("implement round = %+v, implementation = %+v", r, r.Implementation)
	}
	if got := f.git(f.repo, "show-ref"); got != refs {
		t.Fatalf("no-commit round changed refs:\n%s", got)
	}
	show := f.run(f.command("agent", "show", "r1"), "no commits", true)
	for _, want := range []string{"(detached HEAD)", "uncommitted changes left in " + r.Clone, "HEAD left implement/r1"} {
		if !strings.Contains(show, want) {
			t.Errorf("show missing %q:\n%s", want, show)
		}
	}
}

func TestHeadlessImplementLeavesExistingResultBranchAlone(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-two")
	parent, _ := f.initRepository()
	f.git(f.repo, "branch", "implement/r1", parent)
	// A ref of the owner's under refs/headless is not bay's to write.
	f.git(f.repo, "update-ref", "refs/headless/r1", parent)
	refs := f.git(f.repo, "show-ref")
	f.run(f.startImplement("--model", "model-test"), "r1\n", true)
	f.write("release", "")
	f.run(f.command("agent", "wait", "r1", "--print"), "the commits were not brought back: branch implement/r1 already exists", false)
	r := f.show("r1")
	if r.Implementation == nil || r.State != headless.Failed || r.ResultBranch != "" || r.BringBackError == "" ||
		r.ResultCommit != f.git(r.Clone, "rev-parse", "refs/heads/implement/r1") || r.ResultCommit == parent ||
		!strings.Contains(r.BringBackError, "branch implement/r1 already exists") {
		t.Fatalf("implement round = %+v, implementation = %+v", r, r.Implementation)
	}
	if got := f.git(f.repo, "show-ref"); got != refs {
		t.Fatalf("failed import changed refs:\n%s", got)
	}
	f.run(f.command("agent", "show", "r1"), "Bring-back error:", true)
}

func TestHeadlessImplementReportsRewoundBranch(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-reset")
	parent, base := f.initRepository()
	f.run(f.startImplement(), "r1\n", true)
	f.write("release", "")
	f.run(f.command("agent", "wait", "r1"), "result.md", true)
	r := f.show("r1")
	if r.Implementation == nil || r.ResultCommit != parent || r.BaseCommit != base || r.ResultBranch != "implement/r1" ||
		f.git(f.repo, "rev-parse", "implement/r1") != parent {
		t.Fatalf("implement round = %+v, implementation = %+v", r, r.Implementation)
	}
	f.run(f.command("agent", "show", "r1"), "the round's branch no longer contains its starting commit", true)
}

func TestHeadlessImplementDoesNotBlockClose(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-two")
	f.initRepository()
	f.setenv("BAY_TEST_FAKE_CLOSE", "1")
	if err := manifest.LockedUpdate(f.manifestPath(), func(m *manifest.Manifest) error {
		d := m.FindDock("labs")
		d.Path = f.repo
		d.Bays[0].Type = manifest.BayTypeWorktree
		d.Bays[0].Worktree = &manifest.WorktreeAttrs{Branch: "bay-branch"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.run(f.startImplement("--model", "model-test"), "r1\n", true)
	f.waitRunning("r1")
	f.checkAbsent(filepath.Join(f.dir, "data", "bay", "headless", "folders"))

	closeCmd := f.command("close", "b1001", "--dock", "labs", "--force")
	closeCmd.Dir = f.repo
	f.run(closeCmd, "", true)
	f.checkAbsent(f.bay)
	f.write("release", "")
	waitCmd := f.command("agent", "wait", "r1")
	waitCmd.Dir = f.repo
	f.run(waitCmd, "result.md", true)
	f.git(f.repo, "rev-parse", "--verify", "refs/heads/implement/r1")
}

// killRunner kills the runner of a round.
func (f implementFixture) killRunner(id string) {
	f.t.Helper()
	var pid int
	if _, err := fmt.Sscan(f.read("runner-"+id), &pid); err != nil || pid <= 0 {
		f.t.Fatalf("bad runner pid %d: %v", pid, err)
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := proc.Kill(); err != nil {
		f.t.Fatal(err)
	}
}

func TestHeadlessImplementRunnerDeathLeavesClone(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-two")
	f.initRepository()
	refs := f.git(f.repo, "show-ref")
	f.run(f.startImplement("--model", "model-test"), "r1\n", true)
	f.waitRunning("r1")
	f.killRunner("r1")
	f.run(f.command("agent", "wait", "r1"), "implement round broken-off", false)
	r := f.show("r1")
	if r.Implementation == nil || r.State != headless.BrokenOff || f.git(r.Clone, "log", "-1", "--format=%s") != "second implementation commit" {
		t.Fatalf("broken-off round = %+v, implementation = %+v", r, r.Implementation)
	}
	f.run(f.command("agent", "show", "r1"), "Clone: "+r.Clone, true)
	f.write("release", "")
	f.waitForFile(filepath.Join("data", "bay", "headless", "reviews", "r1", "result.md"))
	if got := f.git(f.repo, "show-ref"); got != refs {
		t.Fatalf("broken-off round changed refs:\n%s", got)
	}
	f.run(f.command("agent", "bring-back", "r1"), "implement/r1\n", true)
	r = f.show("r1")
	if got := f.git(f.repo, "rev-parse", "refs/heads/implement/r1"); r.ResultBranch != "implement/r1" || got != r.ResultCommit {
		t.Fatalf("after bring-back of a broken-off round: branch at %s, implementation = %+v", got, r.Implementation)
	}
}

func TestHeadlessImplementLeavesAnUnbornWorktreeBranchAlone(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-two")
	f.initRepository()
	f.git(f.repo, "worktree", "add", "--orphan", "-b", "implement/r1", filepath.Join(f.dir, "orphan"))
	refs := f.git(f.repo, "show-ref")
	f.run(f.startImplement("--model", "model-test"), "r1\n", true)
	f.write("release", "")
	f.run(f.command("agent", "wait", "r1"), "unborn branch implement/r1", false)
	if got := f.git(f.repo, "show-ref"); got != refs {
		t.Fatalf("repository refs changed:\n%s", got)
	}
}

func TestHeadlessImplementStartsWhenTheDefaultBranchHasTheRoundsName(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-two")
	f.initRepository()
	// The clone makes a local branch for the repository's default branch.
	f.git(f.repo, "branch", "-m", "implement/r1")
	f.run(f.startImplement("--model", "model-test"), "r1\n", true)
	f.write("release", "")
	f.run(f.command("agent", "wait", "r1"), "already exists", false)
	if r := f.show("r1"); r.State != headless.Failed || !strings.Contains(r.BringBackError, "already exists") {
		t.Fatalf("implement round = %+v, implementation = %+v", r, r.Implementation)
	}
}

func TestHeadlessImplementCloneSeesTheRepositorysRemotesAndSettings(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-two")
	parent, base := f.initRepository()
	f.git(f.repo, "update-ref", "refs/remotes/origin/main", base)
	f.git(f.repo, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	f.git(f.repo, "config", "user.name", "Repository Name")
	f.git(f.repo, "config", "core.hooksPath", "/nowhere")
	f.run(f.startImplement("--model", "model-test"), "r1\n", true)
	f.write("release", "")
	f.run(f.command("agent", "wait", "r1"), "result.md", true)
	r := f.show("r1")
	if got := f.git(r.Clone, "rev-parse", "refs/remotes/origin/main"); got != base {
		t.Errorf("origin/main in the clone = %s, want the repository's %s", got, base)
	}
	if got := f.git(r.Clone, "symbolic-ref", "refs/remotes/origin/HEAD"); got != "refs/remotes/origin/main" {
		t.Errorf("origin/HEAD in the clone = %s", got)
	}
	if got := f.git(r.Clone, "rev-parse", "refs/remotes/source/main"); got != parent {
		t.Errorf("source/main in the clone = %s, want %s", got, parent)
	}
	if got := f.git(r.Clone, "config", "--local", "user.name"); got != "Repository Name" {
		t.Errorf("user.name in the clone = %q", got)
	}
	cmd := exec.Command(f.gitPath, "-C", r.Clone, "config", "--local", "core.hooksPath")
	cmd.Env = f.env
	if out, err := cmd.Output(); err == nil {
		t.Errorf("the clone has the repository's hooks path %q", out)
	}
}

func TestHeadlessImplementReportsCommitsOffItsBranch(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-stray")
	f.initRepository()
	refs := f.git(f.repo, "show-ref")
	f.run(f.startImplement(), "r1\n", true)
	f.write("release", "")
	f.run(f.command("agent", "wait", "r1"), "Commits in the clone that were not brought back:", true)
	r := f.show("r1")
	if !strings.Contains(r.Stray, "stray commit") || r.ResultBranch != "" {
		t.Fatalf("implementation = %+v", r.Implementation)
	}
	if got := f.git(f.repo, "show-ref"); got != refs {
		t.Fatalf("repository refs changed:\n%s", got)
	}
	f.run(f.command("agent", "show", "r1"), "stray commit", true)
	f.run(f.command("agent", "ls", "--all", "--clones"), "commits off its branch", true)
}

func TestHeadlessImplementBringsBackLater(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-two")
	parent, _ := f.initRepository()
	f.git(f.repo, "branch", "implement/r1", parent)
	f.run(f.startImplement("--model", "model-test"), "r1\n", true)
	f.write("release", "")
	f.run(f.command("agent", "wait", "r1"), "already exists", false)
	f.run(f.command("agent", "ls", "--all", "--clones"), "not brought back", true)
	f.git(f.repo, "branch", "-D", "implement/r1")
	f.run(f.command("agent", "bring-back", "r1"), "implement/r1\n", true)
	r := f.show("r1")
	if got := f.git(f.repo, "rev-parse", "refs/heads/implement/r1"); r.ResultBranch != "implement/r1" || got != r.ResultCommit {
		t.Fatalf("after bring-back: branch at %s, implementation = %+v", got, r.Implementation)
	}
	f.run(f.command("agent", "ls", "--all", "--clones"), "brought back as implement/r1", true)
	f.run(f.command("agent", "bring-back", "r1"), "was brought back as implement/r1", false)
}

// logGit puts a wrapper in place of git that logs the folder and
// arguments of each call to git.log.
func (f implementFixture) logGit() string {
	f.t.Helper()
	log := filepath.Join(f.dir, "git.log")
	if err := os.WriteFile(log, nil, 0o600); err != nil {
		f.t.Fatal(err)
	}
	wrapper := filepath.Join(f.dir, "bin", "git")
	if err := os.Remove(wrapper); err != nil {
		f.t.Fatal(err)
	}
	script := "#!/bin/sh\nprintf '%s\\t%s\\n' \"$PWD\" \"$*\" >> " + strconv.Quote(log) + "\nexec " + strconv.Quote(f.gitPath) + " \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0o700); err != nil {
		f.t.Fatal(err)
	}
	return log
}

func TestHeadlessImplementRunsNoGitInTheCloneAfterCodex(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-hostile")
	parent, _ := f.initRepository()
	// The branch exists at first, so that the commits come back later,
	// through bay agent bring-back.
	f.git(f.repo, "branch", "implement/r1", parent)
	log := f.logGit()
	f.run(f.startImplement(), "r1\n", true)
	f.write("release", "")
	f.run(f.command("agent", "wait", "r1"), "Commits in the clone that were not brought back:", false)
	f.run(f.command("agent", "show", "r1"), "Submodule commits", true)
	f.run(f.command("agent", "ls", "--all", "--clones"), "not brought back, commits off its branch, submodule commits, uncommitted changes", true)
	f.git(f.repo, "branch", "-D", "implement/r1")
	f.run(f.command("agent", "bring-back", "r1"), "implement/r1\n", true)
	r := f.show("r1")
	if r.ResultBranch != "implement/r1" || !strings.Contains(r.Stray, "hidden commit") ||
		!slices.Equal(r.Submodules, []string{"sub"}) || r.DirtyAfter == nil || !*r.DirtyAfter || r.InspectError != "" {
		t.Fatalf("round = %+v, implementation = %+v", r, r.Implementation)
	}
	f.checkAbsent(filepath.Join(f.dir, "evil-ran"))
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	_, after, ok := strings.Cut(string(data), "codex-ended\n")
	if !ok {
		t.Fatalf("git log has no end of Codex:\n%s", data)
	}
	if !strings.Contains(after, "status") || !strings.Contains(after, "fetch") {
		t.Fatalf("git log after Codex has no status or fetch:\n%s", after)
	}
	clone := filepath.Clean(r.Clone)
	for line := range strings.SplitSeq(strings.TrimSpace(after), "\n") {
		cwd, args, _ := strings.Cut(line, "\t")
		if cwd == clone || strings.Contains(args, "--git-dir="+filepath.Join(clone, ".git")) || strings.Contains(args, " "+clone) {
			t.Errorf("git ran in the clone after Codex: %s", line)
		}
	}
}

func TestHeadlessImplementLeavesABranchDifferingInCaseAlone(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-two")
	parent, _ := f.initRepository()
	f.git(f.repo, "branch", "Implement/r1", parent)
	f.git(f.repo, "pack-refs", "--all")
	refs := f.git(f.repo, "for-each-ref")
	f.run(f.startImplement("--model", "model-test"), "r1\n", true)
	f.write("release", "")
	f.run(f.command("agent", "wait", "r1"), "branch Implement/r1 already exists", false)
	if got := f.git(f.repo, "for-each-ref"); got != refs {
		t.Fatalf("repository refs changed:\n%s", got)
	}
}

func TestHeadlessImplementKeepsTheLastSnapshotHoldingTheCommits(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-two")
	parent, _ := f.initRepository()
	f.git(f.repo, "branch", "implement/r1", parent)
	f.run(f.startImplement("--model", "model-test"), "r1\n", true)
	f.write("release", "")
	f.run(f.command("agent", "wait", "r1"), "already exists", false)
	r := f.show("r1")
	// The clone loses the round's objects before a later bring-back.
	if err := os.RemoveAll(filepath.Join(r.Clone, ".git", "objects")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(r.Clone, ".git", "objects"), 0o755); err != nil {
		t.Fatal(err)
	}
	f.git(f.repo, "branch", "-D", "implement/r1")
	f.run(f.command("agent", "bring-back", "r1"), "lacks commit", false)
	f.git(r.SnapshotDir(), "cat-file", "-e", r.ResultCommit+"^{commit}")
	entries, err := os.ReadDir(filepath.Dir(r.Clone))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "snapshot-") || strings.HasSuffix(entry.Name(), ".old") {
			t.Errorf("left behind %s", entry.Name())
		}
	}
}
