package git

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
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
		}, "commit"},
		"rebased, then pushed": {func(t *testing.T, clone, w, main string) {
			writeCommit(t, clone, "m")
			writeCommit(t, w, "a")
			gitRun(t, "-C", clone, "push", "-q", "origin", "HEAD:"+main)
			gitRun(t, "-C", w, "fetch", "-q")
			gitRun(t, "-C", w, "rebase", "-q", "origin/"+main)
			gitRun(t, "-C", w, "push", "-q", "origin", "feature")
			away(t, w, main)
		}, "commit"},
		"rebased, then merged": {func(t *testing.T, clone, w, main string) {
			writeCommit(t, clone, "m")
			writeCommit(t, w, "a")
			gitRun(t, "-C", clone, "push", "-q", "origin", "HEAD:"+main)
			gitRun(t, "-C", w, "fetch", "-q")
			gitRun(t, "-C", w, "rebase", "-q", "origin/"+main)
			gitRun(t, "-C", w, "push", "-q", "origin", "HEAD:"+main)
		}, ""},
		"checkout -B": {func(t *testing.T, _, w, main string) {
			writeCommit(t, w, "a")
			gitRun(t, "-C", w, "checkout", "-q", "-B", "feature", "origin/"+main)
		}, "commit"},
		"reset": {func(t *testing.T, _, w, main string) {
			writeCommit(t, w, "a")
			gitRun(t, "-C", w, "reset", "-q", "--hard", "origin/"+main)
		}, "commit"},
		"reset, and the commit tagged": {func(t *testing.T, _, w, main string) {
			writeCommit(t, w, "a")
			gitRun(t, "-C", w, "tag", "kept")
			gitRun(t, "-C", w, "reset", "-q", "--hard", "origin/"+main)
		}, ""},
		"reset, and another branch has it": {func(t *testing.T, _, w, main string) {
			writeCommit(t, w, "a")
			gitRun(t, "-C", w, "branch", "kept")
			gitRun(t, "-C", w, "reset", "-q", "--hard", "origin/"+main)
		}, ""},
		"reset, and pushed": {func(t *testing.T, _, w, main string) {
			writeCommit(t, w, "a")
			gitRun(t, "-C", w, "push", "-q", "origin", "feature")
			gitRun(t, "-C", w, "reset", "-q", "--hard", "origin/"+main)
		}, ""},
		"reset, and committed again": {func(t *testing.T, _, w, main string) {
			writeCommit(t, w, "a")
			gitRun(t, "-C", w, "reset", "-q", "--soft", "HEAD~1")
			gitRun(t, "-C", w, "commit", "-q", "-m", "again")
		}, "commit"},
		"detached, reset to the branch, and back": {func(t *testing.T, _, w, main string) {
			away(t, w, main)
			writeCommit(t, w, "a")
			gitRun(t, "-C", w, "reset", "-q", "--hard", "feature")
			gitRun(t, "-C", w, "checkout", "-q", "feature")
		}, "commit"},
		"two commits in one reset": {func(t *testing.T, _, w, main string) {
			writeCommit(t, w, "a")
			writeCommit(t, w, "b")
			gitRun(t, "-C", w, "reset", "-q", "--hard", "origin/"+main)
		}, "commit commit"},
		"the branch moved from elsewhere": {func(t *testing.T, clone, w, main string) {
			writeCommit(t, w, "a")
			gitRun(t, "-C", w, "checkout", "-q", "--detach", "origin/"+main)
			gitRun(t, "-C", clone, "checkout", "-q", "feature")
			writeCommit(t, clone, "b")
			gitRun(t, "-C", clone, "reset", "-q", "--hard", "HEAD~2")
			gitRun(t, "-C", clone, "checkout", "-q", "--detach")
			gitRun(t, "-C", w, "checkout", "-q", "feature")
		}, "commit commit"},
		"HEAD's log is missing and the branch's is not": {func(t *testing.T, _, w, main string) {
			writeCommit(t, w, "a")
			gitRun(t, "-C", w, "reset", "-q", "--hard", "origin/"+main)
			log, _ := gitOutput(w, "rev-parse", "--git-path", "logs/HEAD")
			if err := os.Remove(log); err != nil {
				t.Fatal(err)
			}
		}, "commit log"},
		"the log is emptied": {func(t *testing.T, _, w, main string) {
			away(t, w, main)
			log, _ := gitOutput(w, "rev-parse", "--git-path", "logs/HEAD")
			if err := os.WriteFile(log, nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}, "log"},
		"the log is emptied, and written to again": {func(t *testing.T, _, w, main string) {
			away(t, w, main)
			writeCommit(t, w, "a")
			log, _ := gitOutput(w, "rev-parse", "--git-path", "logs/HEAD")
			if err := os.WriteFile(log, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			gitRun(t, "-C", w, "commit", "-q", "--allow-empty", "-m", "b")
		}, "log"},
		"the branch's log is missing and HEAD's is not": {func(t *testing.T, _, w, main string) {
			log, _ := gitOutput(w, "rev-parse", "--git-path", "logs/refs/heads/feature")
			if err := os.Remove(log); err != nil {
				t.Fatal(err)
			}
		}, ""},
		"no log, and more than it names": {func(t *testing.T, _, w, main string) {
			for _, f := range []string{"a", "b", "c", "d", "e", "f", "g"} {
				writeCommit(t, w, f)
			}
			gitRun(t, "-C", w, "reset", "-q", "--hard", "origin/"+main)
			log, _ := gitOutput(w, "rev-parse", "--git-path", "logs/HEAD")
			if err := os.Remove(log); err != nil {
				t.Fatal(err)
			}
		}, "commit commit commit commit commit log"},
		"more than it names": {func(t *testing.T, _, w, main string) {
			for _, f := range []string{"a", "b", "c", "d", "e", "f", "g"} {
				writeCommit(t, w, f)
			}
			gitRun(t, "-C", w, "reset", "-q", "--hard", "origin/"+main)
		}, "commit commit commit commit commit"},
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
		}, "log"},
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
				if l == NoLog {
					kinds = append(kinds, "log")
				} else if strings.HasPrefix(l, "branch ") {
					kinds = append([]string{"branch"}, kinds...)
				} else {
					kinds = append(kinds, "commit")
				}
			}
			slices.Sort(kinds[:])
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
			if got, err := r.Held(clone, "refs/heads/work"); err != nil || got != landed {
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
	gitRun(t, "-C", clone, "push", "origin", "--delete", "work")
	want("no longer on the remote", false)
}

