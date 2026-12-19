package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/quota"
)

// chooseAccount returns the account an agent agentName started with no
// account is to start under, chosen by e.Logins from the logins of the
// agent's program: the config's accounts for that program, and the
// program's default login when no account names its folder. It returns ""
// for the default login, and when there is no chooser, the program has
// fewer than two logins, or no login has a usage reading.
func (e *Engine) chooseAccount(agentName string) string {
	if e.Logins == nil || agentName == "" {
		return ""
	}
	program := e.Config.AgentProgram(agentName)
	if program != "claude" {
		return ""
	}
	cands := LoginCandidates(e.Config, program)
	if len(cands) < 2 {
		return ""
	}
	ch, ok := e.Logins.Choose(context.Background(), cands)
	if !ok {
		return ""
	}
	name := ch.Account
	if name == "" {
		name = "the default login"
	} else {
		name = "login " + name
	}
	fmt.Fprintf(e.stderr(), "bay: starting the agent under %s (%.0f%% of its weekly quota used, resets %s)\n",
		name, ch.Reading.UsedAt(time.Now()), ch.Reading.NextReset(time.Now()).Local().Format("Mon Jan 2 15:04"))
	return ch.Account
}

// LoginCandidates lists the logins of program, by account name, with the
// program's default login, as account "", when no account names its
// folder. A login whose folder does not exist is left out.
func LoginCandidates(cfg *config.Config, program string) []quota.Candidate {
	def := config.ProgramDefaultFolder(program)
	var cands []quota.Candidate
	hasDefault := false
	names := make([]string, 0, len(cfg.Accounts))
	for name := range cfg.Accounts {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		p, dir, _ := cfg.AccountFolder(name)
		if p != program {
			continue
		}
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			continue
		}
		if dir == def {
			hasDefault = true
		}
		cands = append(cands, quota.Candidate{Account: name, Login: dir})
	}
	if !hasDefault && def != "" {
		if info, err := os.Stat(def); err == nil && info.IsDir() {
			cands = append([]quota.Candidate{{Login: def}}, cands...)
		}
	}
	return cands
}

// loginArgs returns the arguments that ready the login an agent starts
// under: a Claude agent under a login other than the default one is told
// to keep its memories for the project of cwd in the default login's
// folder, so that every login shares them. A failure is a warning; the
// agent starts all the same, with its login's own memories.
func (e *Engine) loginArgs(agentName, account, cwd string) []string {
	if account == "" {
		return nil
	}
	program, dir, ok := e.Config.AccountFolder(account)
	if !ok || program != "claude" {
		return nil
	}
	return e.folderLoginArgs(agentName, dir, account, cwd)
}

// accountOfFolder returns the name of the config's account of program
// whose login is kept in dir.
func (e *Engine) accountOfFolder(program, dir string) (string, bool) {
	dir = filepath.Clean(dir)
	names := make([]string, 0, len(e.Config.Accounts))
	for name := range e.Config.Accounts {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if p, d, ok := e.Config.AccountFolder(name); ok && p == program && d == dir {
			return name, true
		}
	}
	return "", false
}

// folderLoginArgs is loginArgs for the Claude login kept in dir, named
// name in a warning. The standard login gets none.
func (e *Engine) folderLoginArgs(agentName, dir, name, cwd string) []string {
	main := config.ProgramDefaultFolder("claude")
	if e.SharedMemory == nil || dir == "" || e.Config.AgentProgram(agentName) != "claude" || filepath.Clean(dir) == main {
		return nil
	}
	mem, err := e.SharedMemory(dir, main, cwd)
	if err != nil {
		fmt.Fprintf(e.stderr(), "bay: warning: login %s does not share memories: %v\n", name, err)
		return nil
	}
	if mem == "" {
		return nil
	}
	settings, _ := json.Marshal(map[string]string{"autoMemoryDirectory": mem})
	return []string{"--settings", string(settings)}
}

// stderr is where warnings and notes go.
func (e *Engine) stderr() io.Writer {
	if e.Stderr != nil {
		return e.Stderr
	}
	return os.Stderr
}
