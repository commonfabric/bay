package cli

import (
	"os"
	"slices"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/running"
	"github.com/commonfabric/bay/internal/transcript"
)

// agentPane is one agent pane of a bay, as the view reads it from bay's
// state file.
type agentPane struct {
	name  string
	state string
	// window and pane are the pane's tmux window and pane, each as its
	// dock's session name and the tmux id joined by a tab. Empty when the
	// pane has none.
	window, pane string
	// transcript is the file of the Claude conversation that runs in the
	// pane. Empty when none does, or its file is not known.
	transcript string
	// carriedAt is when the pane took over a conversation from another
	// login. Zero when it did not.
	carriedAt time.Time
	// asks is true while the pane takes over a conversation from another
	// login: Claude asks in it whether to go on.
	asks bool
}

// agentPanes returns the agent panes of a bay in the order of their
// surface IDs. A pane holds an agent when it was made for one, when the
// list of what runs in each pane names an agent in it, or when an agent in
// it has set a lifecycle state. A pane whose conversation goes on in
// another pane of the bay is left out, unless another conversation runs in
// it. list can be nil.
func agentPanes(dock string, bay *manifest.Bay, list *running.List) []agentPane {
	surfaces := slices.Clone(bay.Surfaces)
	slices.SortFunc(surfaces, func(a, b manifest.Surface) int { return a.ID - b.ID })
	var panes []agentPane
	for _, s := range surfaces {
		var agent *running.Agent
		if p := list.Find(dock, bay.ID, s.Name); p != nil {
			agent = p.Agent
		}
		if s.Type != manifest.SurfaceTypeAgent && agent == nil && s.State == "" {
			continue
		}
		now := ""
		if agent != nil {
			now = agent.Conversation
		}
		if bay.CarriedOnFrom(&s, now) {
			continue
		}
		p := agentPane{name: s.Name, state: s.State}
		p.asks = slices.ContainsFunc(surfaces, func(from manifest.Surface) bool {
			return from.CarriedOn != nil && from.CarriedOn.Surface == s.ID && !from.CarriedOn.Moved && from.CarriedOn.LeftOpen == ""
		})
		if s.CarriedAt != 0 {
			p.carriedAt = time.Unix(s.CarriedAt, 0)
		}
		if s.Tmux != nil && s.Tmux.WindowID != "" {
			p.window = dock + "\t" + s.Tmux.WindowID
		}
		if s.Tmux != nil && s.Tmux.PaneID != "" {
			p.pane = dock + "\t" + s.Tmux.PaneID
		}
		if agent != nil && agent.Program == running.Claude {
			p.transcript = agent.File
		}
		panes = append(panes, p)
	}
	return panes
}

// tmuxMarks is what one listing of tmux's panes says about waiting. Each
// window and pane is its session name and tmux id joined by a tab: a bell
// is recorded for each session a window is in.
type tmuxMarks struct {
	windows map[string]bool // windows that rang the bell or have a pane that waits
	panes   map[string]bool // panes that bay marks as waiting, by their own mark or their window's
	bells   map[string]bool // windows that rang the bell
}

// readTmuxMarks lists tmux's panes. A pane with no mark of its own reads
// its window's. It returns nil when tmux cannot list them.
func readTmuxMarks() *tmuxMarks {
	out, err := realTmux("list-panes", "-a", "-F", "#{session_name}\t#{window_id}\t#{pane_id}\t#{@bay-waiting}\t#{window_bell_flag}")
	if err != nil {
		return nil
	}
	return parseTmuxMarks(out)
}

func parseTmuxMarks(out string) *tmuxMarks {
	m := &tmuxMarks{windows: map[string]bool{}, panes: map[string]bool{}, bells: map[string]bool{}}
	for _, line := range strings.Split(out, "\n") {
		parts := strings.Split(line, "\t")
		if len(parts) != 5 {
			continue
		}
		window, pane := parts[0]+"\t"+parts[1], parts[0]+"\t"+parts[2]
		if parts[3] == "1" {
			m.panes[pane] = true
			m.windows[window] = true
		}
		if parts[4] == "1" {
			m.bells[window] = true
			m.windows[window] = true
		}
	}
	return m
}

// paneFacts returns what is known about each bay's agent panes, keyed by
// dock/bay, with no entry for a bay that has none. A pane waits when bay
// marks it as waiting, or when its window rang the bell and it is the
// bay's only agent pane in that window. It also waits while it takes over a
// conversation. Marks are not read when marks is
// nil. A pane is busy when busy, keyed by tmux pane id, holds its pane.
func (b *bayWindows) paneFacts(marks *tmuxMarks, busy map[string]bool, now time.Time) map[string][]docket.PaneFacts {
	facts := map[string][]docket.PaneFacts{}
	for ref, panes := range b.agents {
		inWindow := map[string]int{}
		for _, p := range panes {
			inWindow[p.window]++
		}
		for _, p := range panes {
			f := docket.PaneFacts{Name: p.name, State: p.state, Waiting: p.asks}
			if _, id, _ := strings.Cut(p.pane, "\t"); id != "" {
				f.Busy = busy[id]
			}
			if marks != nil && p.pane != "" {
				f.Waiting = f.Waiting || marks.panes[p.pane] || (marks.bells[p.window] && inWindow[p.window] == 1)
			}
			if p.transcript != "" {
				if limit := b.limits.read(p.transcript, now); limit != nil && !limit.At.Before(p.carriedAt) {
					f.OutOfQuota = outOfQuota(limit, now)
				}
			}
			facts[ref] = append(facts[ref], f)
		}
	}
	return facts
}

// outOfQuota says until when a usage limit holds, as PaneFacts.OutOfQuota
// does. It is empty when there is no limit, when the limit no longer holds
// (transcript.Limit.End), and when when it ends is not known.
func outOfQuota(limit *transcript.Limit, now time.Time) string {
	if !limit.Holds(now) {
		return ""
	}
	switch {
	case limit.Kind == "":
		return "(Claude wrote: " + limit.Resets + ")"
	case limit.Until.IsZero():
		return "(" + limit.Kind + " limit, resets " + limit.Resets + ")"
	}
	return "until " + clockText(limit.Until.In(now.Location()), now) + " (" + limit.Kind + " limit)"
}

// clockText is a time as a person reads it: "3pm" or "3:30pm" on the day
// of now, and "Nov 6 at 2am" on another day.
func clockText(t, now time.Time) string {
	clock := t.Format("3:04pm")
	if t.Minute() == 0 {
		clock = t.Format("3pm")
	}
	if y, m, d := t.Date(); y == now.Year() && m == now.Month() && d == now.Day() {
		return clock
	}
	return t.Format("Jan 2") + " at " + clock
}

// limitCache keeps the usage limit read from each transcript, and reads a
// transcript again only when its size or time of change differs.
type limitCache map[string]limitRead

type limitRead struct {
	size  int64
	mod   time.Time
	limit *transcript.Limit
}

func (c *limitCache) read(path string, now time.Time) *transcript.Limit {
	info, err := os.Stat(path)
	if err != nil {
		return nil
	}
	if r, ok := (*c)[path]; ok && r.size == info.Size() && r.mod.Equal(info.ModTime()) {
		return r.limit
	}
	if *c == nil {
		*c = limitCache{}
	}
	limit := transcript.LastLimit(path, now)
	(*c)[path] = limitRead{size: info.Size(), mod: info.ModTime(), limit: limit}
	return limit
}
