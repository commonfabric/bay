package git

import (
	"os"
	"path/filepath"
	"testing"
)

func commitFile(t *testing.T, clone, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(clone, name), []byte(name), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, "-C", clone, "add", name)
	gitRun(t, "-C", clone, "commit", "-m", name)
}

func TestReal_BranchLandedTestsTheBranchAndNotHEAD(t *testing.T) {
	clone := setupRemoteAndClone(t)
	r := NewReal()
	main, err := r.DefaultBranch(clone)
	if err != nil {
		t.Fatal(err)
	}
	gitRun(t, "-C", clone, "checkout", "-b", "feature")
	commitFile(t, clone, "only-here")
	gitRun(t, "-C", clone, "checkout", "--detach", "origin/"+main)
	if unpushed, err := r.HasUnpushedCommits(clone); err != nil || unpushed {
		t.Fatalf("HEAD: %v %v", unpushed, err)
	}
	want := func(when string, landed bool) {
		t.Helper()
		if got, err := r.BranchLanded(clone, "feature"); err != nil || got != landed {
			t.Errorf("%s: %v %v", when, got, err)
		}
	}
	want("an unpushed commit", false)
	if head, err := r.BranchIsHead(clone, "feature"); err != nil || head {
		t.Errorf("BranchIsHead: %v %v", head, err)
	}
	// The same patch on the default branch is landed.
	gitRun(t, "-C", clone, "checkout", "-B", main, "origin/"+main)
	commitFile(t, clone, "before")
	gitRun(t, "-C", clone, "cherry-pick", "feature")
	gitRun(t, "-C", clone, "push", "origin", main)
	want("an equal patch", true)
	gitRun(t, "-C", clone, "checkout", "feature")
	commitFile(t, clone, "more")
	want("another commit", false)
	gitRun(t, "-C", clone, "push", "origin", "feature")
	want("pushed", true)
	gitRun(t, "-C", clone, "merge", "-m", "m", "--no-ff", "origin/"+main)
	want("a merge commit of its own", false)
	// A branch whose only commit of its own is a merge.
	gitRun(t, "-C", clone, "checkout", "-b", "merged", "origin/"+main+"~1")
	gitRun(t, "-C", clone, "merge", "-m", "m", "--no-ff", "origin/"+main)
	if landed, err := r.BranchLanded(clone, "merged"); err != nil || landed {
		t.Errorf("a merge commit alone: %v %v", landed, err)
	}
	if _, err := r.BranchLanded(clone, "none"); err == nil {
		t.Error("no error for a branch that is not there")
	}
}
