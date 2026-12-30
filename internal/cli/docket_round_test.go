package cli

import (
	"path/filepath"
	"testing"

	"github.com/commonfabric/bay/internal/headless"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/manifest/manifesttest"
)

func TestRoundPageAndOpenRefusals(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "done", false)
	f.run(f.start("codex", "--model", "model-test"), "r1\n", true)
	f.waitRunning("r1")
	f.run(f.command("docket", "round", "r1"), "r1 review model-test running", true)
	f.run(f.command("agent", "open", "r1"), "round r1 is still running", false)
	f.write("release", "")
	f.run(f.command("agent", "wait", "r1"), "result.md", true)
	f.run(f.command("docket", "round", "r1"), "Result\n  review result\n", true)
	f.run(f.command("agent", "open", "r9"), "round r9 not found", false)
	if login := f.savedRecord("r1").Login; login != filepath.Join(f.dir, "codex-home") {
		t.Errorf("the record's login is %q", login)
	}

	// A round that goes on uses the login that has the conversation,
	// whatever the one that starts it uses.
	f.setenv("CODEX_HOME", filepath.Join(f.dir, "another-home"))
	f.setenv("BAY_HEADLESS_TEST_CODEX_HOME", filepath.Join(f.dir, "codex-home"))
	f.run(f.start("--continue", "r1"), "r2\n", true)
	f.run(f.command("agent", "wait", "r2", "--print"), "review result", true)

	// The bay's id can name another folder once the bay is closed.
	m := manifest.New()
	m.Docks = []manifest.Dock{{Name: "labs", Bays: []manifest.Bay{{ID: "b1001", Path: t.TempDir(), Type: manifest.BayTypeExternal}}}}
	if err := manifesttest.Save(f.manifestPath(), m); err != nil {
		t.Fatal(err)
	}
	f.run(f.command("agent", "open", "r1"), "which is closed", false)
}

func TestOpenRefusesAClaudeRound(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "done", false)
	f.write("release", "")
	f.run(f.start("claude", "--model", "model-test"), "r1\n", true)
	f.run(f.command("agent", "wait", "r1"), "", true)
	if r := f.savedRecord("r1"); r.State != headless.Done {
		t.Fatalf("record = %+v", r)
	}
	f.run(f.command("agent", "open", "r1"), "only Codex keeps", false)
}
