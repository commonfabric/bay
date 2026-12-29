package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/commonfabric/bay/internal/headless"
)

// finishImplement runs one implement round to its end.
func (f implementFixture) finishImplement(ok bool, args ...string) headless.Record {
	f.t.Helper()
	f.run(f.startImplement(args...), "r1\n", true)
	f.write("release", "")
	f.run(f.command("agent", "wait", "r1"), "", ok)
	return f.show("r1")
}

func (f implementFixture) writeClone(r headless.Record, name, contents string) string {
	f.t.Helper()
	path := filepath.Join(r.Clone, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		f.t.Fatal(err)
	}
	return path
}

func TestRemoveCloneRefusesWorkThatIsNowhereElse(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-two")
	f.initRepository()
	r := f.finishImplement(true, "--model", "model-test")
	gitDir := filepath.Join(r.Clone, ".git")
	f.writeClone(r, ".git/info/exclude", "secret\nnode_modules/\n")
	remove := func(paths ...string) {
		t.Helper()
		for _, path := range paths {
			if err := os.RemoveAll(path); err != nil {
				t.Fatal(err)
			}
		}
	}
	refused := func(want string) {
		t.Helper()
		f.run(f.command("agent", "remove-clone", "r1"), want, false)
		if _, err := os.Stat(gitDir); err != nil {
			t.Fatalf("refused removal changed the clone: %v", err)
		}
	}

	path := f.writeClone(r, "new file", "new\n")
	refused("1 uncommitted file: new file")
	remove(path)

	// The snapshot does not have the clone's own exclude file, so files that
	// only it excludes count as uncommitted.
	path = f.writeClone(r, "secret", "key\n")
	refused("1 uncommitted file: secret")
	remove(path)

	// The clone's index tells Git to take the file as unchanged.
	f.git(r.Clone, "update-index", "--assume-unchanged", "first")
	f.writeClone(r, "first", "edited\n")
	refused("1 uncommitted file: first")
	f.writeClone(r, "first", "staged\n")
	f.git(r.Clone, "update-index", "--no-assume-unchanged", "first")
	f.git(r.Clone, "add", "first")
	f.writeClone(r, "first", "first\n")
	refused("1 uncommitted file: first")
	f.git(r.Clone, "add", "first")

	path = f.writeClone(r, ".git/MERGE_HEAD", r.BaseCommit+"\n")
	refused("a merge that was begun")
	remove(path)

	path = f.writeClone(r, ".git/modules/sub/HEAD", "ref: refs/heads/main\n")
	refused("the repository of a submodule")
	remove(filepath.Dir(filepath.Dir(path)))

	path = f.writeClone(r, ".git/worktrees/other/HEAD", "ref: refs/heads/main\n")
	refused("another worktree")
	remove(filepath.Dir(filepath.Dir(path)))

	log := filepath.Join(gitDir, "logs", "HEAD")
	saved, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	remove(log)
	refused("no full log")
	_, later, _ := strings.Cut(string(saved), "\n")
	f.writeClone(r, ".git/logs/HEAD", later)
	refused("no full log")
	f.writeClone(r, ".git/logs/HEAD", string(saved))

	// Work done in the clone after its branch was brought back.
	f.git(r.Clone, "commit", "--allow-empty", "-m", "later commit")
	refused("1 commit that your repository does not have")
	f.git(r.Clone, "reset", "--soft", "HEAD^")
	refused("later commit")

	f.run(f.command("agent", "remove-clone", "--force", "r1"), "r1\tremoved\t", true)
	f.checkAbsent(r.Clone)
}

func TestRemoveCloneHonoursIgnoredFilePatterns(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-two")
	f.initRepository()
	f.write("worktree/.gitignore", "secret\nnode_modules/\nout/\n")
	f.git(f.bay, "add", ".gitignore")
	f.git(f.bay, "commit", "-m", "ignore files")
	r := f.finishImplement(true, "--model", "model-test")
	f.writeClone(r, "node_modules/pkg/index.js", "x\n")
	f.writeClone(r, "out/report", "x\n")
	secret := f.writeClone(r, "secret", "key\n")
	f.run(f.command("agent", "remove-clone", "r1"), "2 ignored files: out/ (1), secret", false)
	for _, path := range []string{secret, filepath.Join(r.Clone, "out")} {
		if err := os.RemoveAll(path); err != nil {
			t.Fatal(err)
		}
	}
	// A repository in a folder that may be deleted cannot be checked.
	nested := filepath.Join(r.Clone, "node_modules", "pkg")
	f.git(nested, "init", "-q")
	f.run(f.command("agent", "remove-clone", "r1"), "cannot be checked", false)
	if err := os.RemoveAll(filepath.Join(nested, ".git")); err != nil {
		t.Fatal(err)
	}
	f.run(f.command("agent", "remove-clone", "r1"), "r1\tremoved\t", true)
}

