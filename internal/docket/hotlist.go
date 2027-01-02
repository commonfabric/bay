package docket

import (
	"fmt"
	"slices"
	"strings"
)

// The main areas are the section of the list that holds the rows the person
// chose, each an area or another item. The code and docket's files call the
// section the hotlist.

// MaxHot is how many rows the hotlist holds.
const MaxHot = 9

// SetHotlist replaces the hotlist: the names of its rows, in order. A name
// with a bay after the item's stands for the item.
func (s *Sidebar) SetHotlist(names []string) {
	s.hotlist = nil
	for _, name := range names {
		if name = itemOfBay(name); !slices.Contains(s.hotlist, name) {
			s.hotlist = append(s.hotlist, name)
		}
	}
	if len(s.hotlist) > MaxHot {
		s.hotlist = s.hotlist[:MaxHot]
	}
	s.rebuild()
}

// Hotlist returns the names of the hotlist's rows, in order.
func (s *Sidebar) Hotlist() []string { return s.hotlist }

// SetHotlistPlace puts the hotlist's section after the item at the top of
// the tree with the given name, and its rows; "" puts it first.
func (s *Sidebar) SetHotlistPlace(after string) {
	s.hotAfter = after
	s.rebuild()
}

// HotlistPlace names the item at the top of the tree that the hotlist's
// section follows, or "" when the section comes first.
func (s *Sidebar) HotlistPlace() string { return s.hotAfter }

// ForgetHotlist moves a row on an old name of an item to the item's name
// now, and takes off the hotlist the rows whose item is closed or no longer
// exists. The place of the
// hotlist's section follows a renamed item too. It reports whether it
// changed either. It takes no row off when there are no items at all.
func (s *Sidebar) ForgetHotlist() bool {
	if len(s.items) == 0 {
		return false
	}
	kept := make([]string, 0, len(s.hotlist))
	for _, name := range s.hotlist {
		if name = Renamed(name, s.renames); s.hotLives(name) {
			kept = append(kept, name)
		}
	}
	after := Renamed(s.hotAfter, s.renames)
	if slices.Equal(kept, s.hotlist) && after == s.hotAfter {
		return false
	}
	s.hotlist, s.hotAfter = kept, after
	s.rebuild()
	return true
}

// hotHeadName is the name of the hotlist's own row. No item's name begins
// with a control character.
const hotHeadName = "\x01hotlist"

// inSection reports whether a row is one of the hotlist's section: its own
// row or a main area's.
func (r Row) inSection() bool { return r.HotHead || r.HotRow }

// topRow reports whether a row is the row of an item or area at the top of
// the tree.
func (r Row) topRow() bool {
	return r.Depth == 0 && r.ofItem() && !r.Desk && !r.inSection()
}

// itemOfBay is the item's name when name is an item's followed by one of its
// bays, dock/bay, and otherwise name.
func itemOfBay(name string) string {
	if item, ref, ok := strings.Cut(name, " "); ok && strings.Contains(ref, "/") {
		return item
	}
	return name
}

// hotLives reports whether a hotlist row can still be drawn: its item is
// open.
func (s *Sidebar) hotLives(name string) bool {
	item, ok := s.items[name]
	return ok && item.Status == "open"
}

