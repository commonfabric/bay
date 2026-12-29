package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/headless"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/manifest/manifesttest"
)

// A round that names no agent goes to the helper of the lead in the pane
// it is started from.
func TestHeadlessRoundGoesToTheLeadsHelper(t *testing.T) {
	t.Parallel()
	f := newReviewFixture(t, "done", false)
	f.setenv("ANTIGRAVITY_CONVERSATION_ID", "neon-conversation")
	if err := os.MkdirAll(filepath.Join(f.dir, "config", "bay"), 0o700); err != nil {
		t.Fatal(err)
	}
	f.write("config/bay/config.toml", `
[agents.astra]
extends = "codex"
launch_args = ["-m", "model-test"]
[agents.neon-astra]
extends = "antigravity"
helpers = { review = ["astra"] }
`)
	lead := "neon-astra"
	m := manifest.New()
	m.Docks = []manifest.Dock{{Name: "labs", Bays: []manifest.Bay{{
		ID: "b1001", Path: filepath.Join(f.dir, "worktree"), Type: manifest.BayTypeExternal,
		Surfaces: []manifest.Surface{{ID: 1, Type: manifest.SurfaceTypeAgent, Name: "agent", Agent: &lead,
			Tmux: &manifest.TmuxAttrs{PaneID: "%fixture"}}},
	}}}}
	if err := manifesttest.Save(f.manifestPath(), m); err != nil {
		t.Fatal(err)
	}
	f.run(f.start("nobody"), `supports Codex and Claude only (got "nobody")`, false)
	f.run(f.start("neon-astra"), "Codex and Claude only", false)
	f.write("release", "")
	f.run(f.start(), "r1\n", true)
	f.run(f.command("agent", "wait", "r1", "--print"), "review result", true)
	r := f.show("r1")
	if r.Program != "codex" || r.Model != "model-test" || r.Agent != "astra" || r.OwnerID != "neon-conversation" {
		t.Errorf("record = %+v", r)
	}
	f.run(f.command("agent", "ls"), "review\t-\tastra\n", true)
	// A named agent needs no lead.
	f.run(f.start("astra", "second"), "r2\n", true)
	f.run(f.command("agent", "wait", "second"), "", true)
	// A model is for a named program.
	cmd := f.start()
	cmd.Args = append(cmd.Args, "--model", "model-x")
	f.run(cmd, "--model needs the agent it is for", false)
	// A pane that the bay does not have, in the bay's folder, is the lead's.
	f.setenv("TMUX_PANE", "%elsewhere")
	cmd = f.start()
	cmd.Args = append(cmd.Args, "--model", "model-x")
	f.run(cmd, "--model needs the agent it is for", false)
	// A round for the bay, named from another bay's pane, goes to Codex.
	cmd = f.start()
	cmd.Args = append(cmd.Args, "--bay", "b1001", "--dock", "labs")
	f.run(cmd, "r3\n", true)
	// The test's Codex ends with an error for any model but model-test.
	f.run(f.command("agent", "wait", "r3"), "review round failed", false)
	if r := f.show("r3"); r.Program != "codex" || r.Model != "" || r.Agent != "" {
		t.Errorf("from outside the bay: record = %+v", r)
	}
}

// The config accepts a helper for a role exactly when a headless round
// does.
func TestHelperRolesMatchHeadlessRounds(t *testing.T) {
	for _, program := range []string{"codex", "claude", "antigravity"} {
		for _, role := range []string{headless.Review, headless.Implement} {
			c, err := config.Parse(fmt.Sprintf("[agents.lead]\nextends = \"claude\"\nhelpers = { %s = [%q] }", role, program))
			if err != nil {
				t.Fatal(err)
			}
			accepts, runs := len(c.Validate()) == 0, headless.ValidateRound(program, role) == nil
			if accepts != runs {
				t.Errorf("%s %s: the config accepts it: %v, a round runs it: %v", program, role, accepts, runs)
			}
		}
	}
}

func TestStartShowAddsTheHelpers(t *testing.T) {
	f := newSpinoffFixture(t)
	f.eng.Config.Agents["neon-astra"] = config.AgentConfig{Extends: "antigravity", Helpers: map[string][]string{"implement": {"codex"}}}
	if err := f.show("search", "", "neon-astra"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "To implement (codex): `bay agent --headless --role implement") {
		t.Errorf("output = %q", f.out)
	} // With no agent named, it is the dock's.
	f.out.Reset()
	f.eng.Config.Docks = map[string]config.DockConfig{"labs": {Agent: "neon-astra"}}
	if err := f.show("search", "labs", ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "To implement (codex)") {
		t.Errorf("for the dock's agent, output = %q", f.out)
	}
}
