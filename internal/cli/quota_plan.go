package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/quota"
	"github.com/commonfabric/bay/internal/running"
	"github.com/spf13/cobra"
)

func newQuotaPlanCmd() *cobra.Command {
	var threshold float64
	var asJSON, notify bool
	cmd := &cobra.Command{
		Use:   "plan",
		Short: "Recommend priority-ordered quota moves and pauses across running sessions",
		Long: `Inspect running agent panes on logins at or above the quota threshold
(default 90%, leaving 10% headroom for handoff and migration) or stopped
at a limit notice.

On-screen and front items are recommended for migration in priority group
order (core, tooling, other from load-gate's shares.json), preferring
another login of the same program before the fallback_agents of the pane's
dock. Back and other non-front items are marked to pause until reset so
they do not exhaust alternate logins.

The plan sends a login one pane for each 10% of its quota left below 90%,
rounded up: 5 panes at 40% used, and 1 at 85%. The panes get the room in
priority order, and a pane for which no login has room waits. The panes
that a login already has are not counted. The plan sends nothing to a login
that a pane shows to be at a usage limit, nor to one whose use is not known.

A Codex pane counts as stopped at its limit only when its own session file
says so: until the limit resets, or for a day when the file gives no reset.

Recommendations are grouped by parent area, the area with the most urgent
action first, so one consolidated notice can escalate up the docket tree
instead of every session asking separately.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			eng, err := newEngine()
			if err != nil {
				return err
			}
			plan, items, err := buildLiveQuotaPlan(eng, quotaStore(), quota.DefaultSharesPath(), onScreenPanes(), threshold, time.Now())
			if err != nil {
				return err
			}
			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(plan)
			}
			writeQuotaPlanText(cmd.OutOrStdout(), plan)
			if notify && len(plan.Escalations) > 0 {
				notifyAreaEscalations(cmd.OutOrStdout(), plan, items)
			}
			return nil
		},
	}
	cmd.Flags().Float64Var(&threshold, "threshold", quota.DefaultPlanThreshold, "weekly usage percent at which a login is considered low")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	cmd.Flags().BoolVar(&notify, "notify", false, "send one consolidated summary to each owning area's running session")
	return cmd
}

func buildLiveQuotaPlan(eng *engine.Engine, store quota.Store, sharesPath string, onScreen map[string]bool, threshold float64, now time.Time) (quota.Plan, map[string]docket.Item, error) {
	m, err := eng.LoadManifest()
	if err != nil {
		return quota.Plan{}, nil, err
	}
	stored, err := store.Load()
	if err != nil {
		stored = map[string]quota.Reading{}
	}
	shares, err := quota.LoadShares(sharesPath)
	if err != nil {
		shares = quota.DefaultShares()
	}
	var items map[string]docket.Item
	if stateDir, err := docket.StateDir(); err == nil {
		if loaded, err := docket.LoadItems(stateDir); err == nil {
			docket.ApplyBayLinks(loaded, docket.BayLinksFromManifest(m))
			items = loaded
		}
	}
	renames := docket.Renames(items)
	var runningList *running.List
	if eng.Running != nil {
		runningList = eng.Running()
	}

	var cands []quota.Candidate
	excluded := eng.LimitedLogins(runningList, now, m)
	for _, program := range config.KnownQuotaPrograms {
		for _, c := range engine.LoginCandidates(eng.Config, program) {
			// The command that the plan prints names the login it chose. A
			// login that no account can name is not chosen.
			if c.Account == "" {
				name, ok := eng.Config.DefaultAccountName(program)
				if !ok {
					excluded[c.Login] = true
				}
				c.Account = name
			}
			cands = append(cands, c)
		}
	}

	var panes []quota.PaneInfo
	for _, dock := range m.Docks {
		for _, bay := range dock.Bays {
			live, err := eng.LiveSurfacePanePIDs(&dock, &bay)
			if err != nil {
				return quota.Plan{}, nil, fmt.Errorf("checking live panes for %s/%s: %w", dock.Name, bay.ID, err)
			}
			itemName := docket.Renamed(bay.Item, renames)
			level, chain, area := itemPriorityInfo(items, itemName)
			group, groupShare := quota.GroupFor(chain, dock.Name, shares)
			for _, s := range bay.Surfaces {
				if s.Type != manifest.SurfaceTypeAgent || s.Agent == nil || *s.Agent == "" {
					continue
				}
				if bay.CarriedOnIn(&s) != nil {
					continue
				}
				if _, ok := live[s.Name]; !ok {
					continue
				}
				agent := *s.Agent
				program := eng.Config.AgentProgram(agent)
				var runAgent *running.Agent
				if p := runningList.Find(dock.Name, bay.ID, s.Name); p != nil {
					runAgent = p.Agent
				}
				login := surfaceLogin(eng.Config, program, s, runAgent)
				paneID := ""
				if s.Tmux != nil {
					paneID = s.Tmux.PaneID
				}
				panes = append(panes, quota.PaneInfo{
					Dock:       dock.Name,
					BayID:      bay.ID,
					Surface:    s.Name,
					Item:       itemName,
					Area:       area,
					Level:      level,
					Group:      group,
					GroupShare: groupShare,
					OnScreen:   onScreen[paneID],
					Agent:      agent,
					Program:    program,
					Login:      login,
					AtLimit:    engine.StoppedAtLimit(runAgent, &s, now),
					Fallbacks:  eng.FallbackAgents(dock.Name, agent, true),
				})
			}
		}
	}

	plan := quota.BuildPlan(quota.PlanInput{
		Panes:      panes,
		Candidates: cands,
		Readings:   stored,
		Excluded:   excluded,
		Threshold:  threshold,
		Now:        now,
	})
	return plan, items, nil
}

func surfaceLogin(cfg *config.Config, program string, s manifest.Surface, runAgent *running.Agent) string {
	if runAgent != nil && runAgent.Login != "" {
		return runAgent.Login
	}
	if s.Account != "" {
		if _, dir, ok := cfg.AccountFolder(s.Account); ok {
			return dir
		}
	}
	return config.ProgramDefaultFolder(program)
}

func itemPriorityInfo(items map[string]docket.Item, name string) (level string, chain []string, area string) {
	if name == "" || len(items) == 0 {
		return "", nil, ""
	}
	seen := map[string]bool{}
	cur := name
	for cur != "" && !seen[cur] && len(chain) < 32 {
		seen[cur] = true
		it, ok := items[cur]
		if !ok {
			break
		}
		if len(chain) == 0 {
			level = it.Level
		}
		chain = append(chain, it.Name)
		if area == "" && it.Kind == "area" && it.Name != "_root" {
			area = it.Name
		}
		if it.Parent == nil {
			break
		}
		cur = *it.Parent
	}
	return level, chain, area
}

func onScreenPanes() map[string]bool {
	out, err := exec.Command("tmux", "list-panes", "-a", "-F", "#{pane_id} #{session_attached} #{window_active}").Output()
	if err != nil {
		return nil
	}
	res := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[1] != "0" && fields[2] == "1" {
			res[fields[0]] = true
		}
	}
	return res
}

func writeQuotaPlanText(w io.Writer, plan quota.Plan) {
	if len(plan.Actions) == 0 {
		fmt.Fprintf(w, "No running agent panes sit on a login at or above %.0f%% used.\n", plan.Threshold)
		return
	}
	fmt.Fprintf(w, "Quota plan (threshold %.0f%%): %d affected pane(s) across %d area(s)\n",
		plan.Threshold, len(plan.Actions), len(plan.Escalations))
	for _, esc := range plan.Escalations {
		fmt.Fprintf(w, "\nArea: %s (%d migrate, %d wait, %d pause)\n",
			esc.Area, len(esc.Migrate), len(esc.Wait), len(esc.Pause))
		for _, a := range esc.Migrate {
			label := a.Pane.Item
			if label == "" {
				label = a.Pane.Dock + "/" + a.Pane.BayID
			}
			dest := a.TargetAgent
			if a.TargetAccount != "" {
				dest += "/" + a.TargetAccount
			}
			fmt.Fprintf(w, "  migrate  [tier %d, %s] %-28s -> %-20s  (%s)\n",
				a.Tier, a.Pane.Group, label, dest, a.Command)
		}
		for _, a := range esc.Wait {
			label := a.Pane.Item
			if label == "" {
				label = a.Pane.Dock + "/" + a.Pane.BayID
			}
			fmt.Fprintf(w, "  wait     [tier %d, %s] %-28s (%s)\n",
				a.Tier, a.Pane.Group, label, a.Reason)
		}
		for _, a := range esc.Pause {
			label := a.Pane.Item
			if label == "" {
				label = a.Pane.Dock + "/" + a.Pane.BayID
			}
			fmt.Fprintf(w, "  pause    [tier %d, %s] %-28s (%s)\n",
				a.Tier, a.Pane.Group, label, a.Reason)
		}
	}
}

func notifyAreaEscalations(w io.Writer, plan quota.Plan, items map[string]docket.Item) {
	tmuxRun := func(args ...string) (string, error) {
		out, err := exec.Command("tmux", args...).CombinedOutput()
		return string(out), err
	}
	for _, esc := range plan.Escalations {
		it, ok := items[esc.Area]
		if !ok {
			fmt.Fprintf(w, "Escalation for %s: no docket item found to notify.\n", esc.Area)
			continue
		}
		var ref string
		for bayRef, role := range it.Roles {
			if role == "" {
				ref = bayRef
				break
			}
		}
		line := fmt.Sprintf("quota: %s has %d session(s) to migrate, %d waiting, %d to pause (threshold %.0f%%). Run bay quota plan for details.",
			esc.Area, len(esc.Migrate), len(esc.Wait), len(esc.Pause), plan.Threshold)
		msg := tellSession(ref, line, findSessionPane, tmuxRun)
		fmt.Fprintf(w, "Escalation for %s: %s\n", esc.Area, msg)
	}
}