func TestRemoveCloneKeepsTheRoundsRecord(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-two")
	f.initRepository()
	f.run(f.startImplement("--model", "model-test"), "r1\n", true)
	f.waitRunning("r1")
	f.run(f.command("agent", "remove-clone", "--force", "r1"), "still running", false)
	f.write("release", "")
	f.run(f.command("agent", "wait", "r1"), "", true)
	r := f.show("r1")

	var kept []struct {
		Number     int   `json:"number"`
		CloneBytes int64 `json:"clone_bytes"`
	}
	if err := json.Unmarshal([]byte(f.run(f.command("agent", "ls", "--all", "--clones", "--json"), "", true)), &kept); err != nil {
		t.Fatal(err)
	}
	if len(kept) != 1 || kept[0].Number != 1 || kept[0].CloneBytes <= 0 {
		t.Fatalf("kept clones = %+v", kept)
	}
	f.run(f.command("agent", "ls", "--all", "--clones"), " KB\t"+r.Clone, true)

	// Go's module cache holds folders without write permission.
	cache := filepath.Join(r.TempDir(), "mod", "pkg")
	if err := os.MkdirAll(cache, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cache, "a.go"), nil, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cache, 0o500); err != nil {
		t.Fatal(err)
	}
	refs := f.git(f.repo, "show-ref")
	f.run(f.command("agent", "remove-clone", "r1"), "r1\tremoved\t", true)
	for _, path := range []string{r.Clone, r.Clone + ".removed", r.SnapshotDir(), r.TempDir()} {
		f.checkAbsent(path)
	}
	if got := f.git(f.repo, "show-ref"); got != refs {
		t.Fatalf("repository refs changed:\n%s", got)
	}
	for _, path := range []string{r.BriefPath, r.EventsPath, r.ResultPath} {
		if _, err := os.Stat(path); err != nil {
			t.Error(err)
		}
	}
	show := f.run(f.command("agent", "show", "r1"), "Clone: removed ", true)
	if !strings.Contains(show, "second implementation commit") {
		t.Errorf("show lost the commits:\n%s", show)
	}
	if out := f.run(f.command("agent", "ls", "--all", "--clones"), "", true); out != "" {
		t.Errorf("ls --clones after removal = %q", out)
	}
	f.run(f.command("agent", "remove-clone", "r1"), "has no clone", false)
	f.run(f.command("agent", "remove-clone", "r7"), "round r7 not found", false)
}

func TestRemoveCloneAfterTheBroughtBackBranchIsDeleted(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-two")
	f.initRepository()
	f.finishImplement(true, "--model", "model-test")
	f.git(f.repo, "branch", "-D", "implement/r1")
	f.run(f.command("agent", "remove-clone", "r1"), "r1\tremoved\t", true)
}

func TestRemoveCloneRefusesCommitsNotBroughtBack(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-two")
	parent, _ := f.initRepository()
	f.git(f.repo, "branch", "implement/r1", parent)
	r := f.finishImplement(false, "--model", "model-test")
	f.run(f.command("agent", "remove-clone", "r1"), "2 commits that your repository does not have", false)
	// The kept snapshot still holds the commits when the clone does not.
	objects := filepath.Join(r.Clone, ".git", "objects")
	if err := os.RemoveAll(objects); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(objects, 0o755); err != nil {
		t.Fatal(err)
	}
	f.run(f.command("agent", "remove-clone", "r1"), "second implementation commit", false)
	f.git(r.SnapshotDir(), "cat-file", "-e", r.ResultCommit+"^{commit}")
}

func TestRemoveCloneRunsNoGitInTheClone(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-hostile")
	f.initRepository()
	r := f.finishImplement(true)
	log := f.logGit()
	out := f.run(f.command("agent", "remove-clone", "r1"), "hidden commit", false)
	for _, want := range []string{"no full log", "1 uncommitted file: work"} {
		if !strings.Contains(out, want) {
			t.Errorf("refusal misses %q:\n%s", want, out)
		}
	}
	f.checkAbsent(filepath.Join(f.dir, "evil-ran"))
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "status") {
		t.Fatalf("git log has no status:\n%s", data)
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		cwd, args, _ := strings.Cut(line, "\t")
		if cwd == r.Clone || strings.Contains(args, "--git-dir="+filepath.Join(r.Clone, ".git")) || strings.Contains(args, " "+r.Clone) {
			t.Errorf("git ran in the clone: %s", line)
		}
	}
}

