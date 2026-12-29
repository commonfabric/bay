package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/quota"
)

// WithHelpers adds to an agent's first instruction how it directs the
// helpers that the config gives it. A prompt for an agent with none, and an
// empty prompt, are returned as they are.
func (e *Engine) WithHelpers(prompt, agentName string) string {
	roles := e.Config.HelperRoles(agentName)
	if prompt == "" || len(roles) == 0 {
		return prompt
	}
	var b strings.Builder
	b.WriteString(prompt)
	b.WriteString(" You direct helper models in this work. A helper works in a round: write a brief to a file and run the command for its role, " +
		"which prints a round number such as r12. Then run `bay agent wait <number> --print`, in the background when it can outlast a tool call. " +
		"Run bay commands outside any sandbox of your own, because a round started inside one inherits its limits. " +
		"The helper sees only the brief and the committed files, so say in the brief what to do, where, what done means and which checks to run.")
	for _, role := range roles {
		names := strings.Join(e.Config.Helpers(agentName, role), ", else ")
		fmt.Fprintf(&b, " To %s (%s): `bay agent --headless --role %s --brief <file>`.", role, names, role)
		if role == "implement" {
			b.WriteString(" Give this helper every change larger than a merge conflict, a comment or a fix of a few lines. " +
				"It starts from your last commit in a clone of its own, without network access, and its commits come back as the branch implement/<number>. " +
				"Read the diff and run the checks yourself before you merge that branch. " +
				"To correct the work, write what is wrong to a file and run `bay agent --headless --continue <number> --brief <file>`: the same helper goes on, with its memory of that round, in a new round with its own number and branch, which holds the earlier round's commits too. " +
				"The work is not done until its rounds are cleaned up: once a round's branch is merged, run `bay agent remove-clone <number>` and `git branch -d implement/<number>`. " +
				"Do the same for a round whose work you do not use. When either command refuses, do not force it: say in the item's State what is left and why.")
		}
	}
	b.WriteString(" When bay says that no helper can take the round, do what you can without one, and then hold the item until the reset that bay names, if it names one.")
	return b.String()
}

// LeadOf returns the agent whose helpers and fallbacks the pane has: the
// one whose place its agent took, or else its agent. It is "" for a pane
// that runs no agent.
func LeadOf(s *manifest.Surface) string {
	if s.Agent == nil {
		return ""
	}
	return cmp.Or(s.Lead, *s.Agent)
}

// LeadAgent returns the agent whose helpers do a round of the bay: the
// one in the tmux pane that starts it. When the bay has no agent in that
// pane, and inside says that the round is started in the bay's folder, it is
// the only agent of the bay that has helpers. Otherwise it is "".
func (e *Engine) LeadAgent(bay *manifest.Bay, pane string, inside bool) string {
	only := ""
	for i := range bay.Surfaces {
		s := &bay.Surfaces[i]
		lead := LeadOf(s)
		if lead == "" {
			continue
		}
		if pane != "" && s.Tmux != nil && s.Tmux.PaneID == pane {
			return lead
		}
		if len(e.Config.HelperRoles(lead)) == 0 {
			continue
		}
		if only != "" && only != lead {
			inside = false
		}
		only = lead
	}
	if !inside {
		return ""
	}
	return only
}

// leadFor returns what Surface.Lead is for an agent that takes the place of
// lead: lead when it has helpers and is another agent, and otherwise "".
func (e *Engine) leadFor(lead, agent string) string {
	if lead == agent || len(e.Config.HelperRoles(lead)) == 0 {
		return ""
	}
	return lead
}

// leadAfterMove is leadFor when the work of a pane moves to agent. A move
// to an agent that has helpers of its own, and is not a fallback of lead,
// ends lead's part in the work.
func (e *Engine) leadAfterMove(dockName, lead, agent string) string {
	if len(e.Config.HelperRoles(agent)) > 0 && !slices.Contains(e.Config.ResolvedFallbackAgents(dockName, lead), agent) {
		return ""
	}
	return e.leadFor(lead, agent)
}

// SurfaceFallbacks is FallbackAgents for the agent of a pane, which takes a
// first instruction. For an agent in the place of its lead, they are the
// lead and then the lead's fallbacks, without those of the program that the
// pane runs.
func (e *Engine) SurfaceFallbacks(dockName string, s *manifest.Surface) []quota.FallbackAgent {
	if s.Agent == nil {
		return nil
	}
	if s.Lead == "" {
		return e.FallbackAgents(dockName, *s.Agent, true)
	}
	all := e.FallbackAgents(dockName, s.Lead, true)
	if _, ok := e.Config.ResolveAgent(s.Lead); ok {
		all = append([]quota.FallbackAgent{{Agent: s.Lead, Program: e.Config.AgentProgram(s.Lead)}}, all...)
	}
	current := e.Config.AgentProgram(*s.Agent)
	return slices.DeleteFunc(all, func(fb quota.FallbackAgent) bool { return fb.Program == current })
}

// ChooseHelper returns the first of the named agents whose login has room,
// or whose use is not known. When all are nearly full, it returns the first
// that is not used up. It passes over disabled agents. It is an error when
// none is left.
func (e *Engine) ChooseHelper(names []string) (config.RoundAgent, error) {
	var nearlyFull *config.RoundAgent
	var passed []string
	now := time.Now()
	for _, name := range names {
		round, err := e.Config.ResolveRoundAgent(name)
		if errors.Is(err, config.ErrDisabled) {
			passed = append(passed, name+": disabled")
			continue
		}
		if err != nil {
			return round, err
		}
		if e.Logins == nil {
			return round, nil
		}
		folder := config.ProgramFolder(round.Program, os.Getenv)
		ch, ok := e.Logins.Choose(context.Background(), []quota.Candidate{{Program: round.Program, Login: folder}})
		if !ok || !ch.Reading.Known(now) || ch.Reading.HasRoom(now) {
			return round, nil
		}
		if nearlyFull == nil && ch.Reading.Stop == nil && ch.Reading.UsedAt(now) < 100 {
			nearlyFull = &round
		}
		passed = append(passed, name+": "+describeReading(ch.Reading, now))
	}
	if nearlyFull != nil {
		return *nearlyFull, nil
	}
	return config.RoundAgent{}, fmt.Errorf("no helper can take the round (%s)", strings.Join(passed, "; "))
}
