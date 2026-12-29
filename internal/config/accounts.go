package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// AccountConfig is one login of an agent program: the folder the program
// keeps that login's credentials and settings in.
type AccountConfig struct {
	// Program is the agent program the login is for: "claude" or "codex".
	Program string `toml:"program"`
	// ConfigDir is the login's folder, such as "~/.claude2": an absolute
	// path, or one that starts with ~/, which is expanded.
	ConfigDir string `toml:"config_dir"`
}

// DefaultAccount names the login in a program's own default folder, unless
// the config has an account of that name.
const DefaultAccount = "default"

// accountPrograms lists, for each program that has logins, the variable
// that names a login's folder and the folder the program uses when the
// variable is unset.
var accountPrograms = map[string]struct{ envVar, defaultDir string }{
	"claude": {"CLAUDE_CONFIG_DIR", "~/.claude"},
	"codex":  {"CODEX_HOME", "~/.codex"},
}

// KnownQuotaPrograms lists the agent programs whose quota bay can read,
// in display order.
var KnownQuotaPrograms = []string{"claude", "codex", "antigravity"}

// programDefaultFolders holds the default folder for every program whose
// quota bay reads, including single-login programs that do not support
// multiple config folders in [accounts].
var programDefaultFolders = map[string]string{
	"claude":      "~/.claude",
	"codex":       "~/.codex",
	"antigravity": "~/.gemini/antigravity-cli",
}

// ProgramFolder is the login folder that program uses when it is started
// with the variables that getenv reads.
func ProgramFolder(program string, getenv func(string) string) string {
	if own, ok := accountPrograms[program]; ok {
		if dir := getenv(own.envVar); dir != "" {
			return filepath.Clean(ExpandPath(dir))
		}
	}
	return ProgramDefaultFolder(program)
}

// AgentProgram is the program an agent runs, as accounts and quota name
// it: "claude", "codex", "antigravity" (for agy), or the base name of its
// command. It is empty for an agent that is not known or configured.
func (c *Config) AgentProgram(agentName string) string {
	info, ok := c.ResolveAgent(agentName)
	if !ok || info.Command == "" {
		return ""
	}
	base := filepath.Base(info.Command)
	if base == "agy" {
		return "antigravity"
	}
	return base
}

// AccountEnv returns the variable that starts the agent agentName under
// the account accountName, and its value. The value is empty when the
// account's folder is the program's own default, and the variable is then
// to be left unset: Claude started with CLAUDE_CONFIG_DIR set to ~/.claude
// does not find the login kept there. It is an error when the account is
// not configured, is for another program than the agent runs, or its
// folder does not exist. DefaultAccount needs no configuration.
func (c *Config) AccountEnv(accountName, agentName string) (key, value string, err error) {
	program := c.AgentProgram(agentName)
	account, ok := c.Accounts[accountName]
	if own, known := accountPrograms[program]; !ok && known && accountName == DefaultAccount {
		account, ok = AccountConfig{Program: program, ConfigDir: own.defaultDir}, true
	}
	if !ok {
		return "", "", fmt.Errorf("account %q is not configured; add [accounts.%s] to the config", accountName, accountName)
	}
	if program != account.Program {
		return "", "", fmt.Errorf("account %q is a %s login, and agent %q runs %q", accountName, account.Program, agentName, program)
	}
	p := accountPrograms[account.Program]
	dir := filepath.Clean(ExpandPath(account.ConfigDir))
	if !filepath.IsAbs(dir) {
		return "", "", fmt.Errorf("account %q: config_dir %q is not an absolute path or one that starts with ~/", accountName, account.ConfigDir)
	}
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return "", "", fmt.Errorf("account %q: its folder %s does not exist", accountName, dir)
	}
	if dir == filepath.Clean(ExpandPath(p.defaultDir)) {
		return p.envVar, "", nil
	}
	return p.envVar, dir, nil
}

// validateAccounts checks each account's program and folder setting.
func (c *Config) validateAccounts() []string {
	names := make([]string, 0, len(c.Accounts))
	for name := range c.Accounts {
		names = append(names, name)
	}
	sort.Strings(names)
	var errs []string
	for _, name := range names {
		a := c.Accounts[name]
		if _, ok := accountPrograms[a.Program]; !ok {
			errs = append(errs, fmt.Sprintf("account %q has program %q; it must be claude or codex", name, a.Program))
		}
		switch {
		case a.ConfigDir == "":
			errs = append(errs, fmt.Sprintf("account %q has no config_dir", name))
		case !filepath.IsAbs(ExpandPath(a.ConfigDir)):
			errs = append(errs, fmt.Sprintf("account %q has config_dir %q; give an absolute path, or one that starts with ~/", name, a.ConfigDir))
		}
	}
	return errs
}

// AccountFolder is the folder of account accountName, expanded and
// cleaned, and its program.
func (c *Config) AccountFolder(accountName string) (program, dir string, ok bool) {
	a, ok := c.Accounts[accountName]
	if !ok {
		return "", "", false
	}
	return a.Program, filepath.Clean(ExpandPath(a.ConfigDir)), true
}

// AccountLogin is AccountFolder for an account that an agent of the given
// program starts under, which can be DefaultAccount.
func (c *Config) AccountLogin(accountName, agentProgram string) (program, dir string, ok bool) {
	if name, free := c.DefaultAccountName(agentProgram); free && name != "" && accountName == name {
		return agentProgram, ProgramDefaultFolder(agentProgram), true
	}
	return c.AccountFolder(accountName)
}

// DefaultAccountName is the name that --account takes for the login in
// program's own default folder. It is "" for a program with only that login.
// ok is false when the config gives the name to another login.
func (c *Config) DefaultAccountName(program string) (name string, ok bool) {
	if _, known := accountPrograms[program]; !known {
		return "", true
	}
	if _, taken := c.Accounts[DefaultAccount]; taken {
		return "", false
	}
	return DefaultAccount, true
}

// ProgramDefaultFolder is the folder program keeps its login in when its
// login variable is unset, expanded, or "" for a program with no known
// folder.
func ProgramDefaultFolder(program string) string {
	dir, ok := programDefaultFolders[program]
	if !ok {
		return ""
	}
	return filepath.Clean(ExpandPath(dir))
}
