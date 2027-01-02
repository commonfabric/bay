package cli

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
)

// leadWait is how long a session that was stopped has to show its
// conversation, after which bay's record no longer says that it is stopped.
// The monitor's worker corrects the record later when it does not.
const leadWait = 10 * time.Second

// leadLockWait is how long a start waits for another program that starts or
// stops the same lead, or gives it a message.
const leadLockWait = 15 * time.Second

// bayPane is a pane in one of a bay's windows.
type bayPane struct {
	id      string
	surface *manifest.Surface // nil when bay has no record of the pane
	agent   bool              // an agent runs in it, or a program that is not a shell in an agent's pane
}

// runningLead returns the pane of the bay's lead, or nil when no lead runs. It is
// the agent in the pane named agent, or else the agent whose pane was made
// first. While the lead is stopped, an agent in another pane is a helper.
func runningLead(bay *manifest.Bay, panes []bayPane) *bayPane {
	var lead *bayPane
	rank := func(p *bayPane) int {
		switch {
		case p.surface == nil:
			return int(^uint(0) >> 1)
		case p.surface.Name == "agent":
			return -1
		}
		return p.surface.ID
	}
	stopped := bay.StoppedPane()
	for k := range panes {
		p := &panes[k]
		if !p.agent {
			continue
		}
		if bay.StoppedLead != nil && rank(p) != -1 && (stopped == nil || p.surface == nil || p.surface.ID != stopped.ID) {
			continue
		}
		if lead == nil || rank(p) < rank(lead) {
			lead = p
		}
	}
	return lead
}

// bayPanes lists the panes of the windows that are shown to be the bay's. It
// is an error when bay records an agent's pane that tmux does not have,
// because the agent can be about to be recovered.
func (s starter) bayPanes(dock *manifest.Dock, bay *manifest.Bay) ([]bayPane, error) {
	ref := dock.Name + "/" + bay.ID
	pids, err := s.eng.LiveSurfacePanePIDs(dock, bay)
	if err != nil {
		return nil, err
	}
	byPane, windows := map[string]*manifest.Surface{}, []string{}
	for i := range bay.Surfaces {
		sf := &bay.Surfaces[i]
		switch {
		case pids[sf.Name] != 0:
			byPane[sf.Tmux.PaneID] = sf
			if !slices.Contains(windows, sf.Tmux.WindowID) {
				windows = append(windows, sf.Tmux.WindowID)
			}
		case sf.Type == manifest.SurfaceTypeAgent:
			return nil, fmt.Errorf("bay's record has the agent %s in %s, and tmux does not have its pane; run bay recover, or bay sync when the agent was closed", sf.Name, ref)
		}
	}
	if len(windows) == 0 {
		return nil, nil
	}
	procs, err := occupant.RealSystem{}.Processes()
	commands, err2 := commandProcs()
	if err := errors.Join(err, err2); err != nil {
		return nil, fmt.Errorf("the programs that run cannot be listed, so it is not known whether the item's lead runs: %w", err)
	}
	var panes []bayPane
	for _, window := range windows {
		out, err := realTmux("list-panes", "-t", window, "-F", "#{pane_id}\t#{pane_pid}")
		if err != nil {
			return nil, fmt.Errorf("tmux cannot list the panes of %s: %w", ref, err)
		}
		for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
			id, text, _ := strings.Cut(line, "\t")
			pid, err := strconv.Atoi(text)
			if err != nil {
				continue
			}
			p := bayPane{id: id, surface: byPane[id], agent: occupant.FindProgram(procs, pid, agentComms()) != nil}
			// The config can name an agent whose program is not known here.
			if p.surface != nil && p.surface.Type == manifest.SurfaceTypeAgent && !onlyShell(commands, pid) {
				p.agent = true
			}
			panes = append(panes, p)
		}
	}
	return panes, nil
}

// ownBay returns the item and its primary bay, as dock/bay, or "" when it has
// none.
func (s starter) ownBay(name string) (item docket.Item, ref string, err error) {
	if item, err = s.item(name); err != nil {
		return
	}
	m, err := s.eng.LoadManifest()
	if err != nil {
		return
	}
	renames := docket.Renames(map[string]docket.Item{item.Name: item})
	for _, b := range docket.BayLinksFromManifest(m) {
		if b.Role == "" && docket.Renamed(b.Item, renames) == item.Name {
			return item, b.Ref, nil
		}
	}
	return
}

