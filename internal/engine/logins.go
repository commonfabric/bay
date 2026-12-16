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

// chooseAgentAndAccount picks the agent and login to start when no
// --account was given. When explicitAgent is false and every login of
// agentName's program is at or above quota.FullAt, it checks the
// configured fallback_agents in order and uses the first one with a login
// below quota.FullAt (skipping any that cannot take a prompt when
// needPrompt is true). Otherwise it stays on agentName and chooses among
// that program's logins when it has two or more.
func (e *Engine) chooseAgentAndAccount(dockName, agentName string, explicitAgent, needPrompt bool) (string, string) {
	if e.Logins == nil || agentName == "" {
		return agentName, ""
	}
	program := e.Config.AgentProgram(agentName)
	cands := LoginCandidates(e.Config, program)
	var fallbacks []string
	if !explicitAgent {
		for _, fb := range e.Config.ResolvedFallbackAgents(dockName, agentName) {
			if needPrompt && !e.takesPrompt(fb) {
				continue
			}
			fallbacks = append(fallbacks, fb)
		}
	}
	if len(cands) == 0 {
		if fbAgent, fbAccount, ok := e.chooseFallback(program, fallbacks, nil); ok {
			return fbAgent, fbAccount
		}
		return agentName, ""
	}
	if len(cands) < 2 && len(fallbacks) == 0 {
		return agentName, cands[0].Account
	}
	ch, ok := e.Logins.Choose(context.Background(), cands)
	if !ok {
		return agentName, ""
	}
	now := time.Now()
	if len(fallbacks) > 0 && ch.Reading.UsedAt(now) >= quota.FullAt {
		if fbAgent, fbAccount, switched := e.chooseFallback(program, fallbacks, &ch); switched {
			return fbAgent, fbAccount
		}
	}
	if len(cands) > 1 {
		fmt.Fprintf(e.stderr(), "bay: starting the agent under %s (%s)\n",
			describeLogin(ch.Account), describeReading(ch.Reading, now))
	}
	return agentName, ch.Account
}

func (e *Engine) chooseFallback(primaryProgram string, fallbacks []string, primaryChoice *quota.Choice) (string, string, bool) {
	now := time.Now()
	seen := map[string]bool{primaryProgram: true}
	for _, fb := range fallbacks {
		p := e.Config.AgentProgram(fb)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		cands := LoginCandidates(e.Config, p)
		if len(cands) == 0 {
			continue
		}
		ch, ok := e.Logins.Choose(context.Background(), cands)
		if !ok || ch.Reading.UsedAt(now) >= quota.FullAt {
			continue
		}
		if primaryChoice != nil {
			fmt.Fprintf(e.stderr(), "bay: all %s logins are at %.0f%%+ weekly quota; starting %s under %s (%s)\n",
				primaryProgram, quota.FullAt, fb, describeLogin(ch.Account), describeReading(ch.Reading, now))
		} else {
			fmt.Fprintf(e.stderr(), "bay: no %s logins found; starting %s under %s (%s)\n",
				primaryProgram, fb, describeLogin(ch.Account), describeReading(ch.Reading, now))
		}
		return fb, ch.Account, true
	}
	return "", "", false
}

func describeLogin(account string) string {
	if account == "" {
		return "the default login"
	}
	return "login " + account
}

func describeReading(r quota.Reading, now time.Time) string {
	reset := r.NextReset(now)
	if reset.IsZero() {
		return fmt.Sprintf("%.0f%% of its quota used", r.UsedAt(now))
	}
	return fmt.Sprintf("%.0f%% of its weekly quota used, resets %s",
		r.UsedAt(now), reset.Local().Format("Mon Jan 2 15:04"))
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
		cands = append(cands, quota.Candidate{Program: program, Account: name, Login: dir})
	}
	if !hasDefault && def != "" {
		if info, err := os.Stat(def); err == nil && info.IsDir() {
			cands = append([]quota.Candidate{{Program: program, Login: def}}, cands...)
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
