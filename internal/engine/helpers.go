package engine

import (
	"context"
	"fmt"
	"os"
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
				"Read the diff and run the checks yourself before you merge that branch. To correct the work, merge it and start another round.")
		}
	}
	b.WriteString(" When bay says that no helper has quota left, do what you can without one, and then hold the item until the reset that bay names.")
	return b.String()
}

// LeadAgent returns the agent whose helpers do the rounds of the bay: the
// one in the pane, or, when the bay does not have that pane, the only
// agent of the bay that has helpers. It is "" for neither.
func (e *Engine) LeadAgent(bay *manifest.Bay, pane string) string {
	leads := map[string]bool{}
	for _, s := range bay.Surfaces {
		if s.Agent == nil {
			continue
		}
		if pane != "" && s.Tmux != nil && s.Tmux.PaneID == pane {
			return *s.Agent
		}
		if len(e.Config.HelperRoles(*s.Agent)) > 0 {
			leads[*s.Agent] = true
		}
	}
	if len(leads) != 1 {
		return ""
	}
	for lead := range leads {
		return lead
	}
	return ""
}

// ChooseHelper returns the first of the named agents whose login has room,
// or whose use is not known. When all are nearly full, it returns the first
// that is not used up. It is an error when all are.
func (e *Engine) ChooseHelper(names []string) (config.RoundAgent, error) {
	var nearlyFull *config.RoundAgent
	var used []string
	now := time.Now()
	for _, name := range names {
		round, err := e.Config.ResolveRoundAgent(name)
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
		used = append(used, name+": "+describeReading(ch.Reading, now))
	}
	if nearlyFull != nil {
		return *nearlyFull, nil
	}
	return config.RoundAgent{}, fmt.Errorf("no helper has quota left (%s)", strings.Join(used, "; "))
}