// lead names the pane in which the item's lead runs in its bay ref. When no
// lead runs there it starts one: the session that bay stopped, as it was, or
// else a new one that begins from the item's record. The lock is the one that
// a message to the lead and the monitor's worker hold while they start or stop
// it.
func (s starter) lead(item docket.Item, ref, agent string) error {
	if item.Status != "open" {
		return fmt.Errorf("docket item %s is closed; reopen it first: docket reopen %s", item.Name, item.Name)
	}
	find := func() (*manifest.Bay, *bayPane, error) {
		m, err := s.eng.LoadManifest()
		if err != nil {
			return nil, nil, err
		}
		dockName, _, _ := strings.Cut(ref, "/")
		bay := bayOfRef(m, ref)
		if bay == nil {
			return nil, nil, fmt.Errorf("bay %s is not in bay's record", ref)
		}
		panes, err := s.bayPanes(m.FindDock(dockName), bay)
		return bay, runningLead(bay, panes), err
	}
	if err := os.MkdirAll(tellDir(), 0o755); err != nil {
		return err
	}
	release, held := holdLock(tellFile(item.Name, ".lock"), leadLockWait)
	if held == nil {
		defer release()
	}
	bay, pane, err := find()
	if err != nil {
		return err
	}
	if pane == nil && held != nil {
		return fmt.Errorf("the lead of %s is not started, because another program starts or stops it: %w", item.Name, held)
	}
	if pane != nil {
		fmt.Fprintf(s.out, "The lead of %s runs in %s, pane %s.\n", item.Name, ref, pane.id)
		return nil
	}
	stopped := bay.StoppedLead != nil
	if stopped && cmp.Or(agent, s.account) != "" {
		return fmt.Errorf("bay stopped the session of %s, and starts it again as it was; leave out --agent and --account", item.Name)
	}
	if !stopped {
		if agent, err = s.agentFor(item.Name, agent); err != nil {
			return err
		}
	}
	prompt, note := firstPrompt(item, hasAreaRole())
	if note != "" {
		fmt.Fprintln(s.out, note)
	}
	since := time.Now()
	if err := s.atFront(item, func() error {
		if stopped {
			return startLead(ref, prompt)
		}
		dockName, bayID, _ := strings.Cut(ref, "/")
		return runSurfaceNew(s.eng, dockName, bayID, surfaceNewOpts{Type: manifest.SurfaceTypeAgent, SplitDir: "h",
			Agent: agent, Account: s.account, Prompt: prompt, Background: true})
	}); err != nil {
		return err
	}
	if err := s.docket("", "log", item.Name, "An agent was started on this item in "+ref+"."); err != nil {
		fmt.Fprintf(s.out, "Warning: %s\n", err)
	}
	if stopped {
		s.settle(item.Name, ref, prompt, since)
	}
	fmt.Fprintf(s.out, "Started an agent on %s in %s.\n", item.Name, ref)
	return nil
}

// settle waits until the conversation of the session that was started again
// holds prompt, and then records that the session is not stopped.
func (s starter) settle(item, ref, prompt string, since time.Time) {
	for until := time.Now().Add(leadWait); time.Now().Before(until); time.Sleep(300 * time.Millisecond) {
		if found, err := findAreaSession(item); err == nil && found.Ref == ref && found.Pane != "" && conversationHolds(found, prompt, since) {
			dock, bay, _ := strings.Cut(ref, "/")
			_ = s.eng.LeadRuns(dock, bay, false)
			return
		}
	}
}

// atFront brings an item at another level to the front and then starts an
// agent on it with start. When start fails, the item gets its level back. An
// area keeps its level.
func (s starter) atFront(item docket.Item, start func() error) error {
	if item.Kind == "area" || item.Level == "" || item.Level == "front" {
		return start()
	}
	if err := s.docket("", "set", item.Name, "--level", "front"); err != nil {
		return err
	}
	if err := start(); err != nil {
		if back := s.docket("", "set", item.Name, "--level", item.Level); back != nil {
			return fmt.Errorf("%w; %s was %s and is now front: %w", err, item.Name, item.Level, back)
		}
		return err
	}
	fmt.Fprintf(s.out, "%s was %s and is now front.\n", item.Name, item.Level)
	return nil
}
