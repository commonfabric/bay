// Package cleanup closes the bays of docket items that were closed. An
// item's bays are closed only when docket marked the item for it.
package cleanup

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
)

// Wait is how long after an item was closed its bays are left alone, so
// that a session can close its own item.
const Wait = 60 * time.Second

// Cleaner closes the bays of closed items.
type Cleaner struct {
	Engine *engine.Engine
	System occupant.System
	// Items reads docket's items. A read that fails changes nothing.
	Items func() (map[string]docket.Item, error)
	Now   func() time.Time
}

// Default reports whether bay's and docket's data are the user's own:
// XDG_DATA_HOME and DOCKET_STATE are unset or name the folders used when
// they are unset. Cleanup runs only then, so that a copy of bay run with
// other data cannot act on real items.
func Default(home, xdgDataHome, docketState string) bool {
	data := filepath.Join(home, ".local", "share")
	return home != "" &&
		(xdgDataHome == "" || filepath.Clean(xdgDataHome) == data) &&
		(docketState == "" || filepath.Clean(docketState) == filepath.Join(data, "docket"))
}

// wanted reports whether the item's bays are to be closed now.
func (c *Cleaner) wanted(item docket.Item) bool {
	if item.Status != "closed" || item.Cleanup != "wanted" {
		return false
	}
	at, err := time.Parse(time.RFC3339, item.ClosedAt)
	return err == nil && c.Now().Sub(at) >= Wait
}

// find returns the item a bay names, by its name or an old name.
func find(items map[string]docket.Item, name string) (docket.Item, bool) {
	item, ok := items[docket.Renamed(name, docket.Renames(items))]
	return item, ok
}

// Run makes one pass over the bays.
func (c *Cleaner) Run() {
	items, err := c.Items()
	if err != nil {
		return
	}
	m, err := c.Engine.LoadManifest()
	if err != nil {
		return
	}
	for d := range m.Docks {
		dock := &m.Docks[d]
		for b := range dock.Bays {
			bay := &dock.Bays[b]
			item, ok := find(items, bay.Item)
			switch {
			case bay.Item != "" && ok && c.wanted(item):
				c.closeBay(dock, bay, item)
			case bay.CloseBlocked != nil:
				c.recheck(dock, bay, item)
			}
		}
	}
}

// closeBay closes one bay of a closed item, or records why it cannot be.
func (c *Cleaner) closeBay(dock *manifest.Dock, bay *manifest.Bay, item docket.Item) {
	block := func(b *manifest.CloseBlock) {
		_ = c.Engine.SetCloseBlock(dock.Name, bay.ID, bay.Item, b)
	}
	// The sessions are asked first: it is the cheaper check, and a
	// working session's files and commits are still changing.
	if b := c.sessions(dock, bay); b != nil {
		block(b)
		return
	}
	if b := c.Engine.CheckClose(bay, item.Outcome != nil && *item.Outcome == "dropped"); b != nil {
		block(b)
		return
	}
	stopped := false
	still := func() error {
		items, err := c.Items()
		if err != nil {
			return err
		}
		now, ok := find(items, bay.Item)
		if !ok || !c.wanted(now) {
			stopped = true
			return fmt.Errorf("%s is no longer to be cleaned up", bay.Item)
		}
		if b := c.sessions(dock, bay); b != nil {
			return fmt.Errorf("%s", b.Short())
		}
		return nil
	}
	err := c.Engine.CloseForItem(dock.Name, bay.ID, bay.Item, bay.Path, still)
	// Another monitor may have the bay; it reports what it finds.
	if err != nil && !stopped && !errors.Is(err, engine.ErrBayClosing) {
		block(&manifest.CloseBlock{Kind: manifest.BlockError, Detail: err.Error()})
	}
}

// recheck clears the recorded reason of a bay that cleanup does not want
// to close when the reason no longer holds.
func (c *Cleaner) recheck(dock *manifest.Dock, bay *manifest.Bay, item docket.Item) {
	if item.Status == "closed" && item.Cleanup == "wanted" {
		return // closed too lately to be looked at
	}
	if len(bay.Surfaces) == 0 && c.Engine.InspectClose(bay) != nil {
		return
	}
	_ = c.Engine.SetCloseBlock(dock.Name, bay.ID, bay.Item, nil)
}

// shells are the programs that may run in an agent's pane after the agent
// has ended.
var shells = map[string]bool{"zsh": true, "bash": true, "sh": true, "fish": true, "login": true}

// sessions returns a reason when an agent session in the bay is working,
// or when it cannot be told that none is.
func (c *Cleaner) sessions(dock *manifest.Dock, bay *manifest.Bay) *manifest.CloseBlock {
	unknown := func(format string, args ...any) *manifest.CloseBlock {
		return &manifest.CloseBlock{Kind: manifest.BlockError, Detail: fmt.Sprintf(format, args...)}
	}
	pids, err := c.Engine.LiveSurfacePanePIDs(dock, bay)
	if err != nil {
		return unknown("the bay's panes cannot be read: %v", err)
	}
	if len(bay.Surfaces) == 0 {
		return nil
	}
	procs, err := c.System.Processes()
	if err != nil {
		return unknown("the processes cannot be listed: %v", err)
	}
	for _, s := range bay.Surfaces {
		pid, ok := pids[s.Name]
		if !ok {
			// A recorded pane that is not in the dock's own session is
			// gone, unless tmux still has it.
			if s.Tmux == nil || s.Tmux.PaneID == "" {
				continue
			}
			exists, err := c.Engine.Tmux.PaneExists(s.Tmux.PaneID)
			if err != nil {
				return unknown("pane %s cannot be read: %v", s.Tmux.PaneID, err)
			}
			if exists {
				return &manifest.CloseBlock{Kind: manifest.BlockSession, Detail: "session unknown"}
			}
			continue
		}
		if p := occupant.FindClaude(procs, pid); p != nil {
			// The status is read from the session's record. A missing
			// messaging socket is an error that does not matter here.
			o, _ := occupant.Describe(c.System, *p)
			switch {
			case o == nil || o.Status == "":
				return &manifest.CloseBlock{Kind: manifest.BlockSession, Detail: "session unknown"}
			case o.Status != "idle":
				return &manifest.CloseBlock{Kind: manifest.BlockSession, Detail: "session working"}
			}
			continue
		}
		for _, p := range below(procs, pid) {
			name := strings.ToLower(strings.TrimPrefix(filepath.Base(p.Comm), "-"))
			if strings.HasPrefix(name, "codex") {
				return &manifest.CloseBlock{Kind: manifest.BlockSession, Detail: "Codex session"}
			}
			if s.Type == manifest.SurfaceTypeAgent && !shells[name] {
				return &manifest.CloseBlock{Kind: manifest.BlockSession, Detail: "session unknown"}
			}
		}
	}
	return nil
}

// below lists the process with the given pid and its descendants.
func below(procs []occupant.Process, pid int) []occupant.Process {
	var out []occupant.Process
	seen := map[int]bool{pid: true}
	for grew := true; grew; {
		grew = false
		for _, p := range procs {
			if !seen[p.PID] && seen[p.PPID] {
				seen[p.PID], grew = true, true
			}
		}
	}
	for _, p := range procs {
		if seen[p.PID] {
			out = append(out, p)
		}
	}
	return out
}
