package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/spf13/cobra"
)

// defaultWhoSurface is the surface `bay who <bay>` looks at first.
const defaultWhoSurface = "agent"

// Agent kinds and transports reported by `bay who` and `bay peers`. Another
// agent program is reported by its executable's name, and has no transport.
// The fields let other transports (a bay inbox) be added without changing
// the JSON shape.
const (
	agentClaude = "claude"
	// transportClaudeUDS: Claude Code's SendMessage with `to` = address.
	transportClaudeUDS = "claude-uds"
)

// whoResult is the JSON shape of `bay who --json`.
type whoResult struct {
	Dock        string `json:"dock"`
	Bay         string `json:"bay"`
	Surface     string `json:"surface,omitempty"`
	BayAddress  string `json:"bay_address"`
	Pane        string `json:"pane,omitempty"`
	Occupied    bool   `json:"occupied"`
	PID         int    `json:"pid,omitempty"`
	Login       string `json:"login,omitempty"`
	SessionID   string `json:"session_id,omitempty"`
	SessionName string `json:"session_name,omitempty"`
	Status      string `json:"status,omitempty"`
	Version     string `json:"version,omitempty"`
	Agent       string `json:"agent,omitempty"`     // agent kind in the surface: "claude", "agy" or "codex"
	Transport   string `json:"transport,omitempty"` // how to send to address: "claude-uds"
	Address     string `json:"address,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

func newWhoCmd() *cobra.Command {
	var jsonOutput bool

	cmd := &cobra.Command{
		Use: "who [[dock:]bay[:surface]]",
		// Read-only, and agents capture its output: never fork the
		// monitor, which would hold the caller's stdout open.
		Annotations: map[string]string{noMonitorAutostartAnnotation: "true"},
		Short:       "Show the Claude session in a bay surface and its messaging address",
		Long: `Show the Claude Code session occupying a bay surface, whichever Claude
login it runs under, and the address to reach it with SendMessage.

The argument is a bay address: b100, loom:b100, b100:agent2, or
loom:b100:agent2. With two parts, the first is a dock if one has that
name, otherwise a bay.
Without a surface, the surface named "agent" is used; if it has no Claude
session, the one surface in the bay that does is used instead. Several
candidates and no "agent" surface is an error that lists them. With no
argument, reports the current pane's surface (use it to sign messages).`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			eng, err := newEngine()
			if err != nil {
				return err
			}
			target := ""
			if len(args) > 0 {
				target = args[0]
			}
			res, err := runWho(eng, occupant.RealSystem{}, target)
			if err != nil {
				return err
			}
			if jsonOutput {
				data, err := json.MarshalIndent(res, "", "  ")
				if err != nil {
					return err
				}
				fmt.Println(string(data))
				return nil
			}
			printWho(res)
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "output as JSON")
	return cmd
}

// parseWhoTarget splits a bay address: bay, dock:bay or bay:surface,
// or dock:bay:surface, or an item address (see splitItemAddress). An empty
// target is the current pane's surface.
func parseWhoTarget(eng *engine.Engine, target string) (dockName, bayName, surface string, err error) {
	switch target {
	case "":
		return surfaceOfCurrentPane(eng)
	case "self":
		return resolveSurfaceArgOrSelf(eng, "self", "", "")
	}
	if strings.Contains(target, "/") {
		return resolveItemAddress(eng, target)
	}
	parts := strings.Split(target, ":")
	for _, p := range parts {
		if p == "" {
			return "", "", "", fmt.Errorf("invalid bay address %q (expected bay, dock:bay, or dock:bay:surface)", target)
		}
	}
	switch len(parts) {
	case 1:
		dockName, bayName, err = resolveBareBayOrItem(eng, parts[0])
	case 2:
		// dock:bay when the first part names a dock (the bay-address
		// form), otherwise bay:surface as in `bay sf show b1:agent`.
		m, loadErr := eng.LoadManifest()
		if loadErr != nil {
			return "", "", "", loadErr
		}
		if m.FindDock(parts[0]) != nil {
			dockName, bayName, err = eng.ResolveBay(parts[0] + ":" + parts[1])
		} else {
			dockName, bayName, err = resolveBareBay(eng, parts[0])
			surface = parts[1]
			if err != nil {
				// item:role
				dockName, bayName, err = orItemBay(eng, target, "", "", err)
				surface = ""
			}
		}
	case 3:
		dockName, bayName, err = eng.ResolveBay(parts[0] + ":" + parts[1])
		surface = parts[2]
	default:
		err = fmt.Errorf("invalid bay address %q (expected bay, dock:bay, or dock:bay:surface)", target)
	}
	return dockName, bayName, surface, err
}

