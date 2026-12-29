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
	"github.com/commonfabric/bay/internal/tmux"
)

func addCombination(eng *Engine) {
	eng.Config.Agents["astra"] = config.AgentConfig{Extends: "codex", LaunchArgs: []string{"-m", "gpt-6.3-astra"}}
	eng.Config.Agents["neon-astra"] = config.AgentConfig{Extends: "antigravity", Helpers: map[string][]string{"implement": {"astra", "opus"}}}
}

func lastCommand(eng *Engine) string {
	last := ""
	for _, c := range eng.Tmux.(*tmux.Mock).Calls {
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
	if got := lastCommand(eng); !strings.Contains(got, "Take over the item. You direct") || !strings.Contains(got, told) || !strings.Contains(got, "astra, else opus") {
		t.Errorf("a new bay's lead got %q", got)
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
	surface := func(agent, pane string) manifest.Surface {
		return manifest.Surface{Agent: &agent, Tmux: &manifest.TmuxAttrs{PaneID: pane}}
	}
	lead, plain, other := surface("neon-astra", "%1"), surface("claude", "%2"), surface("other", "%3")
	shell := manifest.Surface{Tmux: &manifest.TmuxAttrs{PaneID: "%4"}}
	for _, c := range []struct {
		name, pane, want string
		surfaces         []manifest.Surface
	}{
		{"the pane's own agent", "%1", "neon-astra", []manifest.Surface{plain, lead}},
		{"a pane whose agent has no helpers", "%2", "claude", []manifest.Surface{lead, plain}},
		{"a pane that is not the bay's", "%9", "neon-astra", []manifest.Surface{shell, plain, lead}},
		{"no pane, and two leads", "", "", []manifest.Surface{lead, other}},
		{"no lead", "", "", []manifest.Surface{plain, shell}},
	} {
		if got := eng.LeadAgent(&manifest.Bay{Surfaces: c.surfaces}, c.pane); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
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
	// A round runs under the login that its starter's environment names.
	t.Setenv("CODEX_HOME", filepath.Join(home, "second"))
	logins := &readingLogins{}
	eng.Logins = logins
	if _, err := eng.ChooseHelper([]string{"astra"}); err != nil || logins.calls[0][0].Login != filepath.Join(home, "second") {
		t.Errorf("asked for %+v, %v", logins.calls, err)
	}
}

// A combination named with --agent goes to its own fallback, and to no
// other.
func TestACombinationsOwnFallback(t *testing.T) {
	eng, _ := accountEngine(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	agy, codex := filepath.Join(home, ".gemini/antigravity-cli"), filepath.Join(home, ".codex")
	for _, dir := range []string{agy, codex} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	addCombination(eng)
	eng.Stderr = io.Discard
	eng.Config.FallbackAgents = []string{"codex"}
	future := time.Now().Add(48 * time.Hour)
	eng.Logins = &readingLogins{byLogin: map[string]quota.Reading{
		agy: {UsedPercent: 100, ResetsAt: future}, codex: {UsedPercent: 10, ResetsAt: future},
	}}
	for _, c := range []struct {
		own  []string
		want string
	}{{nil, "neon-astra"}, {[]string{"astra"}, "astra"}} {
		ac := eng.Config.Agents["neon-astra"]
		ac.FallbackAgents = c.own
		eng.Config.Agents["neon-astra"] = ac
		bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "neon-astra"})
		if err != nil {
			t.Fatal(err)
		}
		if got := *agentSurface(t, eng, bay.ID).Agent; got != c.want {
			t.Errorf("with its own fallbacks %v it started %s, want %s", c.own, got, c.want)
		}
	}
}
