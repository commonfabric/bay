package config

import (
	"maps"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

func parseConfig(t *testing.T, text string) *Config {
	t.Helper()
	var c Config
	if _, err := toml.Decode(text, &c); err != nil {
		t.Fatal(err)
	}
	return &c
}

func TestAgentKeys(t *testing.T) {
	builtin := map[string]string{"claude": "c", "codex": "x", "antigravity": "g", "fable": "f", "opus": "o"}
	with := func(change func(map[string]string)) map[string]string {
		m := maps.Clone(builtin)
		change(m)
		return m
	}
	for _, c := range []struct {
		name, config string
		want         map[string]string
		problem      string
	}{
		{"no config", "", builtin, ""},
		{"an agent of the config", "[agents.neon]\nextends = \"antigravity\"\nkey = \"n\"",
			with(func(m map[string]string) { m["neon"] = "n" }), ""},
		{"an agent with no key", "[agents.neon]\nextends = \"antigravity\"", builtin, ""},
		{"a changed letter", "[agents.opus]\nkey = \"p\"", with(func(m map[string]string) { m["opus"] = "p" }), ""},
		{"a removed letter", "[agents.opus]\nkey = \"\"", with(func(m map[string]string) { delete(m, "opus") }), ""},
		{"other fields keep the letter", "[agents.codex]\nargs = [\"--approve-for-me\"]", builtin, ""},
		{"a disabled agent gives its letter up", "[agents.fable]\ndisabled = true\n[agents.fast]\nextends = \"claude\"\nkey = \"f\"",
			with(func(m map[string]string) { delete(m, "fable"); m["fast"] = "f" }), ""},
		{"two agents with one letter", "[agents.neon]\nextends = \"antigravity\"\nkey = \"g\"",
			with(func(m map[string]string) { delete(m, "antigravity") }), "antigravity and neon have the same key \"g\""},
		{"a capital", "[agents.neon]\nextends = \"antigravity\"\nkey = \"N\"", builtin, "not one small letter"},
		{"two letters", "[agents.neon]\nextends = \"antigravity\"\nkey = \"ne\"", builtin, "not one small letter"},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := parseConfig(t, c.config)
			keys, problems := cfg.AgentKeys()
			if !maps.Equal(keys, c.want) {
				t.Errorf("keys = %v, want %v", keys, c.want)
			}
			said := strings.Join(problems, "\n")
			if (c.problem == "") != (said == "") || !strings.Contains(said, c.problem) {
				t.Errorf("problems = %q, want %q", said, c.problem)
			}
			if got := strings.Join(cfg.Validate(), "\n"); got != said {
				t.Errorf("Validate = %q, want %q", got, said)
			}
		})
	}
}

func TestAgentAbout(t *testing.T) {
	cfg := parseConfig(t, `
[agents.astra]
extends = "codex"
[agents.neon-astra]
extends = "antigravity"
helpers = { implement = ["astra"], review = ["opus", "codex"] }
[agents.mine]
command = "my-agent-cli"
[agents.wrapped]
extends = "claude"
command = "my-agent-cli"
[agents.codex]
launch_args = ["--model", "large"]
[agents.printer]
extends = "claude"
args = ["-p"]
[agents.fast]
extends = "codex"
launch_args = ["-p", "fast"]
`)
	for name, want := range map[string]string{
		"claude": ownModel, "opus": "claude", "antigravity": ownModel, "codex": "codex", "astra": "codex", "mine": "my-agent-cli",
		"neon-astra": "antigravity, " + ownModel + ", astra implements, opus or codex reviews",
		"wrapped":    "my-agent-cli",
		"printer":    "claude, " + ownModel,
		"fast":       "codex",
	} {
		if got := cfg.AgentAbout(name); got != want {
			t.Errorf("AgentAbout(%s) = %q, want %q", name, got, want)
		}
	}
}
