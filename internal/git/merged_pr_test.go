package git

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// fakeGH puts a gh on PATH that answers `gh pr view` with what the file
// view holds, and fails when the file is missing.
func fakeGH(t *testing.T) (view string) {
	t.Helper()
	bin := t.TempDir()
	view = filepath.Join(bin, "view.json")
	script := "#!/bin/sh\ncat " + view + " || { echo 'could not reach GitHub' >&2; exit 1; }\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return view
}

func setPRView(t *testing.T, view, state, head string) {
	t.Helper()
	merged := "null"
	if state == "MERGED" {
		merged = `"2026-12-03T00:00:00Z"`
	}
	body := fmt.Sprintf(`{"state":%q,"headRefOid":%q,"mergedAt":%s}`, state, head, merged)
	if err := os.WriteFile(view, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A branch merged by squashing is in its merged PR while its HEAD is the
// PR's head or one of its commits, and not once a commit is added.
func TestReal_LocalHeadInMergedPR(t *testing.T) {
	clone := setupRemoteAndClone(t)
	view := fakeGH(t)
	r := &Real{}
	gitRun(t, "-C", clone, "checkout", "-b", "work")
	writeCommit(t, clone, "a")
	first, _ := r.Head(clone)
	writeCommit(t, clone, "b")
	prHead, _ := r.Head(clone)
	want := func(in bool, fails bool, when string) {
		t.Helper()
		got, err := r.LocalHeadInMergedPR(clone, "7")
		if got != in || (err != nil) != fails {
			t.Errorf("%s: %v, %v; want %v, error %v", when, got, err, in, fails)
		}
	}

	setPRView(t, view, "MERGED", prHead)
	want(true, false, "HEAD is the merged PR's head")
	gitRun(t, "-C", clone, "checkout", "--detach", first)
	want(true, false, "HEAD is a commit of the merged PR")
	gitRun(t, "-C", clone, "checkout", "work")

	setPRView(t, view, "CLOSED", prHead)
	want(false, false, "the PR was closed without merging")
	setPRView(t, view, "OPEN", prHead)
	want(false, false, "the PR is open")

	setPRView(t, view, "MERGED", prHead)
	writeCommit(t, clone, "c")
	want(false, false, "a commit made after the merge")

	if err := os.Remove(view); err != nil {
		t.Fatal(err)
	}
	want(false, true, "GitHub cannot be asked")
}
