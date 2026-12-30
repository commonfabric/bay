package git

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReal_SaveWorktreeKeepsEveryFileThatRemovalWouldLose(t *testing.T) {
	clone := setupRemoteAndClone(t)
	r := NewReal()
	w := filepath.Join(t.TempDir(), "w")
	gitRun(t, "-C", clone, "worktree", "add", "--detach", w)
	write := func(name, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(w, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(w, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".gitignore", "*.log\n")
	for _, name := range []string{"edited", "deleted", "hidden"} {
		write(name, "before")
	}
	gitRun(t, "-C", w, "add", "-A")
	gitRun(t, "-C", w, "commit", "-m", "only here")
	head := gitOut(t, w, "rev-parse", "HEAD")
	write("edited", "after")
	write("hidden", "after")
	gitRun(t, "-C", w, "update-index", "--assume-unchanged", "hidden")
	write("sub/new file", "new")
	write("ignored.log", "ignored")
	write("staged.log", "staged")
	gitRun(t, "-C", w, "add", "-f", "staged.log")
	if err := os.Remove(filepath.Join(w, "deleted")); err != nil {
		t.Fatal(err)
	}
	status := gitOut(t, w, "status", "--porcelain")

	ref, err := r.SaveWorktree(w, "b1001")
	if err != nil {
		t.Fatal(err)
	}
	if got := gitOut(t, w, "status", "--porcelain"); got != status {
		t.Errorf("the worktree changed from %q to %q", status, got)
	}
	if err := r.RemoveWorktree(clone, w, true); err != nil {
		t.Fatal(err)
	}
	if got := gitOut(t, clone, "rev-parse", ref+"^"); got != head {
		t.Errorf("saved on top of %s, want HEAD %s", got, head)
	}
	if got, want := gitOut(t, clone, "-c", "core.quotePath=false", "ls-tree", "-r", "--name-only", ref), ".gitignore\nedited\nhidden\nstaged.log\nsub/new file"; !strings.HasSuffix(got, want) {
		t.Errorf("saved files %q, want them to end with %q", got, want)
	}
	for name, want := range map[string]string{"edited": "after", "hidden": "after", "sub/new file": "new", "staged.log": "staged"} {
		if got := gitOut(t, clone, "show", ref+":"+name); got != want {
			t.Errorf("%s was saved as %q, want %q", name, got, want)
		}
	}
	// What is saved here is not held by the remote.
	if held, err := r.Held(clone, ref); err != nil || held {
		t.Errorf("a save counts as held elsewhere: %v %v", held, err)
	}
}

func TestReal_SaveWorktreeInAConflict(t *testing.T) {
	clone := setupRemoteAndClone(t)
	r := NewReal()
	base := gitOut(t, clone, "rev-parse", "HEAD")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(clone, "file"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		gitRun(t, "-C", clone, "add", "file")
		gitRun(t, "-C", clone, "commit", "-m", text)
	}
	gitRun(t, "-C", clone, "checkout", "-b", "one")
	write("one")
	gitRun(t, "-C", clone, "checkout", "-b", "two", base)
	write("two")
	if err := Command(t.Context(), "-C", clone, "merge", "one").Run(); err == nil {
		t.Fatal("the merge has no conflict")
	}
	ref, err := r.SaveWorktree(clone, "b1002")
	if err != nil {
		t.Fatal(err)
	}
	if got := gitOut(t, clone, "show", ref+":file"); !strings.Contains(got, "<<<<<<<") || !strings.Contains(got, "one") || !strings.Contains(got, "two") {
		t.Errorf("saved %q", got)
	}
}

func TestReal_SavesAreDroppedAfterSavedFor(t *testing.T) {
	clone := setupRemoteAndClone(t)
	r := NewReal()
	now := time.Now()
	save := func(name string, ago time.Duration) string {
		t.Helper()
		ref, err := saveWorktree(r, clone, name, now.Add(-ago))
		if err != nil {
			t.Fatal(err)
		}
		return ref
	}
	old := save("b1", SavedFor+time.Hour)
	recent := save("b2", SavedFor-time.Hour)
	again := save("b2", 0)
	refs := gitOut(t, clone, "for-each-ref", "--format=%(refname)", SavedRefs)
	if strings.Contains(refs, old) || !strings.Contains(refs, recent) || !strings.Contains(refs, again) || recent == again {
		t.Errorf("refs %q; want %s and %s, and not %s", refs, recent, again, old)
	}
	// A worktree with no change is saved with HEAD's files.
	if a, b := gitOut(t, clone, "rev-parse", again+"^{tree}"), gitOut(t, clone, "rev-parse", "HEAD^{tree}"); a != b {
		t.Errorf("tree %s, want %s", a, b)
	}
}