// hotSection returns the rows of the hotlist's section: its own row, then
// the main areas' rows. A folded section is its own row alone. There is no
// section when it would hold no row.
//
// A main area's row is the row of the same name in the tree as it would be
// drawn with every level shown, no filter and no folds, so that the section
// shows what is in it whatever the tree shows. While only the items that run
// are listed, the section holds only those too, and a main area keeps its
// number.
func (s *Sidebar) hotSection() []Row {
	if len(s.hotlist) == 0 {
		return nil
	}
	levels, filter, folded, runsOnly := s.levels, s.filter, s.folded, s.runsOnly
	s.levels, s.filter, s.folded, s.runsOnly = len(levelNames)-1, "", map[string]bool{}, false
	all, _ := s.tree(false)
	s.levels, s.filter, s.folded, s.runsOnly = levels, filter, folded, runsOnly
	head := Row{Name: hotHeadName, Title: "the areas you chose, in your order",
		HotHead: true, Folded: s.folded[hotHeadName]}
	// An entry beneath two of the main areas counts once in the head.
	counted := map[string]bool{}
	var rows []Row
	place := 0
	for _, name := range s.hotlist {
		k := slices.IndexFunc(all, func(r Row) bool { return r.Name == name })
		if k < 0 {
			continue
		}
		place++
		r := all[k]
		if s.runsOnly && !s.listsRunning(s.items[r.Name]) {
			continue
		}
		r.Depth, r.HotRow, r.Hot = 0, true, place
		for _, e := range entriesForPerson(s.items, name) {
			r.ForYou++
			r.Stops = r.Stops || e.q.BlocksAll
			if id := e.item.Name + " " + e.q.ID; !counted[id] {
				counted[id] = true
				head.ForYou++
				head.Stops = head.Stops || e.q.BlocksAll
			}
		}
		r.News = NewsOf(s.items, name, s.looks).Any()
		head.News = head.News || r.News
		head.NameWidth = max(head.NameWidth, TextWidth(r.Name))
		head.TailWidth = max(head.TailWidth, spansWidth(tailSpans(r)))
		rows = append(rows, r)
	}
	if len(rows) == 0 {
		return nil
	}
	head.Pinned = len(rows)
	if head.Folded {
		return []Row{head}
	}
	for k := range rows {
		rows[k].NameWidth, rows[k].TailWidth = head.NameWidth, head.TailWidth
	}
	return append([]Row{head}, rows...)
}

// hotPlace is where the hotlist's section goes among the rows of the
// tree: before the first row at the top of the tree whose item comes after
// the item the section follows, in docket's order.
func (s *Sidebar) hotPlace(tree []Row) int {
	if s.hotAfter == "" {
		return 0
	}
	rank := map[string]int{}
	for k, item := range Children(s.items, s.rootOrder, "") {
		rank[item.Name] = k
	}
	after, ok := rank[s.hotAfter]
	if !ok {
		return 0
	}
	for k, r := range tree {
		if r.topRow() && rank[r.Name] > after {
			return k
		}
	}
	return len(tree)
}

// moveSection moves the hotlist's section, from its own row, past the next
// row at the top of the tree below it or above it, and the rows under
// that row.
func (s *Sidebar) moveSection(down bool) Action {
	if down {
		for k := s.cursor + 1; k < len(s.rows); k++ {
			if s.rows[k].topRow() {
				s.hotAfter = s.rows[k].Name
				s.rebuild()
				return HotlistChanged
			}
		}
		s.notice = "the main areas are already at the end"
		return None
	}
	var above []string
	for k := s.cursor - 1; k >= 0 && len(above) < 2; k-- {
		if s.rows[k].topRow() {
			above = append(above, s.rows[k].Name)
		}
	}
	if len(above) == 0 {
		s.notice = "the main areas are already at the top"
		return None
	}
	s.hotAfter = ""
	if len(above) == 2 {
		s.hotAfter = above[1]
	}
	s.rebuild()
	return HotlistChanged
}

// hotCount returns how many main areas are drawn.
func (s *Sidebar) hotCount() int {
	n := 0
	for _, r := range s.rows {
		if r.HotRow {
			n++
		}
	}
	return n
}

// hotRowAt returns the index of main area n, or -1.
func (s *Sidebar) hotRowAt(n int) int {
	for k, r := range s.rows {
		if r.HotRow && r.Hot == n {
			return k
		}
	}
	return -1
}

// toggleHot adds the row under the cursor to the end of the hotlist, or
// takes it off.
func (s *Sidebar) toggleHot() Action {
	row := s.Current()
	switch {
	case row.Desk:
		s.notice = "the desk is always at the top; it is not a main area"
		return None
	case row.HotHead:
		s.notice = "* makes an item a main area; this row is the section's own"
		return None
	case slices.Contains(s.hotlist, row.Name):
		return s.removeHot(row.Name)
	case len(s.hotlist) >= MaxHot:
		s.notice = "there are at most nine main areas; take one off first"
		return None
	}
	s.hotlist = append(s.hotlist, row.Name)
	s.rebuild()
	s.notice = fmt.Sprintf("%s is main area %d", row.Name, len(s.hotlist))
	return HotlistChanged
}

