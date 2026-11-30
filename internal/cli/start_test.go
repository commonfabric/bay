package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestStart(t *testing.T) {
	f := newSpinoffFixture(t)
	if err := f.start("over", "labs", "", ""); err == nil {
		t.Error("started a closed item")
	}
	if err := f.start("nothing", "labs", "", ""); err == nil {
		t.Error("started an item docket does not have")
	}
	if err := f.start("search", "labs", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.start("search", "labs", "", ""); err == nil || !strings.Contains(err.Error(), "already has a bay, labs/b1001") {
		t.Errorf("starting an item that has a bay: %v", err)
	}
}

func TestStartShowChangesNothing(t *testing.T) {
	f := newSpinoffFixture(t)
	if err := f.show("search"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{startPrompt("search"), "bay start search", "the record of search"} {
		if !strings.Contains(f.out.String(), want) {
			t.Errorf("output lacks %q", want)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("calls = %v", f.calls)
	}
}

// An item whose last bay was closed by hand, and an area, can be started.
func TestStartAfterTheLastBayIsClosed(t *testing.T) {
	for _, name := range []string{"search", "tooling"} {
		f := newSpinoffFixture(t)
		if err := f.start(name, "labs", "", ""); err != nil {
			t.Fatal(err)
		}
		if err := f.eng.BayClose("labs", "b1001", true); err != nil {
			t.Fatal(err)
		}
		f.out.Reset()
		if err := f.start(name, "labs", "", ""); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !strings.Contains(f.out.String(), "Started an agent on "+name) {
			t.Errorf("%s: output = %q", name, f.out.String())
		}
	}
}

func TestStartRefusesAnItemWhoseBayHasItsOldName(t *testing.T) {
	f := newSpinoffFixture(t)
	if err := f.start("search", "labs", "", ""); err != nil {
		t.Fatal(err)
	}
	f.addItem(t, "search", `{"name":"search","kind":"goal","status":"closed"}`)
	if err := f.start("search", "labs", "", ""); err == nil {
		t.Fatal("started a closed item")
	}
	f.addItem(t, "find", `{"name":"find","kind":"goal","status":"open","aliases":["search"]}`)
	if err := os.RemoveAll(filepath.Join(f.stateDir, "items", "search")); err != nil {
		t.Fatal(err)
	}
	if err := f.start("find", "labs", "", ""); err == nil || !strings.Contains(err.Error(), "already has a bay, labs/b1001") {
		t.Errorf("err = %v", err)
	}
}

func TestUnmergedBranch(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	git := func(at string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", at, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		git(repo, "add", "-A")
		git(repo, "commit", "-qm", name)
	}
	git(dir, "init", "-q", "--bare", "-b", "main", "origin.git")
	git(dir, "clone", "-q", "origin.git", "repo")
	git(repo, "checkout", "-q", "-B", "main")
	write("base", "x")
	git(repo, "push", "-q", "-u", "origin", "main")
	git(repo, "remote", "set-head", "origin", "main")
	git(repo, "branch", "same")
	git(repo, "checkout", "-q", "-b", "open")
	write("open", "x")
	git(repo, "checkout", "-q", "-b", "pushed")
	write("pushed", "x")
	git(repo, "push", "-q", "origin", "pushed")
	git(repo, "checkout", "-q", "main")
	git(repo, "branch", "-D", "pushed")
	// A branch of two commits, squashed into main.
	git(repo, "checkout", "-q", "-b", "squashed", "main")
	write("one", "x")
	write("two", "x")
	git(repo, "checkout", "-q", "main")
	git(repo, "merge", "-q", "--squash", "squashed")
	git(repo, "commit", "-qm", "squash")
	write("later", "x")
	git(repo, "push", "-q", "origin", "main")
	for branch, want := range map[string]bool{"open": true, "pushed": true, "same": false, "squashed": false, "absent": false} {
		if got := unmergedBranch(repo, branch); got != want {
			t.Errorf("%s: %v, want %v", branch, got, want)
		}
	}
}

func TestStartOnABranchThatIsNotThereChangesNothing(t *testing.T) {
	f := newSpinoffFixture(t)
	if err := f.start("search", "labs", "", "absent"); err == nil || !strings.Contains(err.Error(), "no branch") {
		t.Errorf("err = %v", err)
	}
	if len(f.calls) != 0 || f.count("NewWindowInBackground") != 0 {
		t.Errorf("calls = %v", f.calls)
	}
}

func TestSpinoffRecordsTheDockItRecommends(t *testing.T) {
	f := newSpinoffFixture(t)
	o := spinoffOpts()
	o.Wait, o.Recommended = true, true
	if err := f.create(o); err != nil {
		t.Fatal(err)
	}
	if !f.called("site keys dock labs") {
		t.Errorf("calls = %v", f.calls)
	}
	f = newSpinoffFixture(t)
	o.Dock = "nowhere"
	if err := f.create(o); err == nil || len(f.calls) != 0 {
		t.Errorf("an unknown dock: %v, calls %v", err, f.calls)
	}
	// A dock that was not named is not a recommendation.
	f = newSpinoffFixture(t)
	if err := f.create(spinoffOpts()); err != nil || f.called("site keys dock") {
		t.Errorf("%v, calls %v", err, f.calls)
	}
}
