package docket

import (
	"fmt"
	"slices"
	"strings"
)

// gathered is one item's part of the section that holds the decisions of
// every item.
type gathered struct {
	item      Item
	decisions []raised // not major, the oldest first
}

// number writes a number of things in digits: "1 item", "2 items".
func number(n int, thing string) string {
	if n != 1 {
		thing += "s"
	}
	return fmt.Sprintf("%d %s", n, thing)
}

// everyItem lists the items, open and closed, in the order of the tree,
// with the items under each item after it. The root is first, and an item
// that the tree does not reach is last.
func (b *pageBuilder) everyItem() []Item {
	var out []Item
	seen := map[string]bool{}
	add := func(item Item) bool {
		if seen[item.Name] {
			return false
		}
		seen[item.Name] = true
		out = append(out, item)
		return true
	}
	if root, ok := b.src.Items[RootItem]; ok {
		add(root)
	}
	var walk func(parent string)
	walk = func(parent string) {
		for _, item := range Children(b.src.Items, b.src.RootOrder, parent) {
			if add(item) {
				walk(item.Name)
			}
		}
	}
	walk("")
	var left []string
	for name := range b.src.Items {
		if !seen[name] {
			left = append(left, name)
		}
	}
	slices.Sort(left)
	for _, name := range left {
		add(b.src.Items[name])
	}
	return out
}

// majors lists the item's major decisions that are not dismissed.
func majors(item Item) []raised {
	return only(shown(item), Question.Major)
}

// gather lists the items that have decisions to read which are not major:
// the closed items that stay in the list for them, then the open items,
// each in the order of the tree.
func (b *pageBuilder) gather() []gathered {
	var closed, open []gathered
	for _, item := range b.everyItem() {
		if item.Status == "closed" && !item.DecisionsWait() {
			continue
		}
		g := gathered{item: item, decisions: only(shown(item), func(q Question) bool {
			return q.KindOf() == KindDecision && !q.Major()
		})}
		if len(g.decisions) == 0 {
			continue
		}
		inOrder(g.decisions)
		if item.Status == "closed" {
			closed = append(closed, g)
		} else {
			open = append(open, g)
		}
	}
	return append(closed, open...)
}

// acknowledgeAll adds the "Acknowledge" section of the page for the whole
// tree: the major decisions, whole, then how many others the page's last
// section holds, and how many are on closed items that left the list.
func (b *pageBuilder) acknowledgeAll(root Item, major []raised, every []gathered) {
	b.heading("Acknowledge")
	for _, r := range major {
		b.header(r)
		b.whole(r)
	}
	n := 0
	for _, g := range every {
		n += len(g.decisions)
	}
	switch {
	case n > 0:
		b.text("", fmt.Sprintf("%s, not major, in %s, at the end of this page. A goes to the first.",
			number(n, "decision"), number(len(every), "item")))
	case len(major) == 0:
		b.text("dim", "Nothing decided without you waits here.")
	}
	b.minorCount(root)
	old, items := 0, 0
	for _, item := range b.src.Items {
		if left := len(item.Undismissed()); item.Status == "closed" && !item.DecisionsWait() && left > 0 {
			old += left
			items++
		}
	}
	if old > 0 {
		b.text("dim", fmt.Sprintf("Not counted here: %s never dismissed, on %s that left the list before closing kept them there. docket questions --closed lists the items.",
			number(old, "decision"), number(items, "closed item")))
	}
}

// gatheredDecisions adds the last section of the page for the whole tree:
// the decisions of every item that are not major, whole, by item.
func (b *pageBuilder) gatheredDecisions(every []gathered) {
	if len(every) == 0 {
		return
	}
	b.heading("Decided without you, in every item")
	for k, g := range every {
		if k > 0 {
			b.blank()
		}
		text := g.item.Name
		if g.item.Status == "closed" {
			text = ClosedMark + " " + text + " (" + strings.TrimSpace("closed "+closedNote(g.item)) + ")"
		}
		b.text("", fmt.Sprintf("%s: %s. %s.", text, strings.TrimRight(g.item.Title, "."), number(len(g.decisions), "decision")))
		for _, r := range g.decisions {
			b.header(r)
			b.page.Entries[len(b.page.Entries)-1].Gathered = true
			b.whole(r)
		}
	}
}
