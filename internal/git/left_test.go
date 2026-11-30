package git

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// leftWorld is a clone with a linked worktree on branch feature.
func leftWorld(t *testing.T) (clone, w, main string) {
	t.Helper()
	clone = setupRemoteAndClone(t)
	main, err := (&Real{}).DefaultBranch(clone)
	if err != nil {
		t.Fatal(err)
	}
	w = filepath.Join(t.TempDir(), "w")
	gitRun(t, "-C", clone, "worktree", "add", "-q", "-b", "feature", w, "origin/"+main)
	return clone, w, main
}

func TestReal_LeftBehind(t *testing.T) {
	away := func(t *testing.T, w, main string) { gitRun(t, "-C", w, "checkout", "-q", "--detach", "origin/"+main) }
	for name, c := range map[string]struct {
		do   func(t *testing.T, clone, w, main string)
		want string // the number and kind of what is left
	}{
		"nothing done": {func(*testing.T, string, string, string) {}, ""},
		"the commit is HEAD": {func(t *testing.T, _, w, _ string) {
			writeCommit(t, w, "a")
		}, ""},
		"an unpushed branch that HEAD left": {func(t *testing.T, _, w, main string) {
			writeCommit(t, w, "a")
			away(t, w, main)
		}, "branch commit"},
		"its branch deleted": {func(t *testing.T, clone, w, main string) {
			writeCommit(t, w, "a")
			away(t, w, main)
			gitRun(t, "-C", clone, "branch", "-D", "feature")
		}, "commit"},
		"its branch moved on elsewhere": {func(t *testing.T, clone, w, main string) {
			writeCommit(t, w, "a")
			away(t, w, main)
			gitRun(t, "-C", clone, "worktree", "add", "-q", filepath.Join(t.TempDir(), "x"), "feature")
		}, "commit"},
		"a detached commit": {func(t *testing.T, _, w, main string) {
			away(t, w, main)
			writeCommit(t, w, "a")
			away(t, w, main)
		}, "commit"},
		"pushed": {func(t *testing.T, _, w, main string) {
			writeCommit(t, w, "a")
			gitRun(t, "-C", w, "push", "-q", "origin", "feature")
			away(t, w, main)
		}, ""},
		"an equal patch on the default branch": {func(t *testing.T, clone, w, main string) {
			writeCommit(t, w, "a")
			away(t, w, main)
			writeCommit(t, clone, "b")
			gitRun(t, "-C", clone, "cherry-pick", "feature")
			gitRun(t, "-C", clone, "push", "-q", "origin", "HEAD:"+main)
		}, ""},
		"squashed into the default branch": {func(t *testing.T, clone, w, main string) {
			writeCommit(t, w, "a")
			writeCommit(t, w, "b")
			away(t, w, main)
			writeCommit(t, clone, "c")
			gitRun(t, "-C", clone, "merge", "--squash", "feature")
			gitRun(t, "-C", clone, "commit", "-qm", "squash")
			gitRun(t, "-C", clone, "push", "-q", "origin", "HEAD:"+main)
		}, ""},
		"squashed, and one more commit": {func(t *testing.T, clone, w, main string) {
			writeCommit(t, w, "a")
			writeCommit(t, w, "b")
			gitRun(t, "-C", clone, "merge", "--squash", "feature")
			gitRun(t, "-C", clone, "commit", "-qm", "squash")
			gitRun(t, "-C", clone, "push", "-q", "origin", "HEAD:"+main)
			writeCommit(t, w, "d")
			away(t, w, main)
		}, "branch commit"},
		"amended, then pushed": {func(t *testing.T, _, w, main string) {
			writeCommit(t, w, "a")
			gitRun(t, "-C", w, "commit", "-q", "--amend", "-m", "other")
			writeCommit(t, w, "b")
			gitRun(t, "-C", w, "push", "-q", "origin", "feature")
			away(t, w, main)
		}, ""},
		"rebased, then pushed": {func(t *testing.T, clone, w, main string) {
			writeCommit(t, clone, "m")
			writeCommit(t, w, "a")
			gitRun(t, "-C", clone, "push", "-q", "origin", "HEAD:"+main)
			gitRun(t, "-C", w, "fetch", "-q")
			gitRun(t, "-C", w, "rebase", "-q", "origin/"+main)
			gitRun(t, "-C", w, "push", "-q", "origin", "feature")
			away(t, w, main)
		}, ""},
		"another's branch": {func(t *testing.T, clone, w, main string) {
			gitRun(t, "-C", clone, "checkout", "-q", "-b", "other")
			writeCommit(t, clone, "o")
			gitRun(t, "-C", clone, "checkout", "-q", "--detach", "origin/"+main)
			away(t, w, main)
		}, ""},
		"the default branch has other content in the same file": {func(t *testing.T, clone, w, main string) {
			writeCommit(t, w, "a")
			if err := os.WriteFile(filepath.Join(clone, "a"), []byte("not the same"), 0o644); err != nil {
				t.Fatal(err)
			}
			gitRun(t, "-C", clone, "add", "a")
			gitRun(t, "-C", clone, "commit", "-qm", "a")
			gitRun(t, "-C", clone, "push", "-q", "origin", "HEAD:"+main)
			away(t, w, main)
		}, "branch commit"},
		"back on the branch": {func(t *testing.T, _, w, main string) {
			writeCommit(t, w, "a")
			away(t, w, main)
			gitRun(t, "-C", w, "checkout", "-q", "feature")
		}, ""},
		"no log": {func(t *testing.T, _, w, main string) {
			writeCommit(t, w, "a")
			away(t, w, main)
			log, _ := gitOutput(w, "rev-parse", "--git-path", "logs/HEAD")
			if err := os.Remove(log); err != nil {
				t.Fatal(err)
			}
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			clone, w, main := leftWorld(t)
			c.do(t, clone, w, main)
			left, err := (&Real{}).LeftBehind(w)
			if err != nil {
				t.Fatal(err)
			}
			var kinds []string
			for _, l := range left {
				if strings.HasPrefix(l, "branch ") {
					kinds = append([]string{"branch"}, kinds...)
				} else {
					kinds = append(kinds, "commit")
				}
			}
			if strings.Join(kinds, " ") != c.want {
				t.Errorf("%v, want %q", left, c.want)
			}
		})
	}
}

