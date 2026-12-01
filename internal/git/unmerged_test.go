package git

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

func changed(r *Real, path string) (int, error) {
	found, err := r.Changes(path, "HEAD")
	return len(found.Names), err
}

func TestReal_ChangesCounts(t *testing.T) {
	clone := setupRemoteAndClone(t)
	r := &Real{}
	if n, err := changed(r, clone); err != nil || n != 0 {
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
	if n, err := changed(r, clone); err != nil || n != 3 {
		t.Errorf("three files: %d, %v", n, err)
	}
}

func TestReal_SnapshotChangesWithTheContentAndNotTheCounts(t *testing.T) {
	clone := setupRemoteAndClone(t)
	r := &Real{}
	seen := map[string]string{}
	take := func(when string) {
		t.Helper()
		found, err := r.Changes(clone, "HEAD")
		s := found.Content
		if err != nil {
			t.Fatal(when, err)
		}
		if again, _ := r.Changes(clone, "HEAD"); again.Content != s {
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

func TestReal_RemoteHasHead(t *testing.T) {
	clone := setupRemoteAndClone(t)
	r := &Real{}
	want := func(want bool, when string) {
		t.Helper()
		if got, err := r.RemoteHasHead(clone); err != nil || got != want {
			t.Errorf("%s: %v, %v", when, got, err)
		}
	}
	gitRun(t, "-C", clone, "checkout", "-b", "work")
	writeCommit(t, clone, "x")
	want(false, "not pushed")
	gitRun(t, "-C", clone, "push", "-u", "origin", "work")
	want(true, "pushed")
	writeCommit(t, clone, "y")
	want(false, "ahead")
	gitRun(t, "-C", clone, "reset", "--hard", "HEAD~1")
	// Deleted on the remote, while the local copy of it stays.
	remote, err := gitOutput(clone, "remote", "get-url", "origin")
	if err != nil {
		t.Fatal(err)
	}
	gitRun(t, "-C", remote, "update-ref", "-d", "refs/heads/work")
	if _, err := revParse(clone, "origin/work"); err != nil {
		t.Fatal("the local copy is gone")
	}
	want(false, "deleted on the remote")
	gitRun(t, "-C", clone, "checkout", "--detach")
	want(false, "detached")
}

func TestANetworkCommandIsStopped(t *testing.T) {
	old := networkTimeout
	networkTimeout = 200 * time.Millisecond
	defer func() { networkTimeout = old }()
	start := time.Now()
	// The child of the shell keeps the output open after the shell is killed.
	if _, err := network("sh", "-c", "sleep 20; echo").CombinedOutput(); err == nil {
		t.Error("no error")
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("took %v", took)
	}
}

func TestReal_PRBaseIsDefault(t *testing.T) {
	clone := setupRemoteAndClone(t)
	r := &Real{}
	main, err := r.DefaultBranch(clone)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	for base, want := range map[string]bool{main: true, "feature": false} {
		if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\necho "+base+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if got, err := r.PRBaseIsDefault(clone, "#7"); err != nil || got != want {
			t.Errorf("%s: %v, %v", base, got, err)
		}
	}
}

func TestReal_ChangesNames(t *testing.T) {
	clone := setupRemoteAndClone(t)
	r := &Real{}
	writeCommit(t, clone, "a")
	writeCommit(t, clone, "b-long-name")
	if err := os.WriteFile(filepath.Join(clone, "a"), []byte("changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, "-C", clone, "mv", "b-long-name", "c")
	if err := os.WriteFile(filepath.Join(clone, "new one"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	found, err := r.Changes(clone, "HEAD")
	names := found.Names
	if err != nil || strings.Join(names, "|") != "a|b-long-name|c|new one" {
		t.Errorf("%q, %v", names, err)
	}
}

func TestReal_ALocalGitThatHangsIsAnError(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte("#!/bin/sh\nsleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	defer func(d time.Duration) { localTimeout = d }(localTimeout)
	localTimeout = 100 * time.Millisecond
	r := &Real{}
	start := time.Now()
	for name, ask := range map[string]func() error{
		"Head":            func() error { _, err := r.Head(dir); return err },
		"Changes":         func() error { _, err := r.Changes(dir, "HEAD"); return err },
		"UnmergedCommits": func() error { _, err := r.UnmergedCommits(dir); return err },
		"IgnoredFiles":    func() error { _, err := r.IgnoredFiles(dir, Rebuildable{}); return err },
		"StatusCount":     func() error { _, err := r.StatusCount(dir); return err },
	} {
		if ask() == nil {
			t.Error(name)
		}
	}
	if time.Since(start) > 20*time.Second {
		t.Error("not bounded")
	}
}
