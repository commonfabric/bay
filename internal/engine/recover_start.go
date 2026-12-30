package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/panes"
	"github.com/commonfabric/bay/internal/running"
)

// Where a start's conversation came from.
const (
	// FromList: the list of what ran in each pane names the conversation.
	FromList = "list"
	// FromRecord: bay's record of the pane names the conversation.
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

// resumeTarget is a conversation to resume, as the list names it. folder
// is the folder it works in, when the list records it.
type resumeTarget struct {
	program, login, id string
	working            bool
	from               string
	folder             string
	// opened is the pane's own record of the conversation, when bay opened
	// the pane on it.
	opened *manifest.Conversation
}

// targetOf returns the conversation that the list names for surface s of
// bay, or nil. A conversation whose file is gone is not resumed, and warn
// says so. Nor is the conversation of a pane that took one over from
// another pane, when the list is from before that: warn says so, and the
// pane resumes its login's newest conversation.
func (e *Engine) targetOf(dock string, bay *manifest.Bay, s *manifest.Surface, warn func(string)) *resumeTarget {
	p := e.RecoverFrom.Find(dock, bay.ID, s.Name)
	if s.Type == manifest.SurfaceTypeShell && bay.StoppedLead != nil && bay.StoppedLead.Surface == s.ID && e.listBefore(bay.StoppedLead.At+1) {
		return nil // the list may name the agent that bay ended since
	}
	if p != nil && p.Agent != nil && e.listBeforeCarry(s) {
		warn(fmt.Sprintf("%s/%s:%s: the list is from before this pane took its conversation over from another pane; it resumes its login's newest conversation", dock, bay.ID, s.Name))
		return nil
	}
	if p != nil && p.Agent != nil && p.Agent.Conversation != "" && programAgents[p.Agent.Program] != "" {
		a := p.Agent
		if _, err := os.Stat(a.File); a.File == "" || err == nil {
			target := &resumeTarget{program: a.Program, login: a.Login, id: a.Conversation, working: a.Working, from: FromList, folder: a.Folder}
			if c := s.Conversation; c != nil && c.ID == a.Conversation {
				target.opened = c
			}
			return target
		}
		warn(fmt.Sprintf("%s/%s:%s: the file of conversation %s is gone (%s); it is not resumed", dock, bay.ID, s.Name, a.Conversation, a.File))
		return nil
	}
	if c := s.Conversation; c != nil && c.ID != "" && programAgents[c.Program] != "" {
		return &resumeTarget{program: c.Program, login: c.Login, id: c.ID, from: FromRecord, opened: c}
	}
	return nil
}

// listBeforeCarry reports whether the list was made before surface s took
// its conversation over from another pane. Such a list names, for the
// surface's name, the agent of the pane that had the name before.
func (e *Engine) listBeforeCarry(s *manifest.Surface) bool {
	return s.CarriedAt != 0 && e.listBefore(s.CarriedAt)
}

// listBefore reports whether the list was made before at, unix seconds, or
// its time cannot be read, or there is no list.
func (e *Engine) listBefore(at int64) bool {
	if e.RecoverFrom == nil {
		return true
	}
	made, err := time.Parse(time.RFC3339, e.RecoverFrom.Made)
	return err != nil || made.Unix() < at
}

// startOf returns what recovery starts in surface s of bay, made as
// pane in the folder cwd, or nil when it starts no agent there: an agent
// pane resumes its conversation, and a shell pane resumes one only when
// the list names one. A pane whose conversation goes on in another pane
// starts nothing, unless the list names another conversation in it. A conversation that works in another folder than
// cwd that exists is resumed there. warn receives what is not resumed.
func (e *Engine) startOf(dock string, bay *manifest.Bay, s *manifest.Surface, pane, cwd string, m *manifest.Manifest, warn func(string)) (*Start, error) {
	return e.startIn(dock, bay, s, pane, cwd, m, false, warn)
}

// startIn is startOf. With startNew, an agent pane starts a new conversation
// and a shell pane starts nothing.
func (e *Engine) startIn(dock string, bay *manifest.Bay, s *manifest.Surface, pane, cwd string, m *manifest.Manifest, startNew bool, warn func(string)) (*Start, error) {
	if s.Type != manifest.SurfaceTypeAgent && s.Type != manifest.SurfaceTypeShell {
		return nil, nil
	}
	// A conversation that goes on in another pane is not started again.
	running := ""
	if p := e.RecoverFrom.Find(dock, bay.ID, s.Name); p != nil && p.Agent != nil {
		running = p.Agent.Conversation
	}
	if bay.CarriedOnFrom(s, running) {
		return nil, nil
	}
	var target *resumeTarget
	if !startNew {
		target = e.targetOf(dock, bay, s, warn)
	}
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
	cmd, err := e.agentLine(dock, agentName, account, cwd, target, startNew, m)
	if err != nil {
		return nil, err
	}
	if start.Program == "" {
		if info, ok := e.Config.ResolveAgent(agentName); ok {
			start.Program = filepath.Base(info.Command)
		}
	}
	if target != nil && target.folder != "" && filepath.Clean(target.folder) != filepath.Clean(cwd) {
		if info, err := os.Stat(target.folder); err == nil && info.IsDir() {
			cmd = "cd " + shellQuoteAlways(target.folder) + " && " + cmd
		}
	}
	start.Command = cmd
	return start, nil
}

// agentLine returns the command line that starts agentName in dock under
// account, in the folder cwd: resuming target, under target's login, or,
// when target is nil, with the agent's resume_args, or with startNew as a new
// conversation.
func (e *Engine) agentLine(dock, agentName, account, cwd string, target *resumeTarget, startNew bool, m *manifest.Manifest) (string, error) {
	agentArgs, launchArgs := e.resolvedAgentArgs(dock, agentName, m)
	login := e.loginArgs(agentName, account, cwd)
	if target != nil && target.login != "" {
		// A resumed conversation shares the memories of the login and
		// the folder it ran in, when that login is one of the config's
		// accounts.
		folder := cwd
		if target.folder != "" {
			folder = target.folder
		}
		login = nil
		if name, ok := e.accountOfFolder(target.program, target.login); ok && folder != "" {
			login = e.folderLoginArgs(agentName, target.login, name, folder)
		}
	}
	agentArgs = append(slices.Clip(agentArgs), login...)
	var cmd string
	var err error
	if target != nil && target.opened != nil {
		agentArgs = append(agentArgs, conversationArgs(target.opened, cwd)...)
	}
	if target == nil {
		cmd, err = e.buildAgentCommand(agentName, agentArgs, launchArgs, "", !startNew)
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
	return e.agentLine("", agentName, "", "", &resumeTarget{program: a.Program, login: a.Login, id: a.Conversation, folder: a.Folder}, false, m)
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

// SendStart types start's command into its pane, when a shell runs in the
// pane's foreground, and removes the pane's panes.PendingStartMarker. It types
// nothing into a pane where another program runs, such as an agent
// someone started there, and returns an error that says so.
func (e *Engine) SendStart(start Start) error {
	command, err := e.Panes.ProgramOf(start.Pane)
	if err != nil {
		return err
	}
	if !isShell(command) {
		_ = e.Panes.SetMarker(panes.OnPane(start.Pane), panes.PendingStartMarker, "")
		return fmt.Errorf("%s runs in the pane; its command was not typed", command)
	}
	if err := e.Panes.Type(start.Pane, start.Command); err != nil {
		return err
	}
	_ = e.Panes.SetMarker(panes.OnPane(start.Pane), panes.PendingStartMarker, "")
	return nil
}

// shells are the names of the shells a pane can wait at.
var shells = map[string]bool{"sh": true, "bash": true, "zsh": true, "fish": true, "dash": true, "ksh": true, "tcsh": true, "csh": true, "nu": true, "elvish": true, "xonsh": true}

// isShell reports whether command, the name of a pane's foreground
// program, is a shell: one of shells, or the user's $SHELL. A login
// shell's leading "-" is ignored.
func isShell(command string) bool {
	name := filepath.Base(strings.TrimPrefix(command, "-"))
	if shells[name] {
		return true
	}
	user := os.Getenv("SHELL")
	return user != "" && name == filepath.Base(user)
}

// collectStart starts start, or, when e.DeferStarts is set, marks its pane
// with panes.PendingStartMarker and adds it to outcome.starts.
func (e *Engine) collectStart(start Start, outcome *recoverOutcome) error {
	if !e.DeferStarts {
		return e.SendStart(start)
	}
	_ = e.Panes.SetMarker(panes.OnPane(start.Pane), panes.PendingStartMarker, "1")
	outcome.starts = append(outcome.starts, start)
	return nil
}

// resumePending collects the starts of the panes of dock's bays that an
// earlier recovery made and marked with panes.PendingStartMarker, and stopped
// before it started their agents.
func (e *Engine) resumePending(dock *manifest.Dock, m *manifest.Manifest, outcome *recoverOutcome) {
	collected := map[string]bool{}
	for _, s := range outcome.starts {
		collected[s.Pane] = true
	}
	for i := range dock.Bays {
		bay := &dock.Bays[i]
		cwd, ok := recoverBayCWD(dock, bay)
		if !ok {
			continue
		}
		for j := range bay.Surfaces {
			s := &bay.Surfaces[j]
			if s.Tmux == nil || s.Tmux.PaneID == "" || collected[s.Tmux.PaneID] {
				continue
			}
			if mark, err := e.Panes.Marker(panes.OnPane(s.Tmux.PaneID), panes.PendingStartMarker); err != nil || mark != "1" {
				continue
			}
			start, err := e.startOf(dock.Name, bay, s, s.Tmux.PaneID, cwd, m, outcome.warn)
			if err == nil && start == nil {
				_ = e.Panes.SetMarker(panes.OnPane(s.Tmux.PaneID), panes.PendingStartMarker, "")
				continue
			}
			if err == nil {
				err = e.collectStart(*start, outcome)
			}
			if err != nil {
				outcome.errs = append(outcome.errs, fmt.Sprintf("bay %s surface %s: %v", bay.ID, s.Name, err))
			}
		}
	}
}
