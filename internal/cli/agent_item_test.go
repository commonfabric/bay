package cli

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/manifest"
)

func TestOpenWithItem(t *testing.T) {
	f := newSpinoffFixture(t)
	t.Setenv("DOCKET_STATE", f.stateDir)
	f.addItem(t, "tooling", `{"name":"tooling","kind":"area","status":"open","agent":"codex"}`)
	f.eng.Config.Agents["plain"] = config.AgentConfig{Command: "plain"}
	if err := f.start("search", "labs", "claude", ""); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(filepath.Dir(f.stateDir), "manifest.json")
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	agent := []manifest.Surface{{ID: 1, Name: "agent", Type: manifest.SurfaceTypeAgent}}
	shell := manifest.Surface{ID: 1, Name: "agent", Type: manifest.SurfaceTypeShell}
	helper := manifest.Surface{ID: 2, Name: "agent-2", Type: manifest.SurfaceTypeAgent}
	for name, c := range map[string]struct {
		item, role string
		surfaces   []manifest.Surface
		stopped    int // the surface of the lead that bay stopped
		held       bool
		asked      string
		resumed    bool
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
		"a stopped lead":                  {item: "search", surfaces: []manifest.Surface{shell}, stopped: 1, resumed: true, prompt: startPrompt("search")},
		"a stopped lead and a helper":     {item: "search", surfaces: []manifest.Surface{shell, helper}, stopped: 1, resumed: true, prompt: startPrompt("search")},
		"a stopped lead that runs again":  {item: "search", surfaces: agent, stopped: 1, agent: "codex", prompt: helperPrompt("search")},
		"one that runs in another pane":   {item: "search", surfaces: []manifest.Surface{helper}, stopped: 2, agent: "codex", prompt: helperPrompt("search")},
		"another agent for a stopped one": {item: "search", surfaces: []manifest.Surface{shell}, stopped: 1, asked: "claude", err: "leave out the agent"},
		"a message is being given":        {item: "search", held: true, err: "try again in a moment"},
		"a message and a running lead":    {item: "search", held: true, surfaces: agent, agent: "codex", prompt: helperPrompt("search")},
		"an item docket does not have":    {item: "gone", warning: `no item "gone"`},
		"a closed item":                   {item: "over", err: "docket reopen over"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := manifest.LockedUpdate(path, func(m *manifest.Manifest) error {
				b := m.FindDock("labs").FindBayByID("b1001")
				b.Item, b.Role, b.Surfaces = c.item, c.role, c.surfaces
				b.StoppedLead = nil
				if c.stopped != 0 {
					b.StoppedLead = &manifest.StoppedLead{Surface: c.stopped, Agent: "claude"}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if c.held {
				release, err := holdLock(tellFile("search", ".lock"), 0)
				if err != nil {
					t.Fatal(err)
				}
				defer release()
			}
			var opened []surfaceNewOpts
			resumed, warn := false, &bytes.Buffer{}
			err := openWithItem(f.eng, "labs", "b1001", surfaceNewOpts{Type: manifest.SurfaceTypeAgent, Agent: c.asked}, warn, itemOpener{
				pane: func(o surfaceNewOpts) error { opened = append(opened, o); return nil },
				lead: func(prompt string) error {
					opened, resumed = append(opened, surfaceNewOpts{Prompt: prompt}), true
					return nil
				},
			})
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("error = %v, want %q", err, c.err)
				}
				if len(opened) != 0 {
					t.Errorf("it opened %+v", opened)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(opened) != 1 || resumed != c.resumed {
				t.Fatalf("it opened %+v, resumed %v; want one, resumed %v", opened, resumed, c.resumed)
			}
			if opts := opened[0]; opts.Agent != c.agent || opts.Prompt != c.prompt {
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
