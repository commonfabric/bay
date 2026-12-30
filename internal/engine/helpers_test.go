package engine

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/quota"
)

func addCombination(eng *Engine) {
	eng.Config.Agents["astra"] = config.AgentConfig{Extends: "codex", LaunchArgs: []string{"-m", "gpt-6.3-astra"}}
	eng.Config.Agents["neon-astra"] = config.AgentConfig{Extends: "antigravity", Helpers: map[string][]string{"implement": {"astra", "opus"}}}
}

func lastCommand(eng *Engine) string {
	last := ""
	for _, c := range mockOf(eng).Calls {
		if c.Method == "RespawnPane" {
			last = c.Args[2]
		}
	}
	return last
}

func TestACombinationsLeadIsToldOfItsHelpers(t *testing.T) {
	eng, _ := accountEngine(t)
	addCombination(eng)
	const told = "bay agent --headless --role implement"
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "neon-astra", Prompt: "Take over the item."})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Take over the item. You direct", told, "astra, else opus", "bay agent --headless --continue <number> --brief <file>", "bay agent remove-clone <number>", "git branch -d implement/<number>"} {
		if got := lastCommand(eng); !strings.Contains(got, want) {
			t.Errorf("a new bay's lead got %q, without %q", got, want)
		}
	}
	for agent, want := range map[string]bool{"neon-astra": true, "antigravity": false} {
		if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: bay.ID, Type: manifest.SurfaceTypeAgent, Name: "x", Agent: agent, Prompt: "Take over the item."}); err != nil {
			t.Fatal(err)
		}
		if got := lastCommand(eng); strings.Contains(got, told) != want {
			t.Errorf("%s got %q", agent, got)
		}
	}
	if got := eng.WithHelpers("", "neon-astra"); got != "" {
		t.Errorf("an agent started without an instruction got %q", got)
	}
}

func TestLeadAgent(t *testing.T) {
	eng, _ := accountEngine(t)
	addCombination(eng)
	eng.Config.Agents["other"] = config.AgentConfig{Extends: "claude", Helpers: map[string][]string{"review": {"astra"}}}
	surface := func(agent, lead, pane string) manifest.Surface {
		return manifest.Surface{Agent: &agent, Lead: lead, Tmux: &manifest.TmuxAttrs{PaneID: pane}}
	}
	lead, standIn := surface("neon-astra", "", "%1"), surface("opus", "neon-astra", "%2")
	plain, other := surface("claude", "", "%3"), surface("other", "", "%4")
	shell := manifest.Surface{Tmux: &manifest.TmuxAttrs{PaneID: "%5"}}
	for _, c := range []struct {
		name, pane      string
		inside, outside string
		surfaces        []manifest.Surface
	}{
		{"the lead's pane", "%1", "neon-astra", "neon-astra", []manifest.Surface{plain, lead, other}},
		{"the pane of an agent in the lead's place", "%2", "neon-astra", "neon-astra", []manifest.Surface{standIn, other}},
		{"a pane whose agent has no helpers", "%3", "claude", "claude", []manifest.Surface{lead, plain}},
		{"a shell beside the lead", "%5", "neon-astra", "", []manifest.Surface{shell, plain, lead}},
		{"another bay's pane", "%9", "neon-astra", "", []manifest.Surface{lead, standIn}},
		{"another bay's pane, and two leads", "%9", "", "", []manifest.Surface{lead, other, lead}},
		{"no pane and no lead", "", "", "", []manifest.Surface{plain, shell}},
	} {
		bay := &manifest.Bay{Surfaces: c.surfaces}
		if got := eng.LeadAgent(bay, c.pane, true); got != c.inside {
			t.Errorf("%s, inside: %q, want %q", c.name, got, c.inside)
		}
		if got := eng.LeadAgent(bay, c.pane, false); got != c.outside {
			t.Errorf("%s, outside: %q, want %q", c.name, got, c.outside)
		}
	}
}