// A commit that git no longer has is left out, and an object that cannot be
// read is an error.
func TestReal_LeftBehindOfDroppedCommits(t *testing.T) {
	clone, w, main := leftWorld(t)
	writeCommit(t, w, "a")
	sha, _ := gitOutput(w, "rev-parse", "HEAD")
	gitRun(t, "-C", w, "reset", "-q", "--hard", "origin/"+main)
	object := filepath.Join(clone, ".git", "objects", sha[:2], sha[2:])
	if err := os.Remove(object); err != nil {
		t.Fatal(err)
	}
	if left, err := (&Real{}).LeftBehind(w); err != nil || len(left) != 0 {
		t.Errorf("%v %v", left, err)
	}
	if err := os.RemoveAll(filepath.Join(clone, ".git", "objects")); err != nil {
		t.Fatal(err)
	}
	if left, err := (&Real{}).LeftBehind(w); err == nil {
		t.Errorf("no error: %v", left)
	}
}

// A log may have lost some of its entries, so both sides of each are read.
// A commit that no entry names is not named.
func TestReal_LeftBehindOfOneEntry(t *testing.T) {
	for _, side := range []int{0, 1} {
		_, w, main := leftWorld(t)
		writeCommit(t, w, "a")
		writeCommit(t, w, "b")
		sha, _ := gitOutput(w, "rev-parse", "HEAD")
		gitRun(t, "-C", w, "reset", "-q", "--hard", "origin/"+main)
		base, _ := gitOutput(w, "rev-parse", "HEAD")
		entry := []string{base, base}
		entry[side] = sha
		for _, ref := range []string{"HEAD", "refs/heads/feature"} {
			log, _ := gitOutput(w, "rev-parse", "--path-format=absolute", "--git-path", "logs/"+ref)
			if err := os.WriteFile(log, []byte(entry[0]+" "+entry[1]+" a <a> 1 +0000\treset: x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if left, err := (&Real{}).LeftBehind(w); err != nil || !slices.Contains(left, sha[:9]) || len(left) != 2 {
			t.Errorf("%v %v", left, err)
		}
	}
}

// A branch that the remote no longer has holds nothing, whatever the local
// copy of it says.
func TestReal_LeftBehindAsksTheRemote(t *testing.T) {
	for name, c := range map[string]struct {
		do   func(t *testing.T, clone, w, remote string)
		left int
		err  bool
	}{
		"there":   {func(*testing.T, string, string, string) {}, 0, false},
		"deleted": {func(t *testing.T, _, _, remote string) { gitRun(t, "-C", remote, "branch", "-D", "topic") }, 1, false},
		"moved away": {func(t *testing.T, _, _, remote string) {
			gitRun(t, "-C", remote, "update-ref", "refs/heads/topic", "topic~1")
		}, 1, false},
		"the local copy is gone": {func(t *testing.T, clone, _, _ string) {
			gitRun(t, "-C", clone, "update-ref", "-d", "refs/remotes/origin/topic")
		}, 0, false},
		"offline": {func(t *testing.T, clone, _, _ string) {
			gitRun(t, "-C", clone, "remote", "set-url", "origin", filepath.Join(clone, "none"))
		}, 0, true},
	} {
		t.Run(name, func(t *testing.T) {
			clone, w, main := leftWorld(t)
			remote, _ := gitOutput(clone, "remote", "get-url", "origin")
			writeCommit(t, w, "a")
			gitRun(t, "-C", w, "push", "-q", "origin", "HEAD:refs/heads/topic")
			gitRun(t, "-C", w, "reset", "-q", "--hard", "origin/"+main)
			c.do(t, clone, w, remote)
			left, err := (&Real{}).LeftBehind(w)
			if len(left) != c.left || (err != nil) != c.err {
				t.Errorf("%v %v", left, err)
			}
		})
	}
	// Nothing dropped: the remote is not needed.
	clone, w, _ := leftWorld(t)
	gitRun(t, "-C", clone, "remote", "set-url", "origin", filepath.Join(clone, "none"))
	if left, err := (&Real{}).LeftBehind(w); err != nil || len(left) != 0 {
		t.Errorf("%v %v", left, err)
	}
}

func TestReal_ALogThatIsNotWholeIsSaid(t *testing.T) {
	for name, damage := range map[string]func(line string) string{
		"plain text":        func(string) string { return "plain text here" },
		"one word":          func(string) string { return "x" },
		"first hash cut":    func(l string) string { return l[:20] },
		"second hash cut":   func(l string) string { return l[:60] },
		"its start missing": func(l string) string { return l[50:] },
		"lengths differ":    func(l string) string { return l[:41] + strings.Repeat("a", 64) + l[81:] },
	} {
		for _, at := range []int{0, 1} {
			for _, ref := range []string{"HEAD", "refs/heads/feature"} {
				_, w, main := leftWorld(t)
				writeCommit(t, w, "a")
				gitRun(t, "-C", w, "reset", "-q", "--hard", "origin/"+main)
				log, _ := gitOutput(w, "rev-parse", "--path-format=absolute", "--git-path", "logs/"+ref)
				data, _ := os.ReadFile(log)
				lines := strings.Split(strings.TrimSpace(string(data)), "\n")
				lines[at] = damage(lines[at])
				if err := os.WriteFile(log, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				if left, err := (&Real{}).LeftBehind(w); err != nil || !slices.Contains(left, NoLog) {
					t.Errorf("%s, line %d of %s: %v %v", name, at, ref, left, err)
				}
			}
		}
	}
}

// Entries that are gone from HEAD's log, so that the others do not join up.
func TestReal_ALogWithEntriesGoneIsNotWhole(t *testing.T) {
	for name, do := range map[string]func(t *testing.T, w, log string, lines []string) []string{
		"cut before the last": func(_ *testing.T, _, _ string, l []string) []string { return l[:len(l)-1] },
		"without the first":   func(_ *testing.T, _, _ string, l []string) []string { return l[1:] },
		"without a middle one": func(_ *testing.T, _, _ string, l []string) []string {
			return append(l[:len(l)-2:len(l)-2], l[len(l)-1])
		},
		"expired": func(t *testing.T, w, _ string, _ []string) []string {
			gitRun(t, "-C", w, "reflog", "expire", "--expire=now", "--all")
			return nil
		},
	} {
		_, w, main := leftWorld(t)
		writeCommit(t, w, "a")
		writeCommit(t, w, "b")
		gitRun(t, "-C", w, "reset", "-q", "--hard", "origin/"+main)
		log, _ := gitOutput(w, "rev-parse", "--path-format=absolute", "--git-path", "logs/HEAD")
		data, _ := os.ReadFile(log)
		if l := do(t, w, log, strings.Split(strings.TrimSpace(string(data)), "\n")); l != nil {
			if err := os.WriteFile(log, []byte(strings.Join(l, "\n")+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if left, err := (&Real{}).LeftBehind(w); err != nil || !slices.Contains(left, NoLog) {
			t.Errorf("%s: %v %v", name, left, err)
		}
	}
}

func TestReal_ALogThatIsNotAFileIsAnError(t *testing.T) {
	dir := t.TempDir()
	remote, clone := filepath.Join(dir, "remote.git"), filepath.Join(dir, "clone")
	gitRun(t, "init", "-q", "--bare", remote)
	if out, err := exec.Command("git", "clone", "-q", "--ref-format=reftable", remote, clone).CombinedOutput(); err != nil {
		t.Skipf("git has no reftable: %s", out)
	}
	gitRun(t, "-C", clone, "-c", "user.name=a", "-c", "user.email=a", "commit", "-q", "--allow-empty", "-m", "init")
	gitRun(t, "-C", clone, "push", "-q")
	if left, err := (&Real{}).LeftBehind(clone); err == nil {
		t.Errorf("%v", left)
	}
}

// What differs only in whitespace, and a commit of nothing, is not on the
// default branch.
func TestReal_LeftBehindComparesToTheByte(t *testing.T) {
	for _, what := range []string{"whitespace", "empty"} {
		clone, w, main := leftWorld(t)
		put := func(dir, text string) {
			t.Helper()
			if text == "" {
				gitRun(t, "-C", dir, "commit", "-q", "--allow-empty", "-m", "c")
				return
			}
			if err := os.WriteFile(filepath.Join(dir, "a"), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
			gitRun(t, "-C", dir, "add", "a")
			gitRun(t, "-C", dir, "commit", "-qm", "c")
		}
		mine, theirs := "if x:\n  y\n", "if x:\n    y\n"
		if what == "empty" {
			mine, theirs = "", ""
		}
		put(w, mine)
		put(clone, "other\n")
		if what == "whitespace" {
			gitRun(t, "-C", clone, "reset", "-q", "--hard", "HEAD~1")
		}
		put(clone, theirs)
		gitRun(t, "-C", clone, "push", "-q", "origin", "HEAD:"+main)
		gitRun(t, "-C", w, "reset", "-q", "--hard", "origin/"+main)
		if left, err := (&Real{}).LeftBehind(w); err != nil || len(left) != 1 {
			t.Errorf("%s: %v %v", what, left, err)
		}
	}
}

// The sixth commit changes what was approved, though five are named.
func TestReal_LogStateChangesWithEveryEntry(t *testing.T) {
	_, w, main := leftWorld(t)
	seen := map[string]bool{}
	for _, f := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		writeCommit(t, w, f)
		gitRun(t, "-C", w, "reset", "-q", "--hard", "origin/"+main)
		state, err := (&Real{}).LogState(w)
		if err != nil || seen[state] {
			t.Error(f, err)
		}
		seen[state] = true
	}
}

func TestReal_Doing(t *testing.T) {
	for want, do := range map[string]func(t *testing.T, w string){
		"": func(*testing.T, string) {},
		"rebase": func(t *testing.T, w string) {
			_ = exec.Command("git", "-C", w, "-c", "sequence.editor=sed -i.bak 1ibreak", "rebase", "-i", "HEAD~1").Run()
			_ = exec.Command("git", "-C", w, "rebase", "-x", "false", "HEAD~1").Run()
		},
		"merge":       func(t *testing.T, w string) { gitRun(t, "-C", w, "merge", "-q", "--no-commit", "--no-ff", "side") },
		"bisect":      func(t *testing.T, w string) { gitRun(t, "-C", w, "bisect", "start") },
		"cherry-pick": func(t *testing.T, w string) { _ = exec.Command("git", "-C", w, "cherry-pick", "clash").Run() },
		"revert": func(t *testing.T, w string) {
			_ = exec.Command("git", "-C", w, "revert", "--no-commit", "HEAD").Run()
			_ = exec.Command("git", "-C", w, "cherry-pick", "--skip").Run()
		},
	} {
		clone, w, main := leftWorld(t)
		gitRun(t, "-C", clone, "checkout", "-q", "-b", "side", "origin/"+main)
		writeCommit(t, clone, "side")
		gitRun(t, "-C", clone, "checkout", "-q", "-b", "clash", "origin/"+main)
		if err := os.WriteFile(filepath.Join(clone, "a"), []byte("another"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitRun(t, "-C", clone, "add", "a")
		gitRun(t, "-C", clone, "commit", "-qm", "clash")
		writeCommit(t, w, "a")
		do(t, w)
		if got, err := (&Real{}).Doing(w); err != nil || got != want && !(want == "revert" && got == "") {
			t.Errorf("%q, %v, want %q", got, err, want)
		}
	}
}

// A commit that differs only in whitespace is not on the default branch,
// by whichever check.
func TestReal_WhitespaceIsADifference(t *testing.T) {
	clone, w, main := leftWorld(t)
	put := func(dir, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "f.py"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		gitRun(t, "-C", dir, "add", "f.py")
		gitRun(t, "-C", dir, "commit", "-qm", "f")
	}
	put(w, "if x:\n    a()\nb()\n")
	put(clone, "if x:\n    a()\n    b()\n")
	gitRun(t, "-C", clone, "push", "-q", "origin", "HEAD:"+main)
	gitRun(t, "-C", w, "fetch", "-q")
	r := &Real{}
	if n, err := r.UnmergedCommits(w); err != nil || n != 1 {
		t.Errorf("unmerged %d, %v", n, err)
	}
	if un, err := r.HasUnpushedCommits(w); err != nil || !un {
		t.Errorf("unpushed %v, %v", un, err)
	}
	if ok, err := r.BranchLanded(w, "feature"); err != nil || ok {
		t.Errorf("landed %v, %v", ok, err)
	}
	if ok, err := r.Held(w, "HEAD"); err != nil || ok {
		t.Errorf("held %v, %v", ok, err)
	}
}

// A local branch with the name of the remote's default branch is not it.
func TestReal_ALocalBranchNamedLikeTheRemotes(t *testing.T) {
	clone, w, main := leftWorld(t)
	writeCommit(t, w, "a")
	gitRun(t, "-C", clone, "branch", "origin/"+main, "feature")
	if ok, err := (&Real{}).Held(w, "HEAD"); err != nil || ok {
		t.Errorf("%v %v", ok, err)
	}
	if n, err := (&Real{}).UnmergedCommits(w); err != nil || n != 1 {
		t.Errorf("%d %v", n, err)
	}
}

// A local branch named like the remote's holds the whole change as one
// commit. The remote does not.
func TestReal_SquashedOnALocalBranchNamedLikeTheRemotes(t *testing.T) {
	clone, w, main := leftWorld(t)
	base, err := gitOutput(w, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	writeCommit(t, w, "a")
	writeCommit(t, w, "b")
	tree, err := gitOutput(w, "rev-parse", "HEAD^{tree}")
	if err != nil {
		t.Fatal(err)
	}
	one, err := gitOutput(w, "commit-tree", tree, "-p", base, "-m", "both")
	if err != nil {
		t.Fatal(err)
	}
	gitRun(t, "-C", clone, "branch", "origin/"+main, one)
	if ok, err := (&Real{}).squashed(w, "HEAD"); err != nil || ok {
		t.Errorf("%v %v", ok, err)
	}
}

// One answer of the remote serves the questions that follow at once.
func TestReal_TheRemoteIsAskedOnce(t *testing.T) {
	clone, w, _ := leftWorld(t)
	defer func(d time.Duration) { RemoteAnswerFor = d }(RemoteAnswerFor)
	RemoteAnswerFor = time.Minute
	if _, err := lsRemote(w, "origin", "--heads"); err != nil {
		t.Fatal(err)
	}
	remote, _ := gitOutput(clone, "remote", "get-url", "origin")
	if err := os.Rename(remote, remote+"-away"); err != nil {
		t.Fatal(err)
	}
	if _, err := lsRemote(w, "origin", "--heads"); err != nil {
		t.Error("asked again", err)
	}
	NewReal().ForgetRemote()
	if _, err := lsRemote(w, "origin", "--heads"); err == nil {
		t.Error("a forgotten answer was used")
	}
	if err := os.Rename(remote+"-away", remote); err != nil {
		t.Fatal(err)
	}
	if _, err := lsRemote(w, "origin", "--heads"); err == nil {
		t.Error("a failure was asked about again at once")
	}
	RemoteAnswerFor = 0
	if _, err := lsRemote(w, "origin", "--heads"); err != nil {
		t.Error("an old answer was used", err)
	}
}

func TestMain(m *testing.M) {
	RemoteAnswerFor = 0
	os.Exit(m.Run())
}
