package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Env = environ()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// refsRepo returns a clone whose default branch is trunk/main and a linked
// worktree of it on the branch feat/one, which is pushed and not merged.
func refsRepo(t *testing.T) (clone, worktree string) {
	t.Helper()
	dir := t.TempDir()
	origin := filepath.Join(dir, "origin.git")
	clone, worktree = filepath.Join(dir, "clone"), filepath.Join(dir, "wt")
	gitIn(t, dir, "init", "-q", "--bare", "-b", "trunk/main", origin)
	gitIn(t, dir, "init", "-q", "-b", "trunk/main", clone)
	gitIn(t, clone, "remote", "add", "origin", origin)
	gitIn(t, clone, "commit", "-q", "--allow-empty", "-m", "first")
	gitIn(t, clone, "push", "-q", "-u", "origin", "trunk/main")
	gitIn(t, clone, "remote", "set-head", "origin", "trunk/main")
	gitIn(t, clone, "worktree", "add", "-q", "-b", "feat/one", worktree)
	gitIn(t, worktree, "commit", "-q", "--allow-empty", "-m", "work")
	gitIn(t, worktree, "push", "-q", "origin", "feat/one")
	return clone, worktree
}

// withoutGit runs f while no git program can be found.
func withoutGit(t *testing.T, f func()) {
	t.Helper()
	path := os.Getenv("PATH")
	os.Setenv("PATH", t.TempDir())
	defer os.Setenv("PATH", path)
	f()
}

func TestRefs_ReadWithoutGit(t *testing.T) {
	for _, packed := range []bool{false, true} {
		clone, worktree := refsRepo(t)
		if packed {
			gitIn(t, clone, "pack-refs", "--all")
		}
		r := NewReal()
		if merged, err := r.IsMergedIntoDefault(worktree, "feat/one"); merged || err != nil {
			t.Fatalf("packed=%v: merged = %v, %v", packed, merged, err)
		}
		withoutGit(t, func() {
			for dir, want := range map[string]string{clone: "trunk/main", worktree: "feat/one"} {
				if got, err := r.CurrentBranch(dir); got != want || err != nil {
					t.Errorf("packed=%v: CurrentBranch = %q, %v; want %q", packed, got, err, want)
				}
				if got, err := r.DefaultBranch(dir); got != "trunk/main" || err != nil {
					t.Errorf("packed=%v: DefaultBranch = %q, %v", packed, got, err)
				}
			}
			if merged, err := r.IsMergedIntoDefault(worktree, "feat/one"); merged || err != nil {
				t.Errorf("packed=%v: merged from the kept answer = %v, %v", packed, merged, err)
			}
			if merged, err := r.IsMergedIntoDefault(worktree, "never-pushed"); merged || err != nil {
				t.Errorf("packed=%v: a branch not on origin: merged = %v, %v", packed, merged, err)
			}
		})
		if a, b := CommonDir(clone), CommonDir(worktree); a == "" || !sameDir(t, a, b) {
			t.Errorf("CommonDir = %q and %q, want one folder", a, b)
		}
	}
}

func sameDir(t *testing.T, a, b string) bool {
	t.Helper()
	x, err := os.Stat(a)
	if err != nil {
		t.Fatal(err)
	}
	y, err := os.Stat(b)
	if err != nil {
		t.Fatal(err)
	}
	return os.SameFile(x, y)
}

