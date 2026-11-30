package git

import (
	"os"
	"path/filepath"
	"testing"
)

func writeCommit(t *testing.T, clone, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(clone, name), []byte(name), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, "-C", clone, "add", name)
	gitRun(t, "-C", clone, "commit", "-m", name)
}

func TestReal_UnmergedCommits(t *testing.T) {
	clone := setupRemoteAndClone(t)
	r := &Real{}
	main, err := r.DefaultBranch(clone)
	if err != nil {
		t.Fatal(err)
	}
	want := func(n int, when string) {
		t.Helper()
		got, err := r.UnmergedCommits(clone)
		if err != nil || got != n {
			t.Errorf("%s: %d, %v; want %d", when, got, err, n)
		}
	}
	want(0, "at the default branch")
	gitRun(t, "-C", clone, "checkout", "--detach", "origin/"+main)
	want(0, "detached at the default branch")
	gitRun(t, "-C", clone, "checkout", "-b", "work")
	writeCommit(t, clone, "a")
	writeCommit(t, clone, "b")
	want(2, "two local commits")
	gitRun(t, "-C", clone, "push", "-u", "origin", "work")
	if unpushed, err := r.HasUnpushedCommits(clone); err != nil || unpushed {
		t.Fatalf("pushed branch: %v, %v", unpushed, err)
	}
	want(2, "pushed and not merged")

	// The same patches on the default branch, as new commits.
	gitRun(t, "-C", clone, "checkout", main)
	gitRun(t, "-C", clone, "commit", "--allow-empty", "-m", "between")
	gitRun(t, "-C", clone, "cherry-pick", "work~1")
	gitRun(t, "-C", clone, "push")
	gitRun(t, "-C", clone, "checkout", "work")
	want(1, "one patch landed")
	gitRun(t, "-C", clone, "checkout", main)
	gitRun(t, "-C", clone, "cherry-pick", "work")
	gitRun(t, "-C", clone, "push")
	gitRun(t, "-C", clone, "checkout", "work")
	want(0, "both patches landed")

	// A merge commit is counted by history.
	gitRun(t, "-C", clone, "merge", "--no-edit", "origin/"+main)
	if n, err := r.UnmergedCommits(clone); err != nil || n == 0 {
		t.Errorf("a merge commit: %d, %v", n, err)
	}
	gitRun(t, "-C", clone, "update-ref", "-d", "refs/remotes/origin/"+main)
	if _, err := r.UnmergedCommits(clone); err == nil {
		t.Error("no error without the remote's default branch")
	}
}

func TestReal_DirtyFiles(t *testing.T) {
	clone := setupRemoteAndClone(t)
	r := &Real{}
	if n, err := r.DirtyFiles(clone); err != nil || n != 0 {
		t.Errorf("clean: %d, %v", n, err)
	}
	if err := os.MkdirAll(filepath.Join(clone, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a", "dir/b", "dir/c"} {
		if err := os.WriteFile(filepath.Join(clone, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := r.DirtyFiles(clone); err != nil || n != 3 {
		t.Errorf("three files: %d, %v", n, err)
	}
}

func TestReal_SnapshotChangesWithTheContentAndNotTheCounts(t *testing.T) {
	clone := setupRemoteAndClone(t)
	r := &Real{}
	seen := map[string]string{}
	take := func(when string) {
		t.Helper()
		s, err := r.Snapshot(clone)
		if err != nil {
			t.Fatal(when, err)
		}
		if again, _ := r.Snapshot(clone); again != s {
			t.Errorf("%s: not stable", when)
		}
		for old, name := range seen {
			if old == s {
				t.Errorf("%s is the same as %s", when, name)
			}
		}
		seen[s] = when
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(clone, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	take("clean")
	write("a", "one")
	take("a file")
	write("a", "two")
	take("the same file, other content")
	gitRun(t, "-C", clone, "add", "a")
	take("staged")
	gitRun(t, "-C", clone, "commit", "-m", "a")
	take("committed")
	gitRun(t, "-C", clone, "commit", "--amend", "-m", "b")
	take("amended")
}