func TestReal_WorktreeListed(t *testing.T) {
	clone, w, _ := leftWorld(t)
	r := &Real{}
	want := func(when string, listed bool) {
		t.Helper()
		if got, err := r.WorktreeListed(clone, w); err != nil || got != listed {
			t.Errorf("%s: %v %v", when, got, err)
		}
	}
	want("there", true)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(filepath.Dir(w), link); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(w, w+"-away"); err != nil {
		t.Fatal(err)
	}
	want("its folder missing", true)
	if got, _ := r.WorktreeListed(clone, filepath.Join(link, "w")); !got {
		t.Error("through a symlink")
	}
	if err := os.Rename(w+"-away", w); err != nil {
		t.Fatal(err)
	}
	gitRun(t, "-C", clone, "worktree", "remove", w)
	want("removed", false)
	if _, err := r.WorktreeListed(filepath.Join(clone, "none"), w); err == nil {
		t.Error("no error without the repository")
	}
}

// What landed remembers is of one commit and one state of the remote.
func TestReal_LandedIsRememberedOnlyWhileTheRemoteStandsStill(t *testing.T) {
	clone := setupRemoteAndClone(t)
	r := NewReal()
	main, err := r.DefaultBranch(clone)
	if err != nil {
		t.Fatal(err)
	}
	gitRun(t, "-C", clone, "checkout", "-b", "work", "origin/"+main)
	writeCommit(t, clone, "a")
	want := func(when string, landed bool) {
		t.Helper()
		for range 2 {
			if got, err := r.landed(clone, "refs/heads/work"); err != nil || got != landed {
				t.Errorf("%s: %v, %v", when, got, err)
			}
		}
	}
	want("local only", false)
	gitRun(t, "-C", clone, "push", "origin", "work")
	want("pushed", true)
	writeCommit(t, clone, "b")
	want("another commit", false)
	gitRun(t, "-C", clone, "push", "origin", "work")
	want("pushed again", true)
	gitRun(t, "-C", clone, "update-ref", "-d", "refs/remotes/origin/work")
	want("no longer on the remote", false)
}