// Each move of a ref is seen at once, whichever file it is written in.
func TestRefs_SeeChanges(t *testing.T) {
	clone, worktree := refsRepo(t)
	r := NewReal()
	merged := func(want bool, when string) {
		t.Helper()
		if got, err := r.IsMergedIntoDefault(worktree, "feat/one"); got != want || err != nil {
			t.Errorf("%s: merged = %v, %v; want %v", when, got, err, want)
		}
	}
	merged(false, "at first")
	gitIn(t, clone, "pack-refs", "--all")
	merged(false, "packed")
	gitIn(t, clone, "merge", "-q", "--ff-only", "feat/one")
	gitIn(t, clone, "push", "-q", "origin", "trunk/main")
	merged(true, "after the merge")
	gitIn(t, clone, "pack-refs", "--all")
	merged(true, "packed again")
	gitIn(t, worktree, "commit", "-q", "--allow-empty", "-m", "more")
	merged(false, "after a further commit")

	gitIn(t, worktree, "checkout", "-q", "--detach")
	if got, err := r.CurrentBranch(worktree); got != "" || err != nil {
		t.Errorf("detached: CurrentBranch = %q, %v", got, err)
	}
	gitIn(t, worktree, "checkout", "-q", "-b", "two")
	if got, _ := r.CurrentBranch(worktree); got != "two" {
		t.Errorf("CurrentBranch = %q, want two", got)
	}
}

// What the files do not tell is asked of git.
func TestRefs_AskGit(t *testing.T) {
	clone, worktree := refsRepo(t)
	r := NewReal()
	sub := filepath.Join(worktree, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.CurrentBranch(sub); got != "feat/one" {
		t.Errorf("in a subfolder: CurrentBranch = %q", got)
	}
	gitIn(t, clone, "remote", "set-head", "origin", "--delete")
	gitIn(t, clone, "branch", "main")
	if got, err := r.DefaultBranch(worktree); got != "main" || err != nil {
		t.Errorf("without origin/HEAD: DefaultBranch = %q, %v", got, err)
	}
	if got, _ := r.CurrentBranch(t.TempDir()); got != "" {
		t.Errorf("outside a repository: CurrentBranch = %q", got)
	}
}

func TestRefs_Reftable(t *testing.T) {
	dir := t.TempDir()
	if err := exec.Command("git", "init", "-q", "--ref-format=reftable", "-b", "topic", dir).Run(); err != nil {
		t.Skip("this git has no reftable format")
	}
	if _, ok := openRefs(dir); ok {
		t.Error("openRefs read a reftable repository")
	}
	if got, err := NewReal().CurrentBranch(dir); got != "topic" || err != nil {
		t.Errorf("CurrentBranch = %q, %v; want topic", got, err)
	}
}

func TestAncestry_AnswersExpire(t *testing.T) {
	var a ancestry
	now := time.Now()
	q := ancestryQuestion{"repo", "a", "b"}
	a.put(q, true, now)
	if is, ok := a.get(q, now.Add(ancestryKept-time.Second)); !is || !ok {
		t.Error("a recent answer is not used")
	}
	if _, ok := a.get(q, now.Add(ancestryKept)); ok {
		t.Error("an old answer is used")
	}
	a.put(ancestryQuestion{"repo", "c", "d"}, false, now.Add(ancestryKept))
	if len(a.answers) != 1 {
		t.Errorf("%d answers kept, want 1", len(a.answers))
	}
}

func TestFetchOrigin_WhenTheBranchTracksAnotherRemote(t *testing.T) {
	clone, worktree := refsRepo(t)
	origin := gitIn(t, clone, "remote", "get-url", "origin")
	fork := filepath.Join(filepath.Dir(clone), "fork.git")
	gitIn(t, clone, "clone", "-q", "--bare", origin, fork)
	gitIn(t, worktree, "remote", "add", "fork", fork)
	gitIn(t, worktree, "fetch", "-q", "fork")
	gitIn(t, worktree, "branch", "-q", "--set-upstream-to=fork/feat/one")
	tip := gitIn(t, worktree, "rev-parse", "HEAD")
	gitIn(t, origin, "update-ref", "refs/heads/trunk/main", tip)
	if err := NewReal().FetchOrigin(worktree); err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, worktree, "rev-parse", "refs/remotes/origin/trunk/main"); got != tip {
		t.Errorf("origin's default branch = %s, want %s", got, tip)
	}
}
