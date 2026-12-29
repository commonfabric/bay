package config

import (
	"strings"
	"testing"
)

const combination = `
fallback_agents = ["claude"]

[agents.codex]
args = ["--approve-for-me"]

[agents.astra]
extends = "codex"
launch_args = ["-m", "gpt-6.3-astra", "-c", "model_reasoning_effort=high"]

[agents.neon-astra]
extends = "antigravity"
launch_args = ["--model", "gemini-4-neon-high"]
helpers = { implement = ["astra", "codex"], review = ["opus"] }

[agents.with-fallback]
extends = "antigravity"
fallback_agents = ["opus"]
helpers = { implement = ["astra"] }
`

func parseCombination(t *testing.T) *Config {
	t.Helper()
	c, err := Parse(combination)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestResolveRoundAgent(t *testing.T) {
	c := parseCombination(t)
	if errs := c.Validate(); len(errs) != 0 {
		t.Fatalf("Validate() = %v", errs)
	}
	for name, want := range map[string]RoundAgent{
		"codex":  {Name: "codex", Program: "codex"},
		"astra":  {Name: "astra", Program: "codex", Model: "gpt-6.3-astra", Effort: "high"},
		"opus":   {Name: "opus", Program: "claude", Model: "opus[1m]"},
		"sonnet": {Name: "sonnet", Program: "claude", Model: "sonnet"},
	} {
		if got, err := c.ResolveRoundAgent(name); err != nil || got != want {
			t.Errorf("ResolveRoundAgent(%s) = %+v, %v; want %+v", name, got, err, want)
		}
	}
	for _, args := range [][]string{
		{"-s", "danger-full-access"}, {"-c", "sandbox_mode=danger-full-access"}, {"-m"}, {"-m", "-s"},
		{"--dangerously-bypass-approvals-and-sandbox"}, {"-m", "x", "--search"},
	} {
		c.Agents["astra"] = AgentConfig{Extends: "codex", LaunchArgs: args}
		if got, err := c.ResolveRoundAgent("astra"); err == nil {
			t.Errorf("launch_args %q gave %+v", args, got)
		}
	}
	c.Agents["astra"] = AgentConfig{Extends: "codex", Env: map[string]string{"CODEX_HOME": "/x"}}
	if _, err := c.ResolveRoundAgent("astra"); err == nil {
		t.Error("a profile's env was dropped without an error")
	}
	c.Agents["astra"] = AgentConfig{Extends: "codex", Disabled: true}
	if _, err := c.ResolveRoundAgent("astra"); err == nil {
		t.Error("a disabled agent resolved")
	}
}

func TestValidateHelpers(t *testing.T) {
	for helpers, want := range map[string]string{
		`{ implement = ["opus"] }`:        "cannot implement",
		`{ implement = ["antigravity"] }`: "cannot implement",
		`{ plan = ["astra"] }`:            "the roles are implement and review",
		`{ review = ["nobody"] }`:         `"nobody" is not a known`,
	} {
		c, err := Parse("[agents.astra]\nextends = \"codex\"\n[agents.lead]\nextends = \"claude\"\nhelpers = " + helpers)
		if err != nil {
			t.Fatal(err)
		}
		if errs := strings.Join(c.Validate(), "\n"); !strings.Contains(errs, want) {
			t.Errorf("helpers %s: Validate() = %q, want %q", helpers, errs, want)
		}
	}
}

func TestOwnFallbacks(t *testing.T) {
	c := parseCombination(t)
	for agent, want := range map[string]string{"antigravity": "claude", "neon-astra": "", "with-fallback": "opus"} {
		if got := strings.Join(c.ResolvedFallbackAgents("labs", agent), ","); got != want {
			t.Errorf("fallbacks of %s = %q, want %q", agent, got, want)
		}
	}
	// A list with no helper in it does not make an agent a combination.
	c.Agents["emptied"] = AgentConfig{Extends: "antigravity", Helpers: map[string][]string{"implement": {}}}
	if got := strings.Join(c.ResolvedFallbackAgents("labs", "emptied"), ","); got != "claude" {
		t.Errorf("fallbacks of an agent with an empty helper list = %q, want claude", got)
	}
	// An entry that adjusts a built-in profile keeps its helpers.
	c.Agents["opus"] = AgentConfig{Helpers: map[string][]string{"implement": {"astra"}}}
	if got := c.Helpers("opus", "implement"); len(got) != 1 || got[0] != "astra" {
		t.Errorf("Helpers(opus) = %v", got)
	}
}

func TestHelpersOwnFallbacks(t *testing.T) {
	c := parseCombination(t)
	c.Agents["astra"] = AgentConfig{Extends: "codex", FallbackAgents: []string{"antigravity", "opus", "codex"}}
	c.Agents["lead"] = AgentConfig{Extends: "claude", Helpers: map[string][]string{
		"review": {"astra", "sonnet", "opus"}, "implement": {"astra"},
	}}
	for role, want := range map[string]string{"review": "astra opus codex sonnet", "implement": "astra codex"} {
		if got := strings.Join(c.Helpers("lead", role), " "); got != want {
			t.Errorf("Helpers(lead, %s) = %q, want %q", role, got, want)
		}
	}
}
