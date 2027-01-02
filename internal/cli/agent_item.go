package cli

import (
	"errors"
	"fmt"
	"io"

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

// withItem gives the agent that opts opens in the bay the bay's docket item:
// its first instruction, and without an agent in opts the item's usual one.
// The agent is the item's lead when the bay is the item's own and no agent
// runs there, and otherwise a helper. opts is not changed for a bay without
// an item. Nor is its prompt for an item that docket does not have, or an agent
// that takes no first instruction, and warn then hears why.
func withItem(eng *engine.Engine, dockName, bayID string, opts *surfaceNewOpts, warn io.Writer) error {
	m, err := eng.LoadManifest()
	if err != nil {
		return err
	}
	dock := m.FindDock(dockName)
	if dock == nil {
		return fmt.Errorf("unknown dock %q", dockName)
	}
	bay := dock.FindBayByID(bayID)
	if bay == nil || bay.Item == "" {
		return nil
	}
	stateDir, err := docket.StateDir()
	if err != nil {
		return err
	}
	items, err := docket.LoadItems(stateDir)
	if err != nil {
		return err
	}
	item, ok := items[docket.Renamed(bay.Item, docket.Renames(items))]
	if !ok {
		fmt.Fprintf(warn, "docket has no item %q, so the agent is opened without it\n", bay.Item)
		return nil
	}
	if item.Status != "open" {
		return fmt.Errorf("docket item %s is closed; reopen it first: docket reopen %s", item.Name, item.Name)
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
		return nil
	}
	lead := false
	if bay.Role == "" {
		runs, err := agentRuns(eng, dock, bay)
		if err != nil {
			return err
		}
		lead = !runs
	}
	if !lead {
		opts.Prompt = helperPrompt(item.Name)
		return nil
	}
	var note string
	if opts.Prompt, note = firstPrompt(item, hasAreaRole()); note != "" {
		fmt.Fprintln(warn, note)
	}
	return nil
}

// agentRuns reports whether bay's record has an agent's pane in the bay, or
// an agent runs in another of its panes.
func agentRuns(eng *engine.Engine, dock *manifest.Dock, bay *manifest.Bay) (bool, error) {
	for _, s := range bay.Surfaces {
		if s.Type == manifest.SurfaceTypeAgent {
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
	for _, pid := range pids {
		if occupant.FindProgram(procs, pid, agentComms()) != nil {
			return true, nil
		}
	}
	return false, nil
}
