package git

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// A worktree's submodule repositories are named whether or not they are
// checked out, and a commit made in one changes their state.
func TestReal_SubmodulesOfAWorktree(t *testing.T) {
	root := setupRemoteAndClone(t)
	sub := setupRemoteAndClone(t)
	r := &Real{}
	wt := filepath.Join(t.TempDir(), "wt")
	gitRun(t, "-C", root, "worktree", "add", "--detach", wt)
	if names, _, err := r.Submodules(wt); err != nil || len(names) != 0 {
		t.Fatalf("no submodule: %q, %v", names, err)
	}
	gitRun(t, "-C", wt, "-c", "protocol.file.allow=always", "submodule", "add", sub, "sub")
	gitRun(t, "-C", wt, "commit", "-m", "sub")
	names, _, err := r.Submodules(wt)
	if err != nil || !slices.Equal(names, []string{"sub"}) {
		t.Fatalf("checked out: %q, %v", names, err)
	}
	// The submodule's repository is in the worktree's own git folder.
	gitDir, err := gitOutput(wt, "rev-parse", "--absolute-git-dir")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(gitDir, "modules", "sub")); err != nil {
		t.Fatal(err)
	}
	inside := filepath.Join(wt, "sub")
	gitRun(t, "-C", inside, "config", "user.email", "test@test.com")
	gitRun(t, "-C", inside, "config", "user.name", "Test")
	gitRun(t, "-C", inside, "checkout", "-b", "work")
	_, before, err := r.Submodules(wt)
	if err != nil {
		t.Fatal(err)
	}
	writeCommit(t, inside, "unpushed")
	_, after, err := r.Submodules(wt)
	if err != nil || after == before {
		t.Errorf("a commit in it does not change the state: %v", err)
	}
	gitRun(t, "-C", wt, "submodule", "deinit", "-f", "sub")
	if names, _, err := r.Submodules(wt); err != nil || !slices.Equal(names, []string{"sub"}) {
		t.Errorf("not checked out: %q, %v", names, err)
	}
}

// A gitlink checked out with a git folder of its own is named, and so is
// anything in modules that is in no repository.
func TestReal_SubmodulesWithTheirOwnGitFolder(t *testing.T) {
	root := setupRemoteAndClone(t)
	inner := filepath.Join(root, "inner")
	gitRun(t, "init", inner)
	gitRun(t, "-C", inner, "-c", "user.email=t@t", "-c", "user.name=T", "commit", "--allow-empty", "-m", "one")
	gitRun(t, "-C", root, "add", "inner")
	gitDir, err := gitOutput(root, "rev-parse", "--absolute-git-dir")
	if err != nil {
		t.Fatal(err)
	}
	stray := filepath.Join(gitDir, "modules", "gone", "objects")
	if err := os.MkdirAll(stray, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"x", "y"} {
		if err := os.WriteFile(filepath.Join(stray, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A folder with HEAD and no objects is no repository.
	half := filepath.Join(gitDir, "modules", "half")
	if err := os.MkdirAll(half, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(half, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	names, _, err := (&Real{}).Submodules(root)
	if err != nil || !slices.Equal(names, []string{"gone/objects", "half", "inner"}) {
		t.Errorf("%q, %v", names, err)
	}
}
