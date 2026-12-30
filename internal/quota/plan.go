package quota

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// DefaultPlanThreshold is the weekly usage percentage at which bay quota
// plan flags a login as running low, matching FullAt so 10% headroom
// stays available for handoff and migration work.
const DefaultPlanThreshold = FullAt

// GroupShare describes one priority group from load-gate's shares.json.
type GroupShare struct {
	Name  string
	Share float64
	Items map[string]bool
	Docks map[string]bool
}

// DefaultShares returns the standard core/tooling/other shares used when
// ~/.local/share/load-sampler/shares.json is absent.
func DefaultShares() []GroupShare {
	return []GroupShare{
		{Name: "core", Share: 70, Items: map[string]bool{}, Docks: map[string]bool{}},
		{Name: "tooling", Share: 20, Items: map[string]bool{}, Docks: map[string]bool{}},
		{Name: "other", Share: 10, Items: map[string]bool{}, Docks: map[string]bool{}},
	}
}

// LoadShares reads load-gate's shares.json file. When path does not exist,
// DefaultShares is returned without error.
func LoadShares(path string) ([]GroupShare, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return DefaultShares(), nil
		}
		return nil, err
	}
	var raw struct {
		Groups map[string]struct {
			Share float64  `json:"share"`
			Items []string `json:"items"`
			Docks []string `json:"docks"`
		} `json:"groups"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	out := make([]GroupShare, 0, len(raw.Groups)+1)
	hasOther := false
	for name, g := range raw.Groups {
		if name == "other" {
			hasOther = true
		}
		items := make(map[string]bool, len(g.Items))
		for _, it := range g.Items {
			items[it] = true
		}
		docks := make(map[string]bool, len(g.Docks))
		for _, dk := range g.Docks {
			docks[dk] = true
		}
		out = append(out, GroupShare{Name: name, Share: g.Share, Items: items, Docks: docks})
	}
	if !hasOther {
		out = append(out, GroupShare{Name: "other", Share: 10, Items: map[string]bool{}, Docks: map[string]bool{}})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Share != out[j].Share {
			return out[i].Share > out[j].Share
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// DefaultSharesPath is load-gate's shares.json path.
func DefaultSharesPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "share", "load-sampler", "shares.json")
}

// GroupFor resolves the priority group for an item ancestor chain (nearest
// node first) and dock name, matching load-gate's group_for rule.
func GroupFor(chain []string, dock string, groups []GroupShare) (name string, share float64) {
	for _, node := range chain {
		for _, g := range groups {
			if g.Items[node] {
				return g.Name, g.Share
			}
		}
	}
	if dock != "" {
		for _, g := range groups {
			if g.Docks[dock] {
				return g.Name, g.Share
			}
		}
	}
	for _, g := range groups {
		if g.Name == "other" {
			return g.Name, g.Share
		}
	}
	return "other", 10
}

// PaneInfo describes one live agent pane considered by BuildPlan.
type PaneInfo struct {
	Dock       string
	BayID      string
	Surface    string
	Item       string
	Area       string  // owning parent area name, or "" for desk/none
	Level      string  // docket level: "front", "back", "paused", "idea", ""
	Group      string  // priority group: "core", "tooling", "other"
	GroupShare float64 // share weight of Group
	OnScreen   bool    // true if the pane is in an attached session's active window
	Agent      string
	Program    string
	Login      string
	AtLimit    bool // true if the pane's transcript currently ends in a limit notice
	// Fallbacks are the agents of other programs that the pane's work may
	// go to, in order.
	Fallbacks []FallbackAgent `json:"-"`
}

// FallbackAgent pairs an alternate agent name with its underlying program.
type FallbackAgent struct {
	Agent   string
	Program string
}

// PlanInput holds all data needed to compute a deterministic quota
// migration plan.
type PlanInput struct {
	Panes      []PaneInfo
	Candidates []Candidate
	Readings   map[string]Reading
	// Excluded holds the login folders that the plan sends no pane to.
	Excluded  map[string]bool
	Threshold float64
	Now       time.Time
}

// PlannedAction is the recommended quota action for one affected pane.
type PlannedAction struct {
	Pane          PaneInfo `json:"pane"`
	Tier          int      `json:"tier"`   // 0 on-screen, 1 front, 2 other/back
	Action        string   `json:"action"` // "migrate", "pause", or "wait"
	Reason        string   `json:"reason"`
	UsedPercent   float64  `json:"used_percent"`
	ResetsAt      string   `json:"resets_at,omitempty"`
	TargetAgent   string   `json:"target_agent,omitempty"`
	TargetProgram string   `json:"target_program,omitempty"`
	TargetAccount string   `json:"target_account,omitempty"`
	TargetLogin   string   `json:"target_login,omitempty"`
	SameProgram   bool     `json:"same_program,omitempty"`
	Command       string   `json:"command,omitempty"`
}

// AreaEscalation groups planned actions for one parent area (or "desk")
// so one consolidated notice goes up the docket tree instead of each
// session asking separately.
type AreaEscalation struct {
	Area    string          `json:"area"`
	Migrate []PlannedAction `json:"migrate,omitempty"`
	Wait    []PlannedAction `json:"wait,omitempty"`
	Pause   []PlannedAction `json:"pause,omitempty"`
}

// Plan is the full priority-ordered quota migration plan.
type Plan struct {
	Threshold   float64          `json:"threshold"`
	LowLogins   []Reading        `json:"low_logins"`
	Actions     []PlannedAction  `json:"actions"`
	Escalations []AreaEscalation `json:"escalations"`
}

// PercentPerPane is the share of a login's quota that BuildPlan sets aside
// for each pane it sends there.
const PercentPerPane = 10.0

// paneRoom is how many panes a plan may send to a login with used percent
// used: one for each PercentPerPane left below FullAt, rounded up.
func paneRoom(used float64) int {
	return max(0, int(math.Ceil((FullAt-used)/PercentPerPane)))
}

// BuildPlan computes which running panes sit on logins at or above
// Threshold (or stopped at a limit notice), orders migrations by priority
// (on-screen first, then front items by group share), pauses non-front
// work until reset, prefers same-program logins before fallback agents,
// sends each login only as many panes as paneRoom gives it, and groups
// consolidated escalations by owning area, most urgent first.
func BuildPlan(in PlanInput) Plan {
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	threshold := in.Threshold
	if threshold <= 0 {
		threshold = DefaultPlanThreshold
	}

	lowByLogin := map[string]Reading{}
	for _, c := range in.Candidates {
		r, ok := in.Readings[c.Login]
		if !ok {
			continue
		}
		if r.UsedAt(now) >= threshold {
			lowByLogin[c.Login] = r
		}
	}
	lowLogins := make([]Reading, 0, len(lowByLogin))
	for _, r := range lowByLogin {
		lowLogins = append(lowLogins, r)
	}
	sort.Slice(lowLogins, func(i, j int) bool { return lowLogins[i].Login < lowLogins[j].Login })

	var actions []PlannedAction
	assigned := map[string]int{}
	for _, p := range byPriority(in.Panes) {
		r, isLow := lowByLogin[p.Login]
		if !isLow && !p.AtLimit {
			continue
		}
		tier := p.tier()
		used := r.UsedAt(now)
		if p.AtLimit && used < 100 {
			used = 100
		}
		resets := ""
		if rt := r.NextReset(now); !rt.IsZero() {
			resets = rt.Format(time.RFC3339)
		}
		act := PlannedAction{
			Pane:        p,
			Tier:        tier,
			UsedPercent: used,
			ResetsAt:    resets,
		}
		if tier == 2 {
			act.Action = "pause"
			act.Reason = fmt.Sprintf("non-front work (%s/%s) waits for reset to preserve alternate quota",
				nonEmpty(p.Level, "no-level"), nonEmpty(p.Group, "other"))
			actions = append(actions, act)
			continue
		}

		// Eligible to migrate: prefer another login of the same program under
		// FullAt, then fall back to alternate programs in Fallbacks order.
		needsForce := !p.AtLimit && used < FullAt
		full := false
		pick := func(program string) (Candidate, bool) {
			dest, under, ok := pickLogin(program, p.Login, assigned, in, now)
			full = full || (under && !ok)
			return dest, ok
		}
		if dest, ok := pick(p.Program); ok {
			act.Action = "migrate"
			act.TargetAgent = p.Agent
			act.TargetProgram = p.Program
			act.TargetAccount = dest.Account
			act.TargetLogin = dest.Login
			act.SameProgram = true
			if p.Program == "claude" && p.AtLimit {
				act.Reason = "stopped at limit; carry on to same-program login below 90%"
				act.Command = formatCarryOnCommand(p, dest.Account)
			} else {
				act.Reason = "same-program login has quota below 90%"
				act.Command = formatMoveCommand(p, "", dest.Account, p.Program == "claude", needsForce)
			}
		} else if fb, dest, ok := pickFallback(p.Fallbacks, pick); ok {
			act.Action = "migrate"
			act.TargetAgent = fb.Agent
			act.TargetProgram = fb.Program
			act.TargetAccount = dest.Account
			act.TargetLogin = dest.Login
			act.SameProgram = false
			act.Reason = fmt.Sprintf("no other %s login has room below 90%%; fall back to %s", p.Program, fb.Agent)
			act.Command = formatMoveCommand(p, fb.Agent, dest.Account, false, needsForce)
		} else {
			act.Action = "wait"
			act.Reason = "no alternate login or fallback agent is known to have quota below 90% and not to be at a usage limit"
			if full {
				act.Reason = "the plan already sends every login that it can use as many panes as it has room for"
			}
		}
		if act.Action == "migrate" {
			assigned[act.TargetLogin]++
		}
		actions = append(actions, act)
	}

	sort.SliceStable(actions, func(i, j int) bool {
		return actionOrder(actions[i].Action) < actionOrder(actions[j].Action)
	})

	// Actions are in order of urgency, so the areas, in the order that their
	// first actions come, are too.
	byArea := map[string]*AreaEscalation{}
	var areaOrder []string
	for _, a := range actions {
		area := a.Pane.Area
		if area == "" {
			area = "desk"
		}
		esc, ok := byArea[area]
		if !ok {
			esc = &AreaEscalation{Area: area}
			byArea[area] = esc
			areaOrder = append(areaOrder, area)
		}
		switch a.Action {
		case "migrate":
			esc.Migrate = append(esc.Migrate, a)
		case "wait":
			esc.Wait = append(esc.Wait, a)
		default:
			esc.Pause = append(esc.Pause, a)
		}
	}
	escalations := make([]AreaEscalation, 0, len(areaOrder))
	for _, area := range areaOrder {
		escalations = append(escalations, *byArea[area])
	}

	return Plan{
		Threshold:   threshold,
		LowLogins:   lowLogins,
		Actions:     actions,
		Escalations: escalations,
	}
}

func actionOrder(a string) int {
	switch a {
	case "migrate":
		return 0
	case "wait":
		return 1
	default:
		return 2
	}
}

// tier is the pane's priority: 0 on screen, 1 front, 2 other.
func (p PaneInfo) tier() int {
	switch {
	case p.OnScreen:
		return 0
	case p.Level == "front":
		return 1
	}
	return 2
}

// byPriority returns panes in the order that a plan gives them logins: by
// tier, then by group share, then by name.
func byPriority(panes []PaneInfo) []PaneInfo {
	out := slices.Clone(panes)
	slices.SortStableFunc(out, func(a, b PaneInfo) int {
		return cmp.Or(
			cmp.Compare(a.tier(), b.tier()),
			cmp.Compare(b.GroupShare, a.GroupShare),
			cmp.Compare(a.Item, b.Item),
			cmp.Compare(a.Dock+"/"+a.BayID+":"+a.Surface, b.Dock+"/"+b.BayID+":"+b.Surface),
		)
	})
	return out
}

// pickLogin is the best login of program that is below FullAt, is not the
// login current or excluded, and has room for a pane beside those assigned
// to it. under reports whether there is such a login, with room or not.
func pickLogin(program, current string, assigned map[string]int, in PlanInput, now time.Time) (best Candidate, under, ok bool) {
	for _, c := range in.Candidates {
		if c.Program != program || c.Login == current || in.Excluded[c.Login] {
			continue
		}
		r, have := in.Readings[c.Login]
		if !have || !r.HasRoom(now) {
			continue
		}
		under = true
		if assigned[c.Login] >= paneRoom(r.UsedAt(now)) {
			continue
		}
		if !ok || better(r, in.Readings[best.Login], now) {
			best, ok = c, true
		}
	}
	return best, under, ok
}

// pickFallback is the first of fallbacks for whose program pick finds a
// login, and that login.
func pickFallback(fallbacks []FallbackAgent, pick func(program string) (Candidate, bool)) (FallbackAgent, Candidate, bool) {
	for _, fb := range fallbacks {
		if dest, ok := pick(fb.Program); ok {
			return fb, dest, true
		}
	}
	return FallbackAgent{}, Candidate{}, false
}

func formatCarryOnCommand(p PaneInfo, targetAccount string) string {
	parts := []string{"bay", "sf", "carry-on", p.Surface, "--dock", p.Dock, "--bay", p.BayID}
	if targetAccount != "" {
		parts = append(parts, "--account", targetAccount)
	}
	return strings.Join(parts, " ")
}

func formatMoveCommand(p PaneInfo, targetAgent, targetAccount string, fresh, force bool) string {
	parts := []string{"bay", "sf", "move", p.Surface, "--dock", p.Dock, "--bay", p.BayID}
	if targetAgent != "" {
		parts = append(parts, "--agent", targetAgent)
	}
	if targetAccount != "" {
		parts = append(parts, "--account", targetAccount)
	}
	if fresh {
		parts = append(parts, "--fresh")
	}
	if force {
		parts = append(parts, "--force")
	}
	return strings.Join(parts, " ")
}

func nonEmpty(v, fallback string) string {
	if v != "" {
		return v
	}
	return fallback
}
