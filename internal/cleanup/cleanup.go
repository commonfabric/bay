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
// that a session can close its own item. It is also how long after a bay
// was given an item it is left alone.
const Wait = 60 * time.Second

// ListWait is how long the bays of an item that the owner closed in the
// list are left alone.
const ListWait = 10 * time.Second

// LookAgain is the least time between two looks at a bay that cleanup kept,
// except for a bay kept for a session that is working or starting, whose
// item was closed in the list, which is looked at in every pass. A look
// runs git status.
const LookAgain = time.Minute

// inList reports whether the owner closed the item in the list.
func inList(item docket.Item) bool {
	return item.ClosedBy != nil && item.ClosedBy.By == "owner" && item.ClosedBy.Via == "list"
}

// Cleaner closes the bays of closed items.
type Cleaner struct {
	Engine *engine.Engine
	System occupant.System
	// Items reads docket's items. A read that fails changes nothing.
	// PassItems, when set, reads them for the start of a pass, and may
	// reuse what an earlier read parsed; the reads before a removal use
	// Items.
	Items     func() (map[string]docket.Item, error)
	PassItems func() (map[string]docket.Item, error)
	Now       func() time.Time
	// Stopping, when set, reports that the monitor is stopping. A pass
	// then begins no further bay. A close of a bay stops at its next look
	// at the bay; the last look is just before the removal is recorded,
	// and a removal that has been recorded is finished.
	Stopping func() bool
	// Change, when set, runs each thing that changes a bay or its record,
	// or does nothing when the monitor is stopping. The monitor finishes
	// what runs in it before it exits, and does not wait for the rest of a
	// pass, which changes no bay.
	Change func(do func())

	pass     *pass              // what this pass has read, for the first look at each bay
	codexCwd map[string]string  // the folder each rollout's session began in
	codexLog map[string]keptLog // what each rollout said when it was last read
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

// wanted reports whether the item's bays are to be closed now: Wait
// after the bay was given the item, and Wait after the item was closed, or
// ListWait when it was closed in the list.
func (c *Cleaner) wanted(item docket.Item, bay *manifest.Bay) bool {
	if item.Status != "closed" || item.Cleanup != "wanted" ||
		c.Now().Sub(time.Unix(bay.ItemSince, 0)) < Wait {
		return false
	}
	wait := Wait
	if inList(item) {
		wait = ListWait
	}
	// The time of closing is in whole seconds, so the close may have been
	// up to a second after it.
	at, err := time.Parse(time.RFC3339, item.ClosedAt)
	return err == nil && c.Now().Sub(at.Add(time.Second)) >= wait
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
	read := c.Items
	if c.PassItems != nil {
		read = c.PassItems
	}
	items, err := read()
	if err != nil {
		return
	}
	m, err := c.Engine.LoadManifest()
	if err != nil {
		return
	}
	c.pass = &pass{}
	defer func() { c.pass = nil }()
	for d := range m.Docks {
		dock := &m.Docks[d]
		for b := range dock.Bays {
			if c.stopping() {
				return
			}
			bay := &dock.Bays[b]
			if manifest.IsHomeBay(bay) {
				continue
			}
			item, ok := find(items, bay.Item)
			switch {
			case bay.Item != "" && ok && c.wanted(item, bay):
				c.closeBay(dock, bay, item)
			case bay.CloseBlocked != nil:
				c.recheck(dock, bay, item)
			}
		}
	}
}

// stopping reports whether the monitor is stopping.
func (c *Cleaner) stopping() bool { return c.Stopping != nil && c.Stopping() }

func (c *Cleaner) change(do func()) {
	if c.Change == nil {
		do()
		return
	}
	c.Change(do)
}

// setBlock records why a bay is kept, or clears the record.
func (c *Cleaner) setBlock(dock *manifest.Dock, bay *manifest.Bay, b *manifest.CloseBlock) {
	c.change(func() { _ = c.Engine.SetCloseBlock(dock.Name, bay.ID, bay.Item, b) })
}

// maxBackoff is the longest time between two checks of a bay that stays
// blocked and has not changed.
const maxBackoff = 15 * time.Minute

// backoff spaces out the looks at one bay, and its checks, which ask the
// remote and GitHub.
type backoff struct {
	state  string // what was true when it was last checked
	wait   time.Duration
	next   time.Time // the next check, when the state is unchanged
	look   time.Time // the next look
	closed string    // the item's time of closing at the last look
}

// closeBay closes one bay of a closed item, or records why it cannot be.
func (c *Cleaner) closeBay(dock *manifest.Dock, bay *manifest.Bay, item docket.Item) {
	key := dock.Name + "/" + bay.ID
	last, waited := c.checks[key]
	if waited && last.closed == item.ClosedAt && bay.CloseBlocked != nil && c.Now().Before(last.look) {
		return
	}
	if c.checks == nil {
		c.checks = map[string]backoff{}
	}
	// Each reason to keep the bay sets when it is looked at next.
	block := func(b *manifest.CloseBlock) {
		next := c.checks[key]
		next.closed, next.look = item.ClosedAt, c.Now().Add(LookAgain)
		if endsSoon(b) && inList(item) {
			next.look = c.Now()
		}
		c.checks[key] = next
		c.setBlock(dock, bay, b)
	}
	if engine.Interrupted(bay) {
		c.finishRemoval(dock, bay, item, block)
		return
	}
	// Whether the bay's panes are its own is asked before what runs in
	// them, and before git and the remote are asked.
	if err := c.Engine.CloseRefused(dock.Name, bay.ID); err != nil {
		if refused := (*engine.NotOwnerError)(nil); errors.As(err, &refused) {
			// What git found before does not hold back the look after
			// the refusal ends.
			c.checks[key] = backoff{}
			block(refused.Block())
			return
		}
	}
	// A bay kept for a session that works or starts is asked about its
	// sessions before git is read, so that git runs only once they stop.
	if bay.CloseBlocked != nil && endsSoon(bay.CloseBlocked) {
		if b := c.sessions(dock, bay, c.pass); b != nil {
			block(b)
			return
		}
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
	// What is cheap to read says whether a bay that was kept has changed.
	// The ignored files are not read for it: that they went is noticed at
	// the next check.
	outcome := outcomeOf(item)
	files, _ := c.Engine.Git.StatusCount(bay.Path)
	state := fmt.Sprint(bay.Path, head, files, item.ClosedAt, outcome)
	if waited && last.state == state && bay.CloseBlocked != nil &&
		bay.CloseBlocked.Kind != manifest.BlockSession && c.Now().Before(last.next) {
		block(bay.CloseBlocked)
		return
	}
	// The sessions are asked first: a working session's files and commits
	// are still changing.
	if b := c.sessions(dock, bay, c.pass); b != nil {
		block(b)
		return
	}
	if b := c.Engine.CheckClose(dock, bay, outcome == "dropped"); b != nil {
		wait := time.Minute
		if waited && last.state == state {
			wait = min(last.wait*2, maxBackoff)
		}
		c.checks[key] = backoff{state: state, wait: wait, next: c.Now().Add(wait)}
		block(b)
		return
	}
	delete(c.checks, key)
	c.close(engine.ItemClose{Dock: dock.Name, Bay: bay.ID, Item: bay.Item, Path: bay.Path, Head: head}, item, block)
}

func outcomeOf(item docket.Item) string {
	if item.Outcome != nil {
		return *item.Outcome
	}
	return ""
}

// close closes a bay that was found to hold nothing, or records why not.
// Everything is read anew, and nothing that this pass read is used.
func (c *Cleaner) close(it engine.ItemClose, item docket.Item, block func(*manifest.CloseBlock)) {
	// The checks before a close can take minutes; a stop asked for
	// meanwhile starts no removal.
	if c.stopping() {
		return
	}
	stopped := false
	it.Still = func(dock *manifest.Dock, bay *manifest.Bay) error {
		// Still is asked again just before the removal is recorded.
		if c.stopping() {
			stopped = true
			return errors.New("the monitor is stopping")
		}
		items, err := c.Items()
		if err != nil {
			return err
		}
		now, ok := find(items, bay.Item)
		// An item that was reopened and closed again may have another
		// outcome, which asks for other checks.
		if !ok || !c.wanted(now, bay) || now.ClosedAt != item.ClosedAt || outcomeOf(now) != outcomeOf(item) {
			stopped = true
			return fmt.Errorf("%s is no longer to be cleaned up", bay.Item)
		}
		if b := c.Sessions(dock, bay); b != nil {
			return &keptBay{b}
		}
		return nil
	}
	var err error // nil too when the monitor is stopping and nothing is done
	c.change(func() { err = c.Engine.CloseForItem(it) })
	// Another monitor may have the bay; it reports what it finds.
	if err == nil || stopped || errors.Is(err, manifest.ErrBayClosing) {
		return
	}
	if kept := (*keptBay)(nil); errors.As(err, &kept) {
		block(kept.block)
		return
	}
	if refused := (*engine.NotOwnerError)(nil); errors.As(err, &refused) {
		block(refused.Block())
		return
	}
	block(&manifest.CloseBlock{Kind: manifest.BlockError, Detail: err.Error()})
}

// finishRemoval closes a bay whose worktree an earlier pass removed after
// every check, and which that pass did not finish closing.
func (c *Cleaner) finishRemoval(dock *manifest.Dock, bay *manifest.Bay, item docket.Item, block func(*manifest.CloseBlock)) {
	if b := c.sessions(dock, bay, c.pass); b != nil {
		block(b)
		return
	}
	if err := c.Engine.Removed(dock, bay); err != nil {
		block(&manifest.CloseBlock{Kind: manifest.BlockError, Detail: err.Error()})
		return
	}
	c.close(engine.ItemClose{Dock: dock.Name, Bay: bay.ID, Item: bay.Item, Path: bay.Path, Gone: true}, item, block)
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
		key := "recheck " + dock.Name + "/" + bay.ID
		if last, ok := c.checks[key]; ok && last.state == bay.Item && c.Now().Before(last.next) {
			return
		}
		if c.checks == nil {
			c.checks = map[string]backoff{}
		}
		c.checks[key] = backoff{state: bay.Item, wait: maxBackoff, next: c.Now().Add(maxBackoff)}
		b := c.Engine.CloseReason(dock, bay)
		if b != nil && b.Kind == manifest.BlockError {
			return
		}
		if b != nil {
			if !b.Same(bay.CloseBlocked) {
				c.setBlock(dock, bay, b)
			}
			return
		}
	}
	c.setBlock(dock, bay, nil)
}
