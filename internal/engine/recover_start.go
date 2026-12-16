package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/running"
)

// Where a start's conversation came from.
const (
	// FromList: the list of what ran in each pane names the conversation.
	FromList = "list"
	// FromRecord: the conversation last reported for the pane in bay's
	// record.
	FromRecord = "record"
	// FromLatest: no conversation is known; the agent's resume_args resume
	// its latest conversation in the folder.
	FromLatest = "latest"
)

// Start is an agent that recovery starts in a pane it made.
type Start struct {
	Dock    string
	Bay     string // the bay's ID
	Item    string // the bay's docket item
	Surface string
	Pane    string // the tmux pane ID
	// Shell reports that the pane is a shell pane: the command is typed at
	// its prompt, and the pane returns to the shell when the agent ends.
	Shell        bool
	Program      string
	Login        string
	Conversation string
	// Working reports that the conversation was working on a turn when
	// the list was made.
	Working bool
	From    string // FromList, FromRecord or FromLatest
	Command string // what is typed into the pane
}

// programAgents names, for each program the list knows, the agent that
// starts it when a pane names none.
var programAgents = map[string]string{
	running.Claude:      "claude",
	running.Codex:       "codex",
	running.Antigravity: "antigravity",
}

// resumeTarget is a conversation to resume, as the list or the record
// names it.
type resumeTarget struct {
	program, login, id string
	working            bool
	from               string
}

// targetOf returns the conversation to resume in surface s of bay: the
// list's, else, for an agent pane, the one the record has, else nil.
func (e *Engine) targetOf(dock string, bay *manifest.Bay, s *manifest.Surface) *resumeTarget {
	if p := e.RecoverFrom.Find(dock, bay.ID, s.Name); p != nil && p.Agent != nil && p.Agent.Conversation != "" && programAgents[p.Agent.Program] != "" {
		return &resumeTarget{p.Agent.Program, p.Agent.Login, p.Agent.Conversation, p.Agent.Working, FromList}
	}
	if s.Type == manifest.SurfaceTypeAgent && s.Session != nil && s.Session.ID != "" && programAgents[s.Session.Program] != "" {
		return &resumeTarget{s.Session.Program, s.Session.Login, s.Session.ID, false, FromRecord}
	}
	return nil
}

// startOf returns what recovery starts in surface s of bay, made as
// pane, or nil when it starts no agent there: an agent pane resumes its
// conversation, and a shell pane resumes one only when the list names
// one.
func (e *Engine) startOf(dock string, bay *manifest.Bay, s *manifest.Surface, pane string, m *manifest.Manifest) (*Start, error) {
	if s.Type != manifest.SurfaceTypeAgent && s.Type != manifest.SurfaceTypeShell {
		return nil, nil
	}
	target := e.targetOf(dock, bay, s)
	if s.Type == manifest.SurfaceTypeShell && target == nil {
		return nil, nil
	}
	start := &Start{Dock: dock, Bay: bay.ID, Item: bay.Item, Surface: s.Name, Pane: pane, Shell: s.Type == manifest.SurfaceTypeShell, From: FromLatest}

	agentName, account := "", s.Account
	if s.Agent != nil {
		agentName = *s.Agent
	}
	if target != nil {
		start.Program, start.Login, start.Conversation, start.Working, start.From = target.program, target.login, target.id, target.working, target.from
		// Another program than the pane's agent ran in the pane: it starts
		// as its own agent, and the pane's account is not for it.
		if info, ok := e.Config.ResolveAgent(agentName); !ok || filepath.Base(info.Command) != target.program {
			agentName, account = programAgents[target.program], ""
		}
	}
	if agentName == "" {
		return nil, errors.New("missing agent configuration")
	}
	cmd, err := e.agentLine(dock, agentName, account, target, m)
	if err != nil {
		return nil, err
	}
	if start.Program == "" {
		if info, ok := e.Config.ResolveAgent(agentName); ok {
			start.Program = filepath.Base(info.Command)
		}
	}
	start.Command = cmd
	return start, nil
}

// agentLine returns the command line that starts agentName in dock under
// account: resuming target, under target's login, or, when target is nil,
// with the agent's resume_args.
func (e *Engine) agentLine(dock, agentName, account string, target *resumeTarget, m *manifest.Manifest) (string, error) {
	agentArgs, launchArgs := e.resolvedAgentArgs(dock, agentName, m)
	var cmd string
	var err error
	if target == nil {
		cmd, err = e.buildAgentCommand(agentName, agentArgs, launchArgs, "", true)
	} else {
		cmd, err = e.buildResumeCommand(agentName, agentArgs, running.ResumeArgs(target.program, target.id))
	}
	if err != nil {
		return "", err
	}
	env, err := e.launchEnv(agentName, account)
	if err != nil {
		return "", err
	}
	if target != nil {
		env = withLogin(env, target.program, target.login)
	}
	return envPrefix(env) + cmd, nil
}

// ResumeCommand returns the command line that resumes a's conversation
// under its login, with the arguments of the agent that starts its
// program. It is for an agent that ran outside bay's panes, such as
// docket's desk.
func (e *Engine) ResumeCommand(a *running.Agent) (string, error) {
	agentName := programAgents[a.Program]
	if agentName == "" || a.Conversation == "" {
		return "", fmt.Errorf("no conversation of %s to resume", a.Program)
	}
	m, err := e.LoadManifest()
	if err != nil {
		return "", err
	}
	return e.agentLine("", agentName, "", &resumeTarget{program: a.Program, login: a.Login, id: a.Conversation}, m)
}

// withLogin sets in env the variable that names program's login folder to
// login. The program's standard folder is set by removing the variable.
// An empty login leaves env as it is.
func withLogin(env launchEnvironment, program, login string) launchEnvironment {
	home, _ := os.UserHomeDir()
	key, standard := running.LoginVar(program, home)
	if key == "" || login == "" {
		return env
	}
	set := slices.DeleteFunc(slices.Clone(env.set), func(kv string) bool { return strings.HasPrefix(kv, key+"=") })
	unset := slices.DeleteFunc(slices.Clone(env.unset), func(k string) bool { return k == key })
	if filepath.Clean(login) == standard {
		unset = append(unset, key)
	} else {
		set = append(set, key+"="+login)
		slices.Sort(set)
	}
	return launchEnvironment{set: set, unset: unset}
}

// SendStart types start's command into its pane.
func (e *Engine) SendStart(start Start) error {
	return e.Tmux.SendKeys(start.Pane, start.Command)
}
