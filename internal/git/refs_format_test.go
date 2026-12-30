package git

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// sameAsGit checks that the files give what git resolves each ref to.
func sameAsGit(t *testing.T, dir string, refs ...string) {
	t.Helper()
	s, ok := openRefs(dir)
	if !ok {
		t.Fatalf("%s: the refs were not opened", dir)
	}
	var p packedRefs
	for _, ref := range refs {
		cmd := exec.Command("git", "-C", dir, "rev-parse", "--verify", "-q", ref)
		cmd.Env = environ()
		out, _ := cmd.Output()
		want := strings.TrimSpace(string(out))
		if got, known := p.resolve(s, ref); !known || got != want {
			t.Errorf("%s: files give %q (known %v), git %q", ref, got, known, want)
		}
	}
}

// initOrSkip makes a repository with an option that older versions of git do
// not have.
func initOrSkip(t *testing.T, option string) string {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", option, "-b", "topic", dir).CombinedOutput(); err != nil {
		t.Skipf("git init %s: %s", option, out)
	}
	gitIn(t, dir, "commit", "-q", "--allow-empty", "-m", "first")
	return dir
}

// Tags with a peeled line, and names that begin or end like another.
func TestRefs_PackedNames(t *testing.T) {
	clone, worktree := refsRepo(t)
	main := gitIn(t, clone, "rev-parse", "trunk/main")
	gitIn(t, clone, "tag", "-a", "-m", "t", "v1")
	for _, name := range []string{"x/feat/one", "feat/one-2", "zz"} {
		gitIn(t, clone, "update-ref", "refs/remotes/origin/"+name, main)
	}
	gitIn(t, clone, "pack-refs", "--all")
	refs := []string{
		"refs/heads/feat", "refs/heads/feat/one", "refs/tags/v1",
		"refs/remotes/origin/feat", "refs/remotes/origin/feat/one", "refs/remotes/origin/feat/one-2",
		"refs/remotes/origin/nope", "refs/remotes/origin/trunk/main", "refs/remotes/origin/x/feat/one", "refs/remotes/origin/zz",
	}
	sameAsGit(t, worktree, refs...)
	gitIn(t, worktree, "commit", "-q", "--allow-empty", "-m", "newer than packed-refs")
	sameAsGit(t, worktree, refs...)
}

func TestRefs_RelativeWorktree(t *testing.T) {
	clone, _ := refsRepo(t)
	dir := filepath.Join(filepath.Dir(clone), "relative")
	if out, err := exec.Command("git", "-C", clone, "worktree", "add", "-q", "--relative-paths", "-b", "rel/b", dir).CombinedOutput(); err != nil {
		t.Skipf("git worktree add --relative-paths: %s", out)
	}
	if s, ok := openRefs(dir); !ok {
		t.Error("the refs were not opened")
	} else if branch, known := s.head(); branch != "rel/b" || !known {
		t.Errorf("head = %q, %v", branch, known)
	}
	if !sameDir(t, CommonDir(dir), CommonDir(clone)) {
		t.Errorf("CommonDir = %q, want %q", CommonDir(dir), CommonDir(clone))
	}
	sameAsGit(t, dir, "refs/heads/rel/b", "refs/remotes/origin/feat/one")
}

// The branch of a repository with no commit is known too.
func TestRefs_SeparateGitDir(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	gitIn(t, dir, "init", "-q", "-b", "topic", "--separate-git-dir", filepath.Join(dir, "store"), repo)
	if s, ok := openRefs(repo); !ok {
		t.Error("the refs were not opened")
	} else if branch, known := s.head(); branch != "topic" || !known {
		t.Errorf("head = %q, %v", branch, known)
	}
}

func TestRefs_SHA256(t *testing.T) {
	dir := initOrSkip(t, "--object-format=sha256")
	sameAsGit(t, dir, "refs/heads/topic")
	gitIn(t, dir, "pack-refs", "--all")
	sameAsGit(t, dir, "refs/heads/topic")
}

func TestRefs_ReftableWorktree(t *testing.T) {
	dir := initOrSkip(t, "--ref-format=reftable")
	worktree := filepath.Join(t.TempDir(), "wt")
	gitIn(t, dir, "worktree", "add", "-q", "-b", "linked", worktree)
	if _, ok := openRefs(worktree); ok {
		t.Error("the refs were read as files")
	}
	if got, err := NewReal().CurrentBranch(worktree); got != "linked" || err != nil {
		t.Errorf("CurrentBranch = %q, %v", got, err)
	}
}

// A branch whose file names another branch is left to git, which follows it.
func TestRefs_SymbolicBranch(t *testing.T) {
	clone, worktree := refsRepo(t)
	gitIn(t, clone, "symbolic-ref", "refs/remotes/origin/alias", "refs/remotes/origin/feat/one")
	gitIn(t, clone, "symbolic-ref", "refs/heads/alias", "refs/heads/feat/one")
	s, ok := openRefs(clone)
	if !ok {
		t.Fatal("the refs were not opened")
	}
	if id, known := new(packedRefs).resolve(s, "refs/heads/alias"); known {
		t.Errorf("a symbolic branch resolved to %q", id)
	}
	r := NewReal()
	if merged, err := r.IsMergedIntoDefault(worktree, "alias"); merged || err != nil {
		t.Errorf("merged = %v, %v; want false", merged, err)
	}
	gitIn(t, clone, "update-ref", "refs/remotes/origin/trunk/main", "feat/one")
	if merged, err := r.IsMergedIntoDefault(worktree, "alias"); !merged || err != nil {
		t.Errorf("after the merge: merged = %v, %v; want true", merged, err)
	}
}

func TestRefs_HeadDuringARebase(t *testing.T) {
	_, worktree := refsRepo(t)
	cmd := exec.Command("git", "-C", worktree, "-c", "user.name=t", "-c", "user.email=t@example.com", "rebase", "-q", "--exec", "false", "HEAD~1")
	cmd.Env = append(environ(), "GIT_EDITOR=true")
	if err := cmd.Run(); err == nil {
		t.Fatal("the rebase did not stop")
	}
	r := NewReal()
	if got, err := r.CurrentBranch(worktree); got != "" || err != nil {
		t.Errorf("during the rebase: CurrentBranch = %q, %v", got, err)
	}
	gitIn(t, worktree, "rebase", "--abort")
	if got, _ := r.CurrentBranch(worktree); got != "feat/one" {
		t.Errorf("after it: CurrentBranch = %q", got)
	}
}

func TestParsePackedRefs(t *testing.T) {
	id := strings.Repeat("a", 40)
	got := parsePackedRefs("# pack-refs with: peeled fully-peeled sorted \n" + id + " refs/tags/v1\n^" + strings.Repeat("b", 40) + "\n" + id + " refs/heads/x")
	if len(got) != 2 || got["refs/tags/v1"] != id || got["refs/heads/x"] != id {
		t.Errorf("refs = %v", got)
	}
}
