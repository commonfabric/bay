package cli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/manifest"
)

func TestWithItem(t *testing.T) {
	f := newSpinoffFixture(t)
	t.Setenv("DOCKET_STATE", f.stateDir)
	f.addItem(t, "tooling", `{"name":"tooling","kind":"area","status":"open","agent":"codex"}`)
	f.eng.Config.Agents["plain"] = config.AgentConfig{Command: "plain"}
	if err := f.start("search", "labs", "claude", ""); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(filepath.Dir(f.stateDir), "manifest.json")
	agent := []manifest.Surface{{ID: 1, Name: "agent", Type: manifest.SurfaceTypeAgent}}
	for name, c := range map[string]struct {
		item, role string
		surfaces   []manifest.Surface
		asked      string
		agent      string
		prompt     string
		warning    string
		err        string
	}{
		"no item":                         {},
		"beside the lead":                 {item: "search", surfaces: agent, agent: "codex", prompt: helperPrompt("search")},
		"no agent in the item's own bay":  {item: "search", agent: "codex", prompt: startPrompt("search")},
		"no agent in another of its bays": {item: "search", role: "review", agent: "codex", prompt: helperPrompt("search")},
		"another agent":                   {item: "search", surfaces: agent, asked: "claude", agent: "claude", prompt: helperPrompt("search")},
		"an agent without instructions":   {item: "search", asked: "plain", agent: "plain", warning: "takes no first instruction"},
		"an item docket does not have":    {item: "gone", warning: `no item "gone"`},
		"a closed item":                   {item: "over", err: "docket reopen over"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := manifest.LockedUpdate(path, func(m *manifest.Manifest) error {
				b := m.FindDock("labs").FindBayByID("b1001")
				b.Item, b.Role, b.Surfaces = c.item, c.role, c.surfaces
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			opts, warn := surfaceNewOpts{Type: manifest.SurfaceTypeAgent, Agent: c.asked}, &bytes.Buffer{}
			err := withItem(f.eng, "labs", "b1001", &opts, warn)
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("error = %v, want %q", err, c.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if opts.Agent != c.agent || opts.Prompt != c.prompt {
				t.Errorf("agent %q, prompt %q; want %q, %q", opts.Agent, opts.Prompt, c.agent, c.prompt)
			}
			if (c.warning == "") != (warn.Len() == 0) || !strings.Contains(warn.String(), c.warning) {
				t.Errorf("warning = %q, want %q", warn, c.warning)
			}
		})
	}
}

func TestTheKeysOfAnEarlierSetupAreOffered(t *testing.T) {
	for key, was := range map[string]string{"M-a": "bay agent --pane", "M-A": "bay agent --window", "M-E": "bay edit --dock"} {
		for _, kb := range bayKeybindings {
			if kb.key != key || kb.table != "" {
				continue
			}
			old := kb
			old.cmd = was
			got := mismatchedBindings(old.canonicalLine(), bayKeybindings)
			if len(got) != 1 || got[0].canonical.cmd != kb.cmd {
				t.Errorf("%s bound to %q: %+v", key, was, got)
			}
			if got := mismatchedBindings(kb.canonicalLine(), bayKeybindings); len(got) != 0 {
				t.Errorf("%s bound as now: %+v", key, got)
			}
		}
	}
}
