package docket

import (
	"cmp"
	"fmt"
	"slices"
)

// ByPriority returns the items directly beneath parent, the most important
// first. That is the order Children gives, except that new items come after
// the others, the one that has waited longest first: the list shows them at
// the top, but nobody has chosen that place.
func ByPriority(items map[string]Item, rootOrder []string, parent string) []Item {
	kids := Children(items, rootOrder, parent)
	slices.SortStableFunc(kids, func(a, b Item) int {
		switch {
		case a.New() && b.New():
			return cmp.Or(stamp(a.Unplaced).Compare(stamp(b.Unplaced)), cmp.Compare(a.Name, b.Name))
		case a.New():
			return 1
		case b.New():
			return -1
		}
		return 0
	})
	return kids
}

// Priority says how important an item's work is: its level, its place
// among the items beside it, and its share of the machine.
type Priority struct {
	Item   string `json:"item"`
	ID     string `json:"id"`
	Status string `json:"status"`
	Level  string `json:"level"`
	// Place is the item's place among the open items with the same parent,
	// from 1, and Siblings how many there are, the item included. A closed
	// item has place 0, and so has the root. New items come last.
	Place    int `json:"place"`
	Siblings int `json:"siblings"`
	// New is set while nobody has chosen the item's place.
	New bool `json:"new"`
	// Share is the share of the item, or of the nearest item above it that
	// has one, and ShareFrom names the item it comes from. Share is nil
	// when none has one.
	Share     *float64 `json:"share"`
	ShareFrom string   `json:"share_from"`
	Parents   []string `json:"parents"` // the items above it, nearest first, without the root
}

// PriorityOf works out the priority of the item that name names: by its
// name, an old name of it or its fixed id. rootOrder is what LoadRootOrder
// read.
func PriorityOf(items map[string]Item, rootOrder []string, name string) (Priority, error) {
	item, ok := items[Renamed(name, Renames(items))]
	if !ok {
		for _, i := range items {
			if name != "" && i.ID == name {
				item, ok = i, true
			}
		}
	}
	if !ok {
		return Priority{}, fmt.Errorf("no item named %q", name)
	}
	p := Priority{Item: item.Name, ID: item.ID, Status: item.Status, Level: item.Level, New: item.New(), Parents: []string{}}
	if item.Name != RootItem {
		parent := ""
		if item.Parent != nil {
			parent = *item.Parent
		}
		for _, kid := range ByPriority(items, rootOrder, parent) {
			if kid.Status != "open" {
				continue
			}
			p.Siblings++
			if kid.Name == item.Name {
				p.Place = p.Siblings
			}
		}
	}
	seen := map[string]bool{}
	for at := item; ; {
		if p.Share == nil && at.Share != nil {
			p.Share, p.ShareFrom = at.Share, at.Name
		}
		seen[at.Name] = true
		if at.Parent == nil || *at.Parent == "" || *at.Parent == RootItem {
			return p, nil
		}
		above, ok := items[*at.Parent]
		if !ok {
			return Priority{}, fmt.Errorf("%s is beneath %s, which cannot be found", at.Name, *at.Parent)
		}
		if seen[above.Name] {
			return Priority{}, fmt.Errorf("the items above %s lead back to %s", item.Name, above.Name)
		}
		p.Parents = append(p.Parents, above.Name)
		at = above
	}
}
