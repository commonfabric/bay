package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAccountEnv(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, d := range []string{".claude", ".claude2", ".codex"} {
		if err := os.Mkdir(filepath.Join(home, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	c := &Config{
		Agents: map[string]AgentConfig{"opus": {Extends: "claude", LaunchArgs: []string{"--model", "opus"}}},
		Accounts: map[string]AccountConfig{
			"main":   {Program: "claude", ConfigDir: "~/.claude/"},
			"second": {Program: "claude", ConfigDir: "~/.claude2"},
			"cx":     {Program: "codex", ConfigDir: "~/.codex"},
			"gone":   {Program: "claude", ConfigDir: "~/.claude3"},
			"rel":    {Program: "claude", ConfigDir: ".claude2"},
		},
	}
	for _, tc := range []struct {
		account, agent, key, value, err string
	}{
		{"second", "claude", "CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude2"), ""},
		{"second", "opus", "CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude2"), ""},
		// The program's own folder sets no value: the variable stays unset.
		{"main", "claude", "CLAUDE_CONFIG_DIR", "", ""},
		{"cx", "codex", "CODEX_HOME", "", ""},
		{"nope", "claude", "", "", `account "nope" is not configured`},
		{"cx", "claude", "", "", `account "cx" is a codex login, and agent "claude" runs "claude"`},
		{"gone", "claude", "", "", "does not exist"},
		// A relative folder would be read from wherever bay runs, and the
		// agent starts in the worktree.
		{"rel", "claude", "", "", `config_dir ".claude2" is not an absolute path`},
	} {
		key, value, err := c.AccountEnv(tc.account, tc.agent)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%s/%s: err = %v, want %q", tc.account, tc.agent, err, tc.err)
			}
			continue
		}
		if err != nil || key != tc.key || value != tc.value {
			t.Errorf("%s/%s: %q=%q, %v; want %q=%q", tc.account, tc.agent, key, value, err, tc.key, tc.value)
		}
	}
}

func TestValidateAccounts(t *testing.T) {
	c := &Config{Accounts: map[string]AccountConfig{
		"ok":    {Program: "codex", ConfigDir: "~/.codex2"},
		"bad":   {Program: "gemini", ConfigDir: "~/.gemini"},
		"empty": {Program: "claude"},
		"rel":   {Program: "claude", ConfigDir: ".claude2"},
	}}
	got := strings.Join(c.Validate(), "\n")
	for _, want := range []string{`account "bad" has program "gemini"`, `account "empty" has no config_dir`, `account "rel" has config_dir ".claude2"`} {
		if !strings.Contains(got, want) {
			t.Errorf("Validate() = %q, want %q", got, want)
		}
	}
	if strings.Contains(got, `"ok"`) {
		t.Errorf("Validate() = %q, flags a valid account", got)
	}
}

func TestLoad_Accounts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte("[accounts.second]\nprogram = \"claude\"\nconfig_dir = \"~/.claude2\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Accounts["second"]; got != (AccountConfig{Program: "claude", ConfigDir: "~/.claude2"}) {
		t.Errorf("Accounts[second] = %+v", got)
	}
}

func TestFallbackAgents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	raw := `
default_agent = "opus"
fallback_agents = ["codex", "antigravity"]

[docks.disabled]
fallback_agents = []
`
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if errs := c.Validate(); len(errs) != 0 {
		t.Fatalf("Validate() = %v", errs)
	}
	if got := c.AgentProgram("antigravity"); got != "antigravity" {
		t.Errorf("AgentProgram(antigravity) = %q, want antigravity", got)
	}
	if got := ProgramDefaultFolder("antigravity"); !strings.HasSuffix(got, "/.gemini/antigravity-cli") {
		t.Errorf("ProgramDefaultFolder(antigravity) = %q", got)
	}
	got := c.ResolvedFallbackAgents("labs", "opus")
	if strings.Join(got, ",") != "codex,antigravity" {
		t.Errorf("ResolvedFallbackAgents(labs) = %v, want [codex antigravity]", got)
	}
	if disabled := c.ResolvedFallbackAgents("disabled", "opus"); len(disabled) != 0 {
		t.Errorf("ResolvedFallbackAgents(disabled) = %v, want empty", disabled)
	}
	// Omitting fallback_agents disables fallback (opt-in only).
	c.FallbackAgents = nil
	if unset := c.ResolvedFallbackAgents("labs", "opus"); len(unset) != 0 {
		t.Errorf("ResolvedFallbackAgents(unset) = %v, want empty", unset)
	}

	c.FallbackAgents = []string{"nonexistent"}
	if errs := strings.Join(c.Validate(), "\n"); !strings.Contains(errs, `fallback_agents entry "nonexistent"`) {
		t.Errorf("Validate() = %q, want unknown fallback agent error", errs)
	}
}

// DefaultAccount names a program's own login, unless the config has an
// account of that name.
func TestDefaultAccount(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	c := &Config{Accounts: map[string]AccountConfig{}}
	if _, _, err := c.AccountEnv(DefaultAccount, "claude"); err == nil {
		t.Error("the login's folder does not exist: no error")
	}
	other := filepath.Join(home, "other")
	for _, dir := range []string{filepath.Join(home, ".claude"), other} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if key, value, err := c.AccountEnv(DefaultAccount, "claude"); err != nil || key != "CLAUDE_CONFIG_DIR" || value != "" {
		t.Errorf("AccountEnv(default) = %q, %q, %v; want the variable unset", key, value, err)
	}
	if program, dir, ok := c.AccountLogin(DefaultAccount, "claude"); !ok || program != "claude" || dir != filepath.Join(home, ".claude") {
		t.Errorf("AccountLogin(default) = %q, %q, %v", program, dir, ok)
	}
	if name, ok := c.DefaultAccountName("antigravity"); name != "" || !ok {
		t.Errorf("a program with one login: name %q, %v", name, ok)
	}
	c.Accounts[DefaultAccount] = AccountConfig{Program: "claude", ConfigDir: other}
	if _, value, err := c.AccountEnv(DefaultAccount, "claude"); err != nil || value != other {
		t.Errorf("configured account default = %q, %v; want %s", value, err, other)
	}
	if _, dir, _ := c.AccountLogin(DefaultAccount, "claude"); dir != other {
		t.Errorf("configured account default is in %q, want %s", dir, other)
	}
	if _, ok := c.DefaultAccountName("claude"); ok {
		t.Error("the name is free, though the config uses it")
	}
}