// removeHot takes a row off the hotlist. When the cursor is on that row in
// the hotlist, it goes to the row that takes its place, or the one above
// when it was the last, or to the desk when the hotlist is then empty.
func (s *Sidebar) removeHot(name string) Action {
	row := s.Current()
	onHot := row.HotRow && row.Name == name
	s.hotlist = slices.DeleteFunc(s.hotlist, func(n string) bool { return n == name })
	s.rebuild()
	s.notice = name + " is no longer a main area"
	if !onHot {
		return HotlistChanged
	}
	s.cursor, s.moved = 0, false
	if n := s.hotCount(); n > 0 {
		s.cursor = s.hotRowAt(min(row.Hot, n))
	}
	return HotlistChanged
}

// otherPlace moves the cursor between a row of the hotlist and the same
// row in its area. From the hotlist it brings the row into the list as a
// jump to a mark does, and unfolds the row itself when it is an area, so
// that what is under it is listed below the cursor. Either way it is a
// jump, so typing the quote key twice goes back.
func (s *Sidebar) otherPlace() Action {
	row := s.Current()
	if row.HotRow {
		itemName, _, _ := strings.Cut(row.Name, " ")
		delete(s.folded, itemName)
		return s.jump("o", row.Name)
	}
	if k := s.twinRow(); k >= 0 {
		s.cursor = k
		s.leave(rowKey(row))
		return Show
	}
	s.notice = "this row is not a main area; * adds it"
	return None
}

// twinRow is the index of the row that o goes to from the cursor's row, or
// -1 when o goes nowhere or that row is not in the list, as under a folded
// area or at a level not shown.
func (s *Sidebar) twinRow() int {
	row := s.Current()
	if row.HotRow {
		return s.landing(row.Name)
	}
	return s.rowKeyed(hotPrefix + row.Name)
}

// jumpHot moves the cursor to main area n, and unfolds
// the hotlist's section when it is folded. When only the items that run are
// listed and the row's item is not one, all are listed again.
func (s *Sidebar) jumpHot(n int) Action {
	if n > len(s.hotlist) {
		s.notice = fmt.Sprintf("there is no main area %d", n)
		return None
	}
	if s.folded[hotHeadName] {
		delete(s.folded, hotHeadName)
		s.rebuild()
	}
	k := s.hotRowAt(n)
	if k < 0 && s.runsOnly {
		s.runsOnly = false
		s.notice = allListedNotice
		s.rebuild()
		k = s.hotRowAt(n)
	}
	if k < 0 {
		s.notice = fmt.Sprintf("there is no main area %d", n)
		return None
	}
	s.cursor = k
	return Show
}

// reorder moves the row under the cursor down or up. In the hotlist it
// changes the row's place there. Elsewhere it asks the caller to move the
// item just after the next shown sibling below it, or just before the next
// one above it, which MoveSibling asks for.
func (s *Sidebar) reorder(down bool) Action {
	row := s.Current()
	step := -1
	if down {
		step = 1
	}
	switch {
	case row.Desk:
		s.notice = "the desk has no place to move"
		return None
	case row.HotHead:
		return s.moveSection(down)
	case row.HotRow:
		next := s.cursor + step
		if next < 1 || next >= len(s.rows) || !s.rows[next].HotRow {
			s.notice = "already at the " + map[bool]string{true: "end", false: "start"}[down] + " of the main areas"
			return None
		}
		i, j := slices.Index(s.hotlist, row.Name), slices.Index(s.hotlist, s.rows[next].Name)
		s.hotlist[i], s.hotlist[j] = s.hotlist[j], s.hotlist[i]
		s.rebuild()
		return HotlistChanged
	}
	for k := s.cursor + step; k >= 0 && k < len(s.rows); k += step {
		r := s.rows[k]
		if !r.selectable() {
			continue
		}
		if r.Desk || r.Depth < row.Depth {
			break
		}
		if r.inSection() {
			continue
		}
		if r.Depth == row.Depth && r.ofItem() {
			s.sibling = SiblingMove{Item: row.Name, Sibling: r.Name, After: down}
			return MoveSibling
		}
	}
	s.notice = row.Name + " is already the " + map[bool]string{true: "last", false: "first"}[down] + " one shown under its parent"
	return None
}

// SiblingRequest returns the move that MoveSibling asks for: the item, the
// docket flag that places it, and the sibling.
func (s *Sidebar) SiblingRequest() (item, flag, sibling string) {
	m := s.sibling
	s.sibling = SiblingMove{}
	flag = "--before"
	if m.After {
		flag = "--after"
	}
	return m.Item, flag, m.Sibling
}
