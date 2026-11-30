// Package cleanup closes the bays of docket items that were closed. An
// item's bays are closed only when docket marked the item for it.
package cleanup

import (
	"errors"
	"fmt"
	"path/filepath"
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

	codexCwd map[string]string  // the folder each rollout's session began in
	checks   map[string]backoff // for each bay that stays blocked
}

// Data is where a run of bay finds its data.
type Data struct {
	RealHome    string // the user's home, from the user database
	Home        string // $HOME
	XDGDataHome string
	DocketState string
	Manifest    string // the manifest bay uses
	Docket      string // the folder docket's items are read from
}

// Default reports whether bay's and docket's data are the user's own.
// Cleanup runs only then, so that a copy of bay run with other data, or
// with a copy of the real data, cannot act on real items and worktrees.
func Default(d Data) bool {
	if d.RealHome == "" || d.Home == "" {
		return false
	}
	share := filepath.Join(d.RealHome, ".local", "share")
	return filepath.Clean(d.Home) == filepath.Clean(d.RealHome) &&
		(d.XDGDataHome == "" || filepath.Clean(d.XDGDataHome) == share) &&
		(d.DocketState == "" || filepath.Clean(d.DocketState) == filepath.Join(share, "docket")) &&
		samePlace(d.Manifest, filepath.Join(share, "bay", "manifest.json")) &&
		samePlace(d.Docket, filepath.Join(share, "docket"))
}

// samePlace reports whether two paths exist and are the same file.
func samePlace(a, b string) bool {
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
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
	// Config that cannot be read leaves what was read before.
	_ = c.Engine.ReloadConfig()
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
			if manifest.IsHomeBay(bay) {
				continue
			}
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

// maxBackoff is the longest time between two checks of a bay that stays
// blocked and has not changed.
const maxBackoff = 15 * time.Minute

// backoff spaces out the checks of one bay, which ask the remote and
// GitHub.
type backoff struct {
	state string // what was true when it was last checked
	wait  time.Duration
	next  time.Time
}

// closeBay closes one bay of a closed item, or records why it cannot be.
func (c *Cleaner) closeBay(dock *manifest.Dock, bay *manifest.Bay, item docket.Item) {
	block := func(b *manifest.CloseBlock) {
		_ = c.Engine.SetCloseBlock(dock.Name, bay.ID, bay.Item, b)
	}
	// The sessions are asked first: it is the cheaper check, and a
	// working session's files and commits are still changing.
	if b := c.Sessions(dock, bay); b != nil {
		block(b)
		return
	}
	// HEAD is read before the commits are checked, so that a commit made
	// after the check is seen as a change.
	head := ""
	if bay.Type == manifest.BayTypeWorktree {
		var err error
		if head, err = c.Engine.Git.Head(bay.Path); err != nil {
			block(&manifest.CloseBlock{Kind: manifest.BlockError, Detail: err.Error()})
			return
		}
	}
	key := dock.Name + "/" + bay.ID
	files, _ := c.Engine.Git.DirtyFiles(bay.Path)
	outcome := ""
	if item.Outcome != nil {
		outcome = *item.Outcome
	}
	// A failure to read this is found again by CheckClose.
	ignored, _ := c.Engine.Ignored(dock, bay)
	state := fmt.Sprint(bay.Path, head, files, ignored.Count, item.ClosedAt, outcome)
	last, waited := c.checks[key]
	if waited && last.state == state && bay.CloseBlocked != nil &&
		bay.CloseBlocked.Kind != manifest.BlockSession && c.Now().Before(last.next) {
		return
	}
	if b := c.Engine.CheckClose(dock, bay, outcome == "dropped"); b != nil {
		wait := time.Minute
		if waited && last.state == state {
			wait = min(last.wait*2, maxBackoff)
		}
		if c.checks == nil {
			c.checks = map[string]backoff{}
		}
		c.checks[key] = backoff{state, wait, c.Now().Add(wait)}
		block(b)
		return
	}
	delete(c.checks, key)
	stopped := false
	still := func(dock *manifest.Dock, bay *manifest.Bay) error {
		items, err := c.Items()
		if err != nil {
			return err
		}
		now, ok := find(items, bay.Item)
		if !ok || !c.wanted(now) {
			stopped = true
			return fmt.Errorf("%s is no longer to be cleaned up", bay.Item)
		}
		if b := c.Sessions(dock, bay); b != nil {
			return &keptBay{b}
		}
		return nil
	}
	err := c.Engine.CloseForItem(dock.Name, bay.ID, bay.Item, bay.Path, head, still)
	// Another monitor may have the bay; it reports what it finds.
	if err == nil || stopped || errors.Is(err, manifest.ErrBayClosing) {
		return
	}
	if kept := (*keptBay)(nil); errors.As(err, &kept) {
		block(kept.block)
		return
	}
	block(&manifest.CloseBlock{Kind: manifest.BlockError, Detail: err.Error()})
}

// keptBay is a reason found while a bay was being closed.
type keptBay struct{ block *manifest.CloseBlock }

func (k *keptBay) Error() string { return k.block.Short() }

// recheck clears the recorded reason of a bay that cleanup does not want
// to close when the reason no longer holds.
func (c *Cleaner) recheck(dock *manifest.Dock, bay *manifest.Bay, item docket.Item) {
	if item.Status == "closed" && item.Cleanup == "wanted" {
		return // closed too lately to be looked at
	}
	if len(bay.Surfaces) == 0 {
		if b := c.Engine.InspectClose(dock, bay); b != nil && b.Kind != manifest.BlockIgnored {
			return
		}
	}
	_ = c.Engine.SetCloseBlock(dock.Name, bay.ID, bay.Item, nil)
}