// errNotBayPane means that the current pane is not in the manifest, or is
// another pane with a recorded one's ID.
var errNotBayPane = errors.New("is not a bay surface")

// surfaceOfCurrentPane finds the bay surface that owns the current tmux
// pane, searching every bay. The pane, not the working directory, is
// the caller's identity: an agent may have cd'd into another bay's
// worktree, and a bay may have a surface literally named "self".
func surfaceOfCurrentPane(eng *engine.Engine) (string, string, string, error) {
	paneID, err := eng.Panes.CurrentPaneID()
	if err != nil || paneID == "" {
		return "", "", "", fmt.Errorf("cannot determine current pane")
	}
	return surfaceOfPane(eng, paneID)
}

// surfaceOfPane returns the dock, bay ID and surface name that hold the pane.
func surfaceOfPane(eng *engine.Engine, paneID string) (string, string, string, error) {
	dock, bay, s, err := paneSurface(eng, paneID)
	return dock, bay, s.Name, err
}

// paneSurface returns the dock, bay ID and surface that hold the pane.
func paneSurface(eng *engine.Engine, paneID string) (string, string, manifest.Surface, error) {
	var none manifest.Surface
	m, err := eng.LoadManifest()
	if err != nil {
		return "", "", none, err
	}
	// A pane ID alone can match a stale record (IDs are reused after a
	// tmux restart), so a match counts only when the pane is verifiably
	// the bay's own.
	for i := range m.Docks {
		d := &m.Docks[i]
		for j := range d.Bays {
			b := &d.Bays[j]
			for _, s := range b.Surfaces {
				if s.Tmux == nil || s.Tmux.PaneID != paneID {
					continue
				}
				live, err := eng.LiveSurfacePanePIDs(d, b, s.Name)
				if err != nil {
					return "", "", none, err
				}
				if _, ok := live[s.Name]; ok {
					return d.Name, b.ID, s, nil
				}
			}
		}
	}
	return "", "", none, fmt.Errorf("current pane %s %w", paneID, errNotBayPane)
}

// whoPlace is a bay that an address names, with what its panes run.
type whoPlace struct {
	dock     string
	bay      *manifest.Bay
	surface  string         // the surface the address names, or ""
	panePIDs map[string]int // live panes' root processes, by surface name
	procs    []occupant.Process
}

// findWhoPlace resolves the address target and reads the bay's panes.
func findWhoPlace(eng *engine.Engine, sys occupant.System, target string) (*whoPlace, error) {
	dockName, bayName, sName, err := parseWhoTarget(eng, target)
	if err != nil {
		return nil, err
	}
	if bayName == "" {
		return nil, fmt.Errorf("dock-level surfaces have no bay address")
	}
	// No SyncAll: it can close or prune other bays, and this command is
	// read-only. LiveSurfacePanePIDs checks the recorded panes instead.
	m, err := eng.LoadManifest()
	if err != nil {
		return nil, err
	}
	dock := m.FindDock(dockName)
	if dock == nil {
		return nil, fmt.Errorf("unknown dock %q", dockName)
	}
	bay := dock.FindBayByID(bayName)
	if bay == nil {
		return nil, fmt.Errorf("bay %q not found in dock %q", bayName, dockName)
	}
	var only []string
	if sName != "" {
		only = []string{sName}
	}
	panePIDs, err := eng.LiveSurfacePanePIDs(dock, bay, only...)
	if err != nil {
		return nil, err
	}
	procs, err := sys.Processes()
	if err != nil {
		return nil, err
	}
	return &whoPlace{dock: dockName, bay: bay, surface: sName, panePIDs: panePIDs, procs: procs}, nil
}

