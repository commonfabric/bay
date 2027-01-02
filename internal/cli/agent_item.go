package cli

import (
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
)

// helperPrompt is the first instruction of an agent that is opened beside the
// item's lead.
func helperPrompt(item string) string {
	return fmt.Sprintf("You are a helper on the docket item %s. Run `docket show %s` and read its record for context. "+
		"The item's lead session owns the record: you may ask questions and add to its history, but do not change its State or Handoff. "+
		"Do not begin work until you are given an instruction.", item, item)
}

// itemLockWait is how long an agent that would be the item's lead waits for a
// message that is being given to the lead, which can start it.
const itemLockWait = 2 * time.Second

// itemOpener opens an agent in a bay.
type itemOpener struct {
	pane func(surfaceNewOpts) error // a new pane
	lead func(prompt string) error  // the lead that bay stopped
}

// newItemOpener returns the itemOpener of the bay. The person types in the
// pane it opens, also when that is the pane of the stopped lead.
func newItemOpener(eng *engine.Engine, dockName, bayID string) itemOpener {
	ref := dockName + "/" + bayID
	return itemOpener{
		pane: func(opts surfaceNewOpts) error { return runSurfaceNew(eng, dockName, bayID, opts) },
		lead: func(prompt string) error {
			if err := startLead(ref, prompt); err != nil {
				return err
			}
			// The lead runs, so a fault from here on is not one of its start.
			if m, err := eng.LoadManifest(); err == nil {
				if bay := bayOfRef(m, ref); bay != nil && bay.StoppedPane() != nil {
					_ = eng.Panes.FocusPane(bay.StoppedPane().Tmux.PaneID)
				}
			}
			return nil
		},
	}
}

// openWithItem opens an agent in the bay, and gives it the bay's docket item:
// its first instruction, and without an agent in opts the item's usual one.
// The agent is the item's lead when the bay is the item's own and no lead
// runs there, and otherwise a helper. A lead that bay stopped is started
// again in place of a new one. The agent is blank for a bay without an item,
// for an item that docket does not have, and when it takes no first
// instruction; warn hears why in the last two cases.
func openWithItem(eng *engine.Engine, dockName, bayID string, opts surfaceNewOpts, warn io.Writer, open itemOpener) error {
	find := func() (*manifest.Dock, *manifest.Bay, error) {
		m, err := eng.LoadManifest()
		if err != nil {
			return nil, nil, err
		}
		dock := m.FindDock(dockName)
		if dock == nil {
			return nil, nil, fmt.Errorf("unknown dock %q", dockName)
		}
		return dock, dock.FindBayByID(bayID), nil
	}
	dock, bay, err := find()
	if err != nil {
		return err
	}
	if bay == nil || bay.Item == "" {
		return open.pane(opts)
	}
	stateDir, err := docket.StateDir()
	if err != nil {
		return err
	}
	items, err := docket.LoadItems(stateDir)
	if err != nil {
		return err
	}
	given := bay.Item
	item, ok := items[docket.Renamed(given, docket.Renames(items))]
	if !ok {
		fmt.Fprintf(warn, "docket has no item %q, so the agent is opened without it\n", given)
		return open.pane(opts)
	}
	if item.Status != "open" {
		return fmt.Errorf("docket item %s is closed; reopen it first: docket reopen %s", item.Name, item.Name)
	}

	lead := false
	if bay.Role == "" {
		runs, err := leadRuns(eng, dock, bay)
		if err != nil {
			return err
		}
		if !runs {
			// A message to the item starts its lead under the same lock.
			release, err := holdLock(tellFile(item.Name, ".lock"), itemLockWait)
			if errors.Is(err, errLockHeld) {
				return fmt.Errorf("the lead of %s is being started or given a message; try again in a moment", item.Name)
			}
			if err != nil {
				return err
			}
			defer release()
			if dock, bay, err = find(); err != nil {
				return err
			}
			if bay == nil || bay.Item != given || bay.Role != "" {
				return fmt.Errorf("the docket item of %s/%s changed meanwhile; try again", dockName, bayID)
			}
			if runs, err = leadRuns(eng, dock, bay); err != nil {
				return err
			}
		}
		lead = !runs
	}
	if lead && bay.StoppedLead != nil {
		if opts.Agent != "" || opts.Account != "" {
			return fmt.Errorf("bay stopped the lead of %s, and starts it again as it was: press Option+a, or run bay agent --with-item without an agent or --account", item.Name)
		}
		prompt, note := firstPrompt(item, hasAreaRole())
		if note != "" {
			fmt.Fprintln(warn, note)
		}
		return open.lead(prompt)
	}

	s := starter{eng: eng, stateDir: stateDir}
	if opts.Agent, err = s.agentFor(item.Name, opts.Agent); err != nil {
		return err
	}
	agent := opts.Agent
	if agent == "" {
		agent = eng.DefaultAgent(dockName)
	}
	if _, known := eng.Config.ResolveAgent(agent); known && !eng.TakesPrompt(agent) {
		fmt.Fprintf(warn, "the agent %s takes no first instruction, so it is opened without the item %s\n", agent, item.Name)
		return open.pane(opts)
	}
	if !lead {
		opts.Prompt = helperPrompt(item.Name)
		return open.pane(opts)
	}
	var note string
	if opts.Prompt, note = firstPrompt(item, hasAreaRole()); note != "" {
		fmt.Fprintln(warn, note)
	}
	return open.pane(opts)
}

// leadRuns reports whether bay's record has an agent's pane in the bay, or
// an agent runs in another of its panes. While bay's record has the lead as
// stopped, only the pane named agent and the one where the lead was stopped
// or started again count: an agent in another pane is a helper.
func leadRuns(eng *engine.Engine, dock *manifest.Dock, bay *manifest.Bay) (bool, error) {
	counts := func(s *manifest.Surface) bool {
		return bay.StoppedLead == nil || s.Name == "agent" || s.ID == bay.StoppedLead.Surface
	}
	for i := range bay.Surfaces {
		if s := &bay.Surfaces[i]; s.Type == manifest.SurfaceTypeAgent && counts(s) {
			return true, nil
		}
	}
	pids, err := eng.LiveSurfacePanePIDs(dock, bay)
	if err != nil || len(pids) == 0 {
		return false, err
	}
	procs, err := occupant.RealSystem{}.Processes()
	if err != nil {
		return false, errors.New("the programs that run cannot be listed, so it is not known whether the item has a lead: " + err.Error())
	}
	for i := range bay.Surfaces {
		s := &bay.Surfaces[i]
		if pid := pids[s.Name]; pid != 0 && counts(s) && occupant.FindProgram(procs, pid, agentComms()) != nil {
			return true, nil
		}
	}
	return false, nil
}
