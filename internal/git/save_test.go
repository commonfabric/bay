package git

import (
	"errors"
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

	ref, err := r.SaveWorktree(clone, w, "b1001")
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
	ref, err := r.SaveWorktree(clone, clone, "b1002")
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

// TestReal_SaveWorktreeOfUnusualFolders saves folders that hold what git add
// refuses or passes over.
func TestReal_SaveWorktreeOfUnusualFolders(t *testing.T) {
	clone := setupRemoteAndClone(t)
	r := NewReal()
	write := func(name, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(clone, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(clone, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"in/kept", "in/same-time", "out/left-out", "folder/file", "was-file", ":(top)odd*"} {
		write(name, "before")
	}
	gitRun(t, "-C", clone, "add", "-A")
	gitRun(t, "-C", clone, "commit", "-m", "files")
	gitRun(t, "-C", clone, "sparse-checkout", "set", "--no-cone", "/*", "!/out/")

	// The size and the time are those that the index has.
	at := filepath.Join(clone, "in/same-time")
	info, err := os.Stat(at)
	if err != nil {
		t.Fatal(err)
	}
	write("in/same-time", "after!")
	if err := os.Chtimes(at, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	write(":(top)odd*", "after")
	// A folder becomes a link to one that has the same file, and a file
	// becomes a folder.
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "file"), []byte("elsewhere"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(clone, "folder")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(clone, "folder")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(clone, "was-file")); err != nil {
		t.Fatal(err)
	}
	write("was-file/inside", "new")
	// A repository in the folder, with no commit.
	gitRun(t, "init", filepath.Join(clone, "nested"))
	write("nested/file", "not saved")
	// Signing and hooks that never end are not started.
	gitRun(t, "-C", clone, "config", "commit.gpgSign", "true")
	gitRun(t, "-C", clone, "config", "gpg.program", "/usr/bin/false")
	hooks := t.TempDir()
	if err := os.WriteFile(filepath.Join(hooks, "reference-transaction"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun(t, "-C", clone, "config", "core.hooksPath", hooks)

	ref, err := r.SaveWorktree(clone, clone, "b1003")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"in/kept": "before", "in/same-time": "after!", "out/left-out": "before", ":(top)odd*": "after", "folder": other, "was-file/inside": "new",
	} {
		if got := gitOut(t, clone, "show", ref+":"+name); got != want {
			t.Errorf("%s was saved as %q, want %q", name, got, want)
		}
	}
	if files := gitOut(t, clone, "ls-tree", "-r", "--name-only", ref); strings.Contains(files, "nested") || strings.Contains(files, "folder/") {
		t.Errorf("saved %q", files)
	}
}

func TestReal_SaveWorktreeStopsAFilterThatNeverEnds(t *testing.T) {
	clone := setupRemoteAndClone(t)
	was := localTimeout
	t.Cleanup(func() { localTimeout = was })
	if err := os.WriteFile(filepath.Join(clone, ".gitattributes"), []byte("*.big filter=slow\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(clone, "a.big"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, "-C", clone, "config", "filter.slow.clean", "sleep 60")
	localTimeout = 2 * time.Second
	start := time.Now()
	if ref, err := NewReal().SaveWorktree(clone, clone, "b1004"); err == nil {
		t.Errorf("saved as %s", ref)
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("the save took %s", took)
	}
}

func TestReal_RestoreWorktree(t *testing.T) {
	for name, c := range map[string]struct {
		after    func(t *testing.T, clone string)
		onBranch bool
	}{
		"the branch is where it was": {func(*testing.T, string) {}, true},
		"the branch is gone":         {func(t *testing.T, clone string) { gitRun(t, "-C", clone, "branch", "-D", "work") }, true},
		"the branch moved": {func(t *testing.T, clone string) {
			gitRun(t, "-C", clone, "commit", "--allow-empty", "-m", "later")
			gitRun(t, "-C", clone, "branch", "-f", "work", "HEAD")
		}, false},
		"the branch is in another worktree": {func(t *testing.T, clone string) {
			gitRun(t, "-C", clone, "worktree", "add", filepath.Join(t.TempDir(), "other"), "work")
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			clone := setupRemoteAndClone(t)
			r := NewReal()
			w := filepath.Join(t.TempDir(), "w")
			gitRun(t, "-C", clone, "worktree", "add", "-b", "work", w)
			commitFile(t, w, "mine")
			head := gitOut(t, w, "rev-parse", "HEAD")
			for file, text := range map[string]string{"mine": "changed", "new": "new"} {
				if err := os.WriteFile(filepath.Join(w, file), []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			status := gitOut(t, w, "status", "--porcelain")
			ref, err := r.SaveWorktree(clone, w, "b1")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := r.RestoreWorktree(clone, w, ref, "work"); err == nil {
				t.Fatal("restored over a folder that exists")
			}
			if err := r.RemoveWorktree(clone, w, true); err != nil {
				t.Fatal(err)
			}
			c.after(t, clone)
			restored, err := r.RestoreWorktree(clone, w, ref, "work")
			if err != nil || restored.OnBranch != c.onBranch || restored.MadeBranch != (name == "the branch is gone") {
				t.Fatalf("restored %+v, want on the branch: %v; %v", restored, c.onBranch, err)
			}
			if got := gitOut(t, w, "rev-parse", "HEAD"); got != head {
				t.Errorf("HEAD is %s, want %s", got, head)
			}
			if got := gitOut(t, w, "status", "--porcelain"); got != status {
				t.Errorf("status %q, want %q", got, status)
			}
			want := "work"
			if !c.onBranch {
				want = ""
			}
			if got := gitOut(t, w, "branch", "--show-current"); got != want {
				t.Errorf("on branch %q, want %q", got, want)
			}
		})
	}
}

// TestReal_ARestoredWorktreeCanBeSavedAgain restores a file that git ignores
// and that was staged. It is staged again, so that the next save has it.
func TestReal_ARestoredWorktreeCanBeSavedAgain(t *testing.T) {
	clone := setupRemoteAndClone(t)
	r := NewReal()
	w := filepath.Join(t.TempDir(), "w")
	gitRun(t, "-C", clone, "worktree", "add", "--detach", w)
	for name, text := range map[string]string{".gitignore": "*.log\n", "a b.log": "staged", "other.log": "ignored"} {
		if err := os.WriteFile(filepath.Join(w, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitRun(t, "-C", w, "add", "-f", "a b.log")
	for range 2 {
		ref, err := r.SaveWorktree(clone, w, "b1")
		if err != nil {
			t.Fatal(err)
		}
		if err := r.RemoveWorktree(clone, w, true); err != nil {
			t.Fatal(err)
		}
		if _, err := r.RestoreWorktree(clone, w, ref, ""); err != nil {
			t.Fatal(err)
		}
		if got := gitOut(t, w, "diff", "--cached", "--name-only"); got != "a b.log" {
			t.Errorf("staged: %q", got)
		}
	}
}

func TestReal_ARestoreThatFailsLeavesNothing(t *testing.T) {
	clone := setupRemoteAndClone(t)
	r := NewReal()
	was := localTimeout
	t.Cleanup(func() { localTimeout = was })
	if err := os.WriteFile(filepath.Join(clone, ".gitattributes"), []byte("*.big filter=slow\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(clone, "a.big"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ref, err := r.SaveWorktree(clone, clone, "b1")
	if err != nil {
		t.Fatal(err)
	}
	gitRun(t, "-C", clone, "config", "filter.slow.smudge", "sleep 60")
	localTimeout = 2 * time.Second
	w := filepath.Join(t.TempDir(), "w")
	if _, err := r.RestoreWorktree(clone, w, ref, ""); err == nil {
		t.Fatal("restored")
	}
	localTimeout = was
	if _, err := os.Lstat(w); !os.IsNotExist(err) {
		t.Errorf("the folder is left: %v", err)
	}
	if got := gitOut(t, clone, "worktree", "list", "--porcelain"); strings.Contains(got, w) {
		t.Errorf("git still lists it: %s", got)
	}
}

// Only a save that git says is not there is gone.
func TestReal_ASaveThatCannotBeReadIsNotGone(t *testing.T) {
	clone := setupRemoteAndClone(t)
	r := NewReal()
	w := filepath.Join(t.TempDir(), "w")
	gitRun(t, "-C", clone, "worktree", "add", "-b", "work", w)
	ref, err := r.SaveWorktree(clone, w, "b1")
	if err != nil {
		t.Fatal(err)
	}
	gitRun(t, "-C", clone, "worktree", "remove", "--force", w)
	if _, err := r.RestoreWorktree(clone, w, ref+"-other", ""); !errors.Is(err, ErrNoSave) {
		t.Errorf("a save that is not there: %v", err)
	}
	if _, err := r.RestoreWorktree(filepath.Join(clone, "none"), w, ref, ""); err == nil || errors.Is(err, ErrNoSave) {
		t.Errorf("a repository that cannot be read: %v", err)
	}
	was := localTimeout
	t.Cleanup(func() { localTimeout = was })
	localTimeout = time.Nanosecond
	if _, err := r.RestoreWorktree(clone, w, ref, ""); err == nil || errors.Is(err, ErrNoSave) {
		t.Errorf("a look that ran out of time: %v", err)
	}
	localTimeout = was
	if _, err := r.RestoreWorktree(clone, w, ref, ""); err != nil {
		t.Error(err)
	}
}

// The save is not work that a worktree opened again left behind.
func TestReal_ARestoredWorktreeLeavesNothingBehind(t *testing.T) {
	for name, file := range map[string]string{"clean": "", "with a changed file": "new.txt"} {
		t.Run(name, func(t *testing.T) {
			r := NewReal()
			repo := setupRemoteAndClone(t)
			path := filepath.Join(t.TempDir(), "wt")
			if err := r.CreateWorktree(repo, path, ""); err != nil {
				t.Fatal(err)
			}
			if file != "" {
				if err := os.WriteFile(filepath.Join(path, file), []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			before, err := r.LeftBehind(path)
			if err != nil {
				t.Fatal(err)
			}
			ref, err := r.SaveWorktree(repo, path, "b1")
			if err != nil {
				t.Fatal(err)
			}
			if err := r.RemoveWorktree(repo, path, true); err != nil {
				t.Fatal(err)
			}
			if _, err := r.RestoreWorktree(repo, path, ref, ""); err != nil {
				t.Fatal(err)
			}
			after, err := r.LeftBehind(path)
			if err != nil || len(after) != len(before) {
				t.Errorf("left behind %q before and %q after, %v", before, after, err)
			}
			if file != "" {
				if _, err := os.Stat(filepath.Join(path, file)); err != nil {
					t.Error(err)
				}
			}
		})
	}
}