// program returns the process of one of the programs named in names that
// occupies the pane of s, or nil.
func (p *whoPlace) program(s *manifest.Surface, names map[string]bool) *occupant.Process {
	pid, ok := p.panePIDs[s.Name]
	if !ok {
		return nil
	}
	return occupant.FindProgram(p.procs, pid, names)
}

// pickAgent chooses the surface whose agent is given a line meant for the
// bay: the surface named "agent" when any agent program runs in it, else
// the one surface that runs Claude, else the one surface that runs another
// agent program. A program that an agent started in its pane, such as
// claude -p, does not count. proc is nil when there is none. Several candidates are an
// error that lists them.
func (p *whoPlace) pickAgent() (surf *manifest.Surface, proc *occupant.Process, err error) {
	if def := p.bay.FindSurface(defaultWhoSurface); def != nil {
		if proc := p.agent(def); proc != nil {
			return def, proc, nil
		}
	}
	claude := func(s *manifest.Surface) *occupant.Process {
		if proc := p.agent(s); proc != nil && filepath.Base(proc.Comm) == claudeProgram.comm {
			return proc
		}
		return nil
	}
	surf, proc, err = pickWhoSurface(p.bay, claudeProgram.name, claude)
	if err != nil || proc != nil {
		return surf, proc, err
	}
	return pickWhoSurface(p.bay, "an agent", p.agent)
}

// agent returns the process of the agent program that runs in the
// surface's pane, or nil.
func (p *whoPlace) agent(s *manifest.Surface) *occupant.Process {
	return p.program(s, agentComms())
}

// agentCount returns how many surfaces of the bay run an agent program.
func (p *whoPlace) agentCount() int {
	n := 0
	for k := range p.bay.Surfaces {
		if p.agent(&p.bay.Surfaces[k]) != nil {
			n++
		}
	}
	return n
}

func runWho(eng *engine.Engine, sys occupant.System, target string) (*whoResult, error) {
	place, err := findWhoPlace(eng, sys, target)
	if err != nil {
		return nil, err
	}
	bay, sName := place.bay, place.surface
	paneProc := func(s *manifest.Surface) *occupant.Process {
		return place.program(s, map[string]bool{claudeProgram.comm: true})
	}

	res := &whoResult{Dock: place.dock, Bay: bay.ID}
	var surf *manifest.Surface
	var proc *occupant.Process
	if sName != "" {
		surf = bay.FindSurface(sName)
		if surf == nil {
			return nil, fmt.Errorf("surface %q not found in bay %s:%s", sName, place.dock, bay.ID)
		}
		proc = paneProc(surf)
	} else {
		surf, proc, err = pickWhoSurface(bay, claudeProgram.name, paneProc)
	}
	if err != nil {
		return nil, fmt.Errorf("bay %s:%s: %w", place.dock, bay.ID, err)
	}

	res.BayAddress = place.dock + ":" + bay.ID
	if surf != nil {
		res.Surface = surf.Name
		res.BayAddress += ":" + surf.Name
		if surf.Tmux != nil {
			res.Pane = surf.Tmux.PaneID
		}
	}
	stopped := bay.StoppedLead != nil && bay.Item != "" && (surf == nil || surf == bay.StoppedPane())
	switch {
	case stopped && proc == nil:
		res.Reason = fmt.Sprintf("bay stopped the session of %[1]s, which had nothing to do; bay docket tell --from agent %[1]s \"<message>\" starts it and gives it the message", bay.Item)
		return res, nil
	case surf == nil:
		res.Reason = "no surface in this bay is running Claude"
		return res, nil
	case surf.Tmux == nil:
		res.Reason = "surface is not a tmux pane"
		return res, nil
	case place.panePIDs[surf.Name] == 0:
		res.Reason = "surface's recorded pane is not live in the dock's tmux session"
		return res, nil
	case proc == nil:
		for _, a := range agentPrograms {
			if p := place.program(surf, map[string]bool{a.comm: true}); p != nil {
				res.Agent, res.PID = a.comm, p.PID
				res.Reason = a.name + " runs in the surface's pane, and it has no messaging address"
				return res, nil
			}
		}
		res.Reason = "no Claude process in the surface's pane"
		return res, nil
	}

	if err := describeOccupant(res, sys, *proc); err != nil {
		return nil, err
	}
	return res, nil
}