func TestChooseHelper(t *testing.T) {
	eng, _ := accountEngine(t)
	addCombination(eng)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	codex, claude := filepath.Join(home, ".codex"), filepath.Join(home, ".claude")
	at := func(used float64) quota.Reading {
		return quota.Reading{UsedPercent: used, ResetsAt: time.Now().Add(48 * time.Hour)}
	}
	for _, c := range []struct {
		name, want string
		readings   map[string]quota.Reading
	}{
		{"no readings", "astra", nil},
		{"room for the first", "astra", map[string]quota.Reading{codex: at(50), claude: at(0)}},
		{"the first is nearly full", "opus", map[string]quota.Reading{codex: at(95), claude: at(50)}},
		{"both are nearly full", "astra", map[string]quota.Reading{codex: at(95), claude: at(92)}},
		{"the first is used up, the second nearly", "opus", map[string]quota.Reading{codex: at(100), claude: at(95)}},
		{"both are used up", "", map[string]quota.Reading{codex: at(100), claude: at(100)}},
	} {
		eng.Logins = &readingLogins{byLogin: c.readings}
		got, err := eng.ChooseHelper([]string{"astra", "opus"})
		if (err == nil) != (c.want != "") || (err == nil && got.Name != c.want) {
			t.Errorf("%s: %+v, %v; want %q", c.name, got, err, c.want)
		}
		if err != nil && !strings.Contains(err.Error(), "astra: 100% of its weekly quota used, resets ") {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	eng.Logins = nil
	eng.Config.Agents["astra"] = config.AgentConfig{Extends: "codex", Disabled: true}
	if got, err := eng.ChooseHelper([]string{"astra", "opus"}); err != nil || got.Name != "opus" {
		t.Errorf("with astra disabled: %+v, %v; want opus", got, err)
	}
	if got, err := eng.ChooseHelper([]string{"astra"}); err == nil || !strings.Contains(err.Error(), "astra: disabled") {
		t.Errorf("with every helper disabled: %+v, %v", got, err)
	}
	addCombination(eng)
	// A round runs under the login that its starter's environment names.
	t.Setenv("CODEX_HOME", filepath.Join(home, "second"))
	logins := &readingLogins{}
	eng.Logins = logins
	if _, err := eng.ChooseHelper([]string{"astra"}); err != nil || logins.calls[0][0].Login != filepath.Join(home, "second") {
		t.Errorf("asked for %+v, %v", logins.calls, err)
	}
}

// fullLead is an engine in which neon-astra has helpers and the fallback
// opus, and only Antigravity's quota is used up.
func fullLead(t *testing.T) (eng *Engine, agy, claude, codex string) {
	t.Helper()
	eng, _ = accountEngine(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	agy, claude, codex = filepath.Join(home, ".gemini/antigravity-cli"), filepath.Join(home, ".claude"), filepath.Join(home, ".codex")
	for _, dir := range []string{agy, claude, codex} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	addCombination(eng)
	setFallbacks(eng, "opus")
	eng.Config.Accounts = nil
	eng.Config.FallbackAgents = []string{"codex"}
	eng.Stderr = io.Discard
	future := time.Now().Add(48 * time.Hour)
	eng.Logins = &readingLogins{byLogin: map[string]quota.Reading{
		agy: {UsedPercent: 100, ResetsAt: future}, claude: {UsedPercent: 10, ResetsAt: future}, codex: {UsedPercent: 10, ResetsAt: future},
	}}
	return eng, agy, claude, codex
}

func setFallbacks(eng *Engine, own ...string) {
	ac := eng.Config.Agents["neon-astra"]
	ac.FallbackAgents = own
	eng.Config.Agents["neon-astra"] = ac
}

// A combination named with --agent goes to its own fallback, and to no
// other. The fallback takes the lead's place and directs its helpers.
func TestACombinationsOwnFallback(t *testing.T) {
	eng, _, _, _ := fullLead(t)
	check := func(how string, s manifest.Surface, agent, lead string) {
		t.Helper()
		if *s.Agent != agent || s.Lead != lead {
			t.Errorf("%s: started %s with the lead %q, want %s with %q", how, *s.Agent, s.Lead, agent, lead)
		}
		if got := lastCommand(eng); !strings.Contains(got, "astra, else opus") {
			t.Errorf("%s: it was told %q", how, got)
		}
		if got := eng.LeadAgent(&manifest.Bay{Surfaces: []manifest.Surface{s}}, s.Tmux.PaneID, false); got != "neon-astra" {
			t.Errorf("%s: its rounds go to the helpers of %q", how, got)
		}
	}
	for _, c := range []struct {
		own         []string
		agent, lead string
	}{{nil, "neon-astra", ""}, {[]string{"opus"}, "opus", "neon-astra"}} {
		setFallbacks(eng, c.own...)
		bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "neon-astra", Prompt: "Go."})
		if err != nil {
			t.Fatal(err)
		}
		check("a new bay", agentSurface(t, eng, bay.ID), c.agent, c.lead)
		if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: bay.ID, Type: manifest.SurfaceTypeAgent, Name: "second", Agent: "neon-astra", Prompt: "Go."}); err != nil {
			t.Fatal(err)
		}
		now, err := eng.BayShow("labs", bay.ID)
		if err != nil {
			t.Fatal(err)
		}
		check("a new pane", *now.FindSurface("second"), c.agent, c.lead)
	}
}

