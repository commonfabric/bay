package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/headless"
	"github.com/commonfabric/bay/internal/manifest"
)

// continueRound continues round id to the end of the new round next.
func (f implementFixture) continueRound(id, next string) headless.Record {
	f.t.Helper()
	f.run(f.start("--continue", id), next+"\n", true)
	f.run(f.command("agent", "wait", next), "result.md", true)
	return f.show(next)
}

func TestContinueAnImplementRound(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-two")
	_, base := f.initRepository()
	first := f.finishImplement(true, "tester", "--model", "model-test")

	// The bay does not have the first round's commits, so the next round
	// starts from them.
	second := f.continueRound("r1", "r2")
	if second.Continues != "r1" || second.ConversationID != first.ConversationID || second.Role != headless.Implement ||
		second.Model != "model-test" || second.Name != "tester" || second.State != headless.Done {
		t.Fatalf("second round = %+v", second)
	}
	if second.BaseCommit != first.ResultCommit || second.BaseBranch != "implement/r1" || second.Clone == first.Clone {
		t.Fatalf("second round started from %+v", second.Implementation)
	}
	if got := f.git(f.repo, "rev-list", "--count", base+"..implement/r2"); got != "4" {
		t.Errorf("implement/r2 holds %s new commits, want both rounds' 4", got)
	}
	f.run(f.command("agent", "show", "r2"), "Continues: r1", true)

	// Once the bay has them, and work of its own, the next round starts
	// from the bay, also when the clones are gone. A name means the latest
	// round.
	f.git(f.bay, "merge", "--quiet", "--ff-only", "implement/r2")
	f.git(f.bay, "commit", "--quiet", "--allow-empty", "-m", "the lead's own commit")
	f.run(f.command("agent", "remove-clone", "r1", "r2"), "r2\tremoved", true)
	f.git(f.repo, "branch", "-D", "implement/r1", "implement/r2")
	third := f.continueRound("tester", "r3")
	if third.Continues != "r2" || third.BaseCommit != f.git(f.bay, "rev-parse", "HEAD") || third.BaseBranch != "bay-branch" {
		t.Fatalf("third round = %+v, started from %+v", third, third.Implementation)
	}
}

func TestContinueAReview(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "done", false)
	f.run(f.start("codex", "--model", "model-test"), "r1\n", true)
	f.waitRunning("r1")
	f.run(f.start("--continue", "r1"), "round r1 is still running", false)
	f.write("release", "")
	f.run(f.command("agent", "wait", "r1"), "result.md", true)
	if err := os.Remove(filepath.Join(f.dir, "release")); err != nil {
		t.Fatal(err)
	}
	f.run(f.start("--continue", "r1"), "r2\n", true)
	f.waitRunning("r2")
	f.run(f.start("--continue", "r1"), "round r2 is in the same conversation and has not finished", false)
	f.write("release", "")
	f.run(f.command("agent", "wait", "r2", "--print"), "review result", true)
	if brief := f.read("data/bay/headless/reviews/r2/brief"); brief != "review this\n" {
		t.Errorf("a continued review was given %q", brief)
	}
}

func TestContinueRefusals(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-two")
	f.initRepository()
	r := f.finishImplement(true, "--model", "model-test")
	for _, args := range [][]string{{"codex"}, {"--role", "implement"}, {"--model", "model-test"}} {
		f.run(f.start(append(args, "--continue", "r1")...), "leave them out", false)
	}
	f.run(f.start("--continue", "r9"), "round r9 not found", false)

	if err := manifest.LockedUpdate(f.manifestPath(), func(m *manifest.Manifest) error {
		dock := m.FindDock("labs")
		dock.Bays = append(dock.Bays, manifest.Bay{ID: "b1002", Path: f.repo, Type: manifest.BayTypeExternal})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	f.run(f.start("--bay", "b1002", "--dock", "labs", "--continue", "r1"), "round r1 is of bay labs/b1001", false)

	path := filepath.Join(f.dir, "data/bay/headless/reviews/r1/record.json")
	saved := f.read("data/bay/headless/reviews/r1/record.json")
	for _, change := range []struct{ old, new, want string }{
		{`"program":"codex"`, `"program":"claude"`, "only Codex keeps"},
		{`"conversation_id":"` + r.ConversationID + `",`, ``, "recorded no conversation"},
		{`"state":"done"`, `"state":"running"`, "broke off"},
		{`"result_commit":"` + r.ResultCommit + `"`, `"result_commit":"` + strings.Repeat("1", 40) + `"`, "lacks the commits of round r1"},
		{`"result_commit":"` + r.ResultCommit + `",`, ``, "were not read from its clone"},
	} {
		if strings.Count(saved, change.old) != 1 {
			t.Fatalf("record lacks %s: %s", change.old, saved)
		}
		if err := os.WriteFile(path, []byte(strings.Replace(saved, change.old, change.new, 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		f.run(f.start("--continue", "r1"), change.want, false)
	}
}
