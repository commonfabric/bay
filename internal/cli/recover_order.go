package cli

import (
	"sort"
	"strings"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/engine"
)

// docketArea is the area whose session recovery starts before the other
// areas' sessions.
const docketArea = "docket"

// The tiers of startOrder, first to last.
const (
	tierDocketArea = iota
	tierArea
	tierHotlist
	tierWorking
	tierFront
	tierOtherItem
	tierNoItem
)

// startOrder is the order in which recovery starts agents: the docket
// area's session, the other areas' sessions, the sessions of the items on
// the docket view's hotlist, the conversations that were working, the
// other front items' sessions, the other items' sessions, and last the
// panes of bays with no item. Within a tier, items go in the order of their
// priority in the tree, or of the hotlist.
type startOrder struct {
	items   map[string]docket.Item
	renames map[string]string
	tree    map[string]int // each item's place in the tree by priority, depth first
	hot     map[string]int // each hotlist item's place in the hotlist
}

// newStartOrder reads docket's items and hotlist in stateDir. A state
// that cannot be read gives an order with no items.
func newStartOrder(stateDir string) startOrder {
	if stateDir == "" {
		return orderOf(nil, nil, nil)
	}
	items, err := docket.LoadItems(stateDir)
	if err != nil {
		return orderOf(nil, nil, nil)
	}
	rootOrder, _ := docket.LoadRootOrder(stateDir)
	return orderOf(items, rootOrder, loadHotlist(stateDir))
}

// orderOf returns the order of docket's items, the root's order when
// there is no root item, and the hotlist.
func orderOf(items map[string]docket.Item, rootOrder, hotlist []string) startOrder {
	o := startOrder{items: items, renames: docket.Renames(items), tree: map[string]int{}, hot: map[string]int{}}
	var walk func(parent string)
	walk = func(parent string) {
		for _, kid := range docket.ByPriority(items, rootOrder, parent) {
			o.tree[kid.Name] = len(o.tree)
			walk(kid.Name)
		}
	}
	walk("")
	for i, row := range hotlist {
		// A row is an item's name, or an item's name, a space and a bay.
		name, _, _ := strings.Cut(docket.Renamed(row, o.renames), " ")
		if _, ok := o.hot[name]; !ok {
			o.hot[name] = i
		}
	}
	return o
}

// rank returns start's tier, and its place within the tier.
func (o startOrder) rank(s engine.Start) (tier, place int) {
	if s.Item == "" {
		if s.Working {
			return tierWorking, len(o.tree)
		}
		return tierNoItem, 0
	}
	name := docket.Renamed(s.Item, o.renames)
	item, known := o.items[name]
	place, inTree := o.tree[name]
	if !inTree {
		place = len(o.tree)
	}
	if known && item.Kind == "area" && item.Status == "open" && name != docket.RootItem {
		if name == docketArea {
			return tierDocketArea, place
		}
		return tierArea, place
	}
	if at, hot := o.hot[name]; hot {
		return tierHotlist, at
	}
	if s.Working {
		return tierWorking, place
	}
	if known && item.Status == "open" && item.Level == "front" {
		return tierFront, place
	}
	return tierOtherItem, place
}

// sort orders starts. Starts of the same rank keep their order.
func (o startOrder) sort(starts []engine.Start) {
	sort.SliceStable(starts, func(i, j int) bool {
		ti, pi := o.rank(starts[i])
		tj, pj := o.rank(starts[j])
		if ti != tj {
			return ti < tj
		}
		return pi < pj
	})
}