func TestRemoveCloneFinishesAnInterruptedRemoval(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-dirty")
	f.initRepository()
	r := f.finishImplement(true)
	f.run(f.command("agent", "remove-clone", "r1"), "1 uncommitted file: leftover", false)
	moved := r.Clone + ".removed"
	if err := os.Rename(r.Clone, moved); err != nil {
		t.Fatal(err)
	}
	// Without the mark in the record, bay did not check the moved clone.
	f.run(f.command("agent", "ls", "--all", "--clones"), "not by bay", true)
	f.run(f.command("agent", "remove-clone", "r1"), "was not checked", false)
	if _, err := os.Stat(filepath.Join(moved, "leftover")); err != nil {
		t.Fatal(err)
	}
	r.RemovalBegun = true
	f.writeLater(r)
	f.run(f.command("agent", "ls", "--all", "--clones"), "removal not finished, see bay agent remove-clone r1", true)
	f.run(f.command("agent", "remove-clone", "r1"), "r1\tremoved\t", true)
	f.checkAbsent(r.Clone + ".removed")
}

func TestRemoveCloneRefusesABrokenOffRound(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-two")
	f.initRepository()
	f.run(f.startImplement("--model", "model-test"), "r1\n", true)
	f.waitRunning("r1")
	f.killRunner("r1")
	f.run(f.command("agent", "wait", "r1"), "broken-off", false)
	f.run(f.command("agent", "remove-clone", "r1"), "codex may still be working in it", false)
	f.write("release", "")
	f.waitForFile(filepath.Join("data", "bay", "headless", "reviews", "r1", "result.md"))
	f.run(f.command("agent", "remove-clone", "--force", "r1"), "r1\tremoved\t", true)
}

// writeLater writes the round's record of what a later command did.
func (f implementFixture) writeLater(r headless.Record) {
	f.t.Helper()
	data, err := json.Marshal(headless.Record{Implementation: r.Implementation})
	if err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(r.BriefPath), "bring-back.json"), data, 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func TestRemoveCloneRefusesAMovedCloneBesideAClone(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-two")
	f.initRepository()
	r := f.finishImplement(true, "--model", "model-test")
	moved := r.Clone + ".removed"
	if err := os.Mkdir(moved, 0o700); err != nil {
		t.Fatal(err)
	}
	f.run(f.command("agent", "remove-clone", "r1"), moved, false)
	for _, path := range []string{r.Clone, moved} {
		if _, err := os.Stat(path); err != nil {
			t.Error(err)
		}
	}
	f.run(f.command("agent", "remove-clone", "--force", "r1"), "r1\tremoved\t", true)
	f.checkAbsent(moved)
	if !f.show("r1").RemovalBegun {
		t.Error("the removal did not record that it began")
	}
}

func TestRemoveCloneRefusesACloneOutsideTheRoundsFolder(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-two")
	f.initRepository()
	r := f.finishImplement(true, "--model", "model-test")
	own := r.Clone
	elsewhere := filepath.Join(f.dir, "elsewhere", "clone")
	if err := os.MkdirAll(elsewhere, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{elsewhere, ""} {
		r.Clone = path
		f.writeLater(r)
		for _, args := range [][]string{{"r1"}, {"--force", "r1"}} {
			f.run(f.command(append([]string{"agent", "remove-clone"}, args...)...), "not in its own folder", false)
		}
	}
	for _, path := range []string{own, elsewhere} {
		if _, err := os.Stat(path); err != nil {
			t.Error(err)
		}
	}
}

func TestBringBackRefusesACloneOutsideTheRoundsFolder(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-two")
	parent, _ := f.initRepository()
	f.git(f.repo, "branch", "implement/r1", parent)
	r := f.finishImplement(false, "--model", "model-test")
	f.git(f.repo, "branch", "-D", "implement/r1")
	own := r.Clone

	// The folder that the record names holds a whole clone, and a snapshot
	// that a bring-back would tidy away.
	elsewhere := filepath.Join(f.dir, "elsewhere")
	if err := os.CopyFS(filepath.Join(elsewhere, "clone"), os.DirFS(own)); err != nil {
		t.Fatal(err)
	}
	left := filepath.Join(elsewhere, "snapshot-1.git")
	if err := os.Mkdir(left, 0o700); err != nil {
		t.Fatal(err)
	}
	r.Clone = filepath.Join(elsewhere, "clone")
	f.writeLater(r)
	f.run(f.command("agent", "bring-back", "r1"), "not in its own folder", false)
	if _, err := os.Stat(left); err != nil {
		t.Error(err)
	}
	f.checkAbsent(filepath.Join(elsewhere, "snapshot.git"))
	if out := f.git(f.repo, "branch", "--list", "implement/r1"); out != "" {
		t.Errorf("bring-back made %s", out)
	}

	r.Clone = own
	f.writeLater(r)
	f.run(f.command("agent", "bring-back", "r1"), "implement/r1\n", true)
}

func TestRemoveCloneSaysWhenAnotherCommandHoldsTheRound(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-two")
	f.initRepository()
	r := f.finishImplement(true, "--model", "model-test")
	lock, err := os.Open(filepath.Join(filepath.Dir(r.Clone), "runner.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	f.run(f.command("agent", "remove-clone", "r1"), "another bay command still holds it", false)
}