// A closed pane comes back with its lead.
func TestARestoredPaneKeepsItsLead(t *testing.T) {
	eng, _, _, _ := fullLead(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Shell: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.SurfaceAdd(SurfaceAddOptions{DockName: "labs", BayName: bay.ID, Type: manifest.SurfaceTypeAgent, Name: "lead", Agent: "neon-astra", Prompt: "Go."}); err != nil {
		t.Fatal(err)
	}
	if err := eng.SurfaceClose("labs", bay.ID, "lead", true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := eng.SurfaceRestore("labs"); err != nil {
		t.Fatal(err)
	}
	now, err := eng.BayShow("labs", bay.ID)
	if err != nil {
		t.Fatal(err)
	}
	if s := now.FindSurface("lead"); s == nil || *s.Agent != "opus" || s.Lead != "neon-astra" {
		t.Errorf("restored %+v", s)
	}
}

func TestAMoveKeepsTheLead(t *testing.T) {
	eng, _, _, _ := fullLead(t)
	helpers := map[string][]string{"review": {"opus"}}
	eng.Config.Agents["other"] = config.AgentConfig{Extends: "codex", Helpers: helpers}
	eng.Config.Agents["leading-opus"] = config.AgentConfig{Extends: "claude", Helpers: helpers}
	setFallbacks(eng, "leading-opus")
	for _, c := range []struct{ lead, to, want string }{
		{"neon-astra", "neon-astra", ""},
		{"neon-astra", "codex", "neon-astra"},
		{"neon-astra", "leading-opus", "neon-astra"}, // its fallback, whatever helpers that has
		{"neon-astra", "other", ""},                  // another combination
		{"claude", "codex", ""},
	} {
		if got := eng.leadAfterMove("labs", c.lead, c.to); got != c.want {
			t.Errorf("%s moved to %s has the lead %q, want %q", c.lead, c.to, got, c.want)
		}
	}
}

// The fallbacks of a pane whose agent took its lead's place are the lead's.
func TestSurfaceFallbacks(t *testing.T) {
	eng, _, _, _ := fullLead(t)
	setFallbacks(eng, "opus", "astra")
	for _, c := range []struct{ agent, lead, want string }{
		{"neon-astra", "", "opus astra"},
		{"opus", "neon-astra", "neon-astra astra"},
		{"astra", "neon-astra", "neon-astra opus"},
		{"opus", "", "codex"},
		{"opus", "removed", "codex"},
	} {
		var got []string
		for _, fb := range eng.SurfaceFallbacks("labs", &manifest.Surface{Agent: &c.agent, Lead: c.lead}) {
			got = append(got, fb.Agent)
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%s in the place of %q: %v, want %s", c.agent, c.lead, got, c.want)
		}
	}
}