// describeOccupant fills res from the Claude process occupying its
// surface. A process with no messaging socket leaves res unoccupied with
// a reason; any other failure is returned.
func describeOccupant(res *whoResult, sys occupant.System, proc occupant.Process) error {
	res.Agent = agentClaude
	occ, err := occupant.Describe(sys, proc)
	if occ != nil {
		res.PID = occ.PID
		res.Login = occ.LoginDir
		res.SessionID = occ.SessionID
		res.SessionName = occ.Name
		res.Status = occ.Status
		res.Version = occ.Version
	}
	if errors.Is(err, occupant.ErrNoSocket) {
		res.Reason = err.Error()
		return nil
	}
	if err != nil {
		return err
	}
	res.Occupied = true
	res.Address = occ.Address()
	res.Transport = transportClaudeUDS
	return nil
}

// pickWhoSurface chooses the surface for an address without one. The
// surface named "agent" wins when paneProc finds a process in it. Otherwise
// the single surface with one is used, found by process rather than surface
// type (Claude often runs in a surface bay labels "shell"). what names
// the program in the error. Several
// candidates with none named "agent" is an error listing them; sending
// to all of them would have two agents act on one request. No candidates
// reports the "agent" surface, if any, as unoccupied.
func pickWhoSurface(bay *manifest.Bay, what string, paneProc func(*manifest.Surface) *occupant.Process) (*manifest.Surface, *occupant.Process, error) {
	def := bay.FindSurface(defaultWhoSurface)
	if def != nil {
		if p := paneProc(def); p != nil {
			return def, p, nil
		}
	}
	type cand struct {
		s *manifest.Surface
		p *occupant.Process
	}
	var cands []cand
	for i := range bay.Surfaces {
		s := &bay.Surfaces[i]
		if s == def {
			continue
		}
		if p := paneProc(s); p != nil {
			cands = append(cands, cand{s, p})
		}
	}
	switch len(cands) {
	case 0:
		return def, nil, nil
	case 1:
		return cands[0].s, cands[0].p, nil
	}
	names := make([]string, len(cands))
	for i, c := range cands {
		names[i] = c.s.Name + " (pid " + strconv.Itoa(c.p.PID) + ")"
	}
	return nil, nil, fmt.Errorf("several surfaces run %s and none is named %q; name one: %s",
		what, defaultWhoSurface, strings.Join(names, ", "))
}

func printWho(r *whoResult) {
	rows := []showRow{{"bay", r.BayAddress}}
	if r.Pane != "" {
		rows = append(rows, showRow{"pane", r.Pane})
	}
	if !r.Occupied {
		rows = append(rows, showRow{"occupant", "none — " + r.Reason})
	}
	if r.PID != 0 {
		rows = append(rows, showRow{"pid", strconv.Itoa(r.PID)})
	}
	for _, kv := range []showRow{
		{"login", r.Login},
		{"session", r.SessionName},
		{"status", r.Status},
		{"version", r.Version},
		{"address", r.Address},
	} {
		if kv.value != "" {
			rows = append(rows, kv)
		}
	}
	printAlignedRows(rows)
}
