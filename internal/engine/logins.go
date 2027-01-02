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
// --account was given. When explicitAgent is false and the readings show no
// login of agentName's program below quota.FullAt, it checks
// the configured fallback_agents in order and uses the first one with a
// login below quota.FullAt (skipping any that cannot take a prompt when
// needPrompt is true). Otherwise it stays on agentName, choosing among
// that program's logins when it has two or more, and returning "" when
// the program has fewer than two logins so the agent keeps whatever the
// tmux server's environment has.
func (e *Engine) chooseAgentAndAccount(dockName, agentName string, explicitAgent, needPrompt bool) (string, string) {
	if e.Logins == nil || agentName == "" {
		return agentName, ""
	}
	program := e.Config.AgentProgram(agentName)
	cands := LoginCandidates(e.Config, program)
	if len(cands) == 0 {
		return agentName, ""
	}
	var fallbacks []quota.FallbackAgent
	if !explicitAgent {
		fallbacks = e.FallbackAgents(dockName, agentName, needPrompt)
	}
	if len(cands) < 2 && len(fallbacks) == 0 {
		return agentName, ""
	}
	ch, ok := e.Logins.Choose(context.Background(), cands)
	if !ok {
		return agentName, ""
	}
	now := time.Now()
	if len(fallbacks) > 0 && !ch.Reading.HasRoom(now) {
		if fbAgent, fbAccount, switched := e.chooseFallback(program, fallbacks); switched {
			return fbAgent, fbAccount
		}
	}
	if len(cands) < 2 {
		return agentName, ""
	}
	fmt.Fprintf(e.stderr(), "bay: starting the agent under %s (%s)\n",
		describeLogin(ch.Account), describeReading(ch.Reading, now))
	return agentName, ch.Account
}

// FallbackAgents lists, in order, the agents that the work of agentName in
// dockName may go to when every login of its program is full. They are the
// dock's fallback_agents, or the top-level ones when the dock sets none, one
// for each program other than agentName's. needPrompt leaves out those that
// take no first instruction.
func (e *Engine) FallbackAgents(dockName, agentName string, needPrompt bool) []quota.FallbackAgent {
	var out []quota.FallbackAgent
	seen := map[string]bool{}
	for _, name := range e.Config.ResolvedFallbackAgents(dockName, agentName) {
		program := e.Config.AgentProgram(name)
		if seen[program] || (needPrompt && !e.TakesPrompt(name)) {
			continue
		}
		seen[program] = true
		out = append(out, quota.FallbackAgent{Agent: name, Program: program})
	}
	return out
}

func (e *Engine) chooseFallback(primaryProgram string, fallbacks []quota.FallbackAgent) (string, string, bool) {
	now := time.Now()
	for _, fb := range fallbacks {
		cands := LoginCandidates(e.Config, fb.Program)
		if len(cands) == 0 {
			continue
		}
		ch, ok := e.Logins.Choose(context.Background(), cands)
		if !ok || !ch.Reading.HasRoom(now) {
			continue
		}
		account := ch.Account
		fmt.Fprintf(e.stderr(), "bay: no %s login is known to be below %.0f%% of its quota; starting %s under %s (%s)\n",
			primaryProgram, quota.FullAt, fb.Agent, describeLogin(account), describeReading(ch.Reading, now))
		return fb.Agent, account, true
	}
	return "", "", false
}

// HasLoginWithRoom reports whether a login of program is known to be below
// quota.FullAt.
func (e *Engine) HasLoginWithRoom(program string) bool {
	cands := LoginCandidates(e.Config, program)
	if e.Logins == nil || len(cands) == 0 {
		return false
	}
	ch, ok := e.Logins.Choose(context.Background(), cands)
	return ok && ch.Reading.HasRoom(time.Now())
}

func describeLogin(account string) string {
	if account == "" {
		return "the default login"
	}
	return "login " + account
}

func describeReading(r quota.Reading, now time.Time) string {
	if !r.Known(now) {
		return "its use is not known"
	}
	if r.Stop != nil {
		return r.Stop.Reason
	}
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
