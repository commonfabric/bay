package docket

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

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

// SetReminders tells the list the conversations that wait on the person,
// the longest wait first, and the time to measure the waits at. It
// reports whether that changed what the list shows.
func (s *Sidebar) SetReminders(reminders []Reminder, now time.Time) bool {
	before := s.remindText()
	s.reminders, s.remindAt = reminders, now
	if s.remindText() == before {
		return false
	}
	s.rebuild()
	return true
}

// remindText says what the list draws of the reminders, to tell when
// that changes.
func (s *Sidebar) remindText() string {
	var b strings.Builder
	for _, r := range s.reminders {
		fmt.Fprintf(&b, "%s %d %s\n", r.Item, r.Level(s.remindAt), WaitText(s.remindAt.Sub(r.Since)))
	}
	return b.String()
}

// shownReminders are the reminders of the items that the hotlist does not
// hold, neither as the item's row nor as the row of one of its bays.
func (s *Sidebar) shownReminders() []Reminder {
	var out []Reminder
	for _, r := range s.reminders {
		pinned := slices.ContainsFunc(s.hotlist, func(name string) bool {
			item, _, _ := strings.Cut(name, " ")
			return item == r.Item
		})
		if !pinned {
			out = append(out, r)
		}
	}
	return out
}

// The names of the hotlist's own row and of its "+N more" row. No item's
// name begins with a control character.
const (
	hotHeadName = "\x01hotlist"
	hotMoreName = "\x01more"
)

// inSection reports whether a row is one of the hotlist's section: its own
// row, a pinned row, a reminder's row or the "+N more" row.
func (r Row) inSection() bool { return r.HotHead || r.HotRow || r.More }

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
// the pinned rows, then the reminders' rows, at most MaxReminders of them
// unless the "+N more" row that follows them is open. A folded section is
// its own row alone. There is no section when it would hold no row.
//
// A pinned or reminder's row is the row of the same name in the tree as it
// would be drawn with every level shown, no filter and no folds, so that
// the hotlist shows what is in it whatever the tree shows. While only the
// items that run are listed, the section holds only those too, and a pinned
// row keeps its number.
func (s *Sidebar) hotSection() []Row {
	reminders := s.shownReminders()
	if len(s.hotlist) == 0 && len(reminders) == 0 {
		return nil
	}
	levels, filter, folded, runsOnly := s.levels, s.filter, s.folded, s.runsOnly
	s.levels, s.filter, s.folded, s.runsOnly = len(levelNames)-1, "", map[string]bool{}, false
	all, _ := s.tree(false)
	s.levels, s.filter, s.folded, s.runsOnly = levels, filter, folded, runsOnly
	find := func(name string) (Row, bool) {
		for _, r := range all {
			if r.Name == name {
				r.Depth, r.HotRow = 0, true
				return r, true
			}
		}
		return Row{}, false
	}
	hides := func(r Row) bool { return s.runsOnly && !s.listsRunning(s.items[r.Name]) }
	var pinned, reminded []Row
	place := 0
	for _, name := range s.hotlist {
		if r, ok := find(name); ok {
			place++
			r.Hot = place
			if !hides(r) {
				pinned = append(pinned, r)
			}
		}
	}
	strongest := 0
	for _, rem := range reminders {
		if r, ok := find(rem.Item); ok && !hides(r) {
			r.Remind, r.Wait = rem.Level(s.remindAt), WaitText(s.remindAt.Sub(rem.Since))
			strongest = max(strongest, r.Remind)
			reminded = append(reminded, r)
		}
	}
	if len(pinned) == 0 && len(reminded) == 0 {
		return nil
	}
	head := Row{Name: hotHeadName, Title: "pinned rows, and conversations that wait on you",
		HotHead: true, Folded: s.folded[hotHeadName], Pinned: len(pinned),
		Reminded: len(reminded), Remind: strongest}
	if head.Folded {
		return []Row{head}
	}
	out := append([]Row{head}, pinned...)
	hidden := len(reminded) - MaxReminders
	if hidden <= 0 {
		return append(out, reminded...)
	}
	if !s.remindOpen {
		reminded = reminded[:MaxReminders]
	}
	out = append(out, reminded...)
	return append(out, Row{Name: hotMoreName, More: true, Hidden: hidden, Folded: !s.remindOpen,
		Title: "Enter or Space shows every reminder, or only the first three"})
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
		s.notice = "the hotlist is already at the end"
		return None
	}
	var above []string
	for k := s.cursor - 1; k >= 0 && len(above) < 2; k-- {
		if s.rows[k].topRow() {
			above = append(above, s.rows[k].Name)
		}
	}
	if len(above) == 0 {
		s.notice = "the hotlist is already at the top"
		return None
	}
	s.hotAfter = ""
	if len(above) == 2 {
		s.hotAfter = above[1]
	}
	s.rebuild()
	return HotlistChanged
}

// toggleReminders shows every reminder, or only the first MaxReminders.
func (s *Sidebar) toggleReminders() {
	s.remindOpen = !s.remindOpen
	s.rebuild()
}

// closeReminders shows only the first MaxReminders reminders again once
// the cursor has left the reminders' rows and their "+N more" row.
func (s *Sidebar) closeReminders() {
	row := s.Current()
	if s.remindOpen && !row.More && !(row.HotRow && row.Remind > 0) {
		s.remindOpen = false
		s.rebuild()
	}
}

// hotCount returns how many pinned rows of the hotlist are drawn.
func (s *Sidebar) hotCount() int {
	n := 0
	for _, r := range s.rows {
		if r.HotRow && r.Hot > 0 {
			n++
		}
	}
	return n
}

// hotRowAt returns the index of pinned row n, or -1.
func (s *Sidebar) hotRowAt(n int) int {
	for k, r := range s.rows {
		if r.HotRow && r.Hot == n {
			return k
		}
	}
	return -1
}

// sectionRow returns the index of the hotlist's own row or of its "+N
// more" row, by name, or -1 when it is not drawn.
func (s *Sidebar) sectionRow(name string) int {
	for k, r := range s.rows {
		if r.Name == name && (r.HotHead || r.More) {
			return k
		}
	}
	return -1
}

// dismissReminder asks the caller to dismiss the reminder of the row
// under the cursor.
func (s *Sidebar) dismissReminder() Action {
	row := s.Current()
	if row.Remind == 0 || row.HotHead {
		s.notice = "d dismisses a reminder (" + RemindMark + "); this row has none"
		return None
	}
	s.dismiss, _, _ = strings.Cut(row.Name, " ")
	return Dismiss
}

// DismissRequest returns the item whose reminder d asks to dismiss.
func (s *Sidebar) DismissRequest() string {
	item := s.dismiss
	s.dismiss = ""
	return item
}

// toggleHot adds the row under the cursor to the end of the hotlist, or
// takes it off.
func (s *Sidebar) toggleHot() Action {
	row := s.Current()
	switch {
	case row.Desk:
		s.notice = "the desk is always at the top; it is not added to the hotlist"
		return None
	case row.HotHead || row.More:
		s.notice = "* adds an item's row to the hotlist; this row is the hotlist's own"
		return None
	case slices.Contains(s.hotlist, row.Name):
		return s.removeHot(row.Name)
	case len(s.hotlist) >= MaxHot:
		s.notice = "the hotlist holds at most nine rows; take one off first"
		return None
	}
	s.hotlist = append(s.hotlist, row.Name)
	s.rebuild()
	s.notice = fmt.Sprintf("%s is hotlist row %d", row.Name, len(s.hotlist))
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
	s.notice = name + " is off the hotlist"
	if !onHot {
		return HotlistChanged
	}
	s.cursor, s.moved = 0, false
	if n := s.hotCount(); n > 0 {
		s.cursor = s.hotRowAt(min(row.Hot, n))
	} else if k := s.sectionRow(hotHeadName); k >= 0 {
		s.cursor = k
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
	s.notice = "this row is not in the hotlist; * adds it"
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

// jumpHot moves the cursor to pinned row n of the hotlist, and unfolds
// the hotlist's section when it is folded. When only the items that run are
// listed and the row's item is not one, all are listed again.
func (s *Sidebar) jumpHot(n int) Action {
	if n > len(s.hotlist) {
		s.notice = fmt.Sprintf("the hotlist has no row %d", n)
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
		s.notice = fmt.Sprintf("the hotlist has no row %d", n)
		return None
	}
	s.cursor = k
	return Show
}

// reorder moves the row under the cursor down or up. In the hotlist it
// changes the row's place there. Elsewhere it asks the caller to move the
// item just after the next shown sibling below it, or just before the next
// one above it, which MoveSibling asks for. A new item with no such sibling
// is placed first or last.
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
	case row.More:
		s.notice = "the \"more\" row stays below the reminders; [ and ] on the hotlist's row move the hotlist"
		return None
	case row.HotRow && row.Hot == 0:
		s.notice = "reminders are in the order they have waited; * pins one"
		return None
	case row.HotRow:
		next := s.cursor + step
		if next < 1 || next >= len(s.rows) || !s.rows[next].HotRow || s.rows[next].Hot == 0 {
			s.notice = "already at the " + map[bool]string{true: "end", false: "start"}[down] + " of the hotlist"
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
	if s.items[row.Name].New() {
		// The item has no shown sibling to pass. Its place is chosen.
		s.sibling = SiblingMove{Item: row.Name, After: down}
		return MoveSibling
	}
	s.notice = row.Name + " is already the " + map[bool]string{true: "last", false: "first"}[down] + " one shown under its parent"
	return None
}

// SiblingRequest returns the move that MoveSibling asks for: the item, the
// docket flag that places it, and the sibling, which is "" when the item is
// placed first or last.
func (s *Sidebar) SiblingRequest() (item, flag, sibling string) {
	m := s.sibling
	s.sibling = SiblingMove{}
	switch {
	case m.Sibling == "" && m.After:
		flag = "--last"
	case m.Sibling == "":
		flag = "--first"
	case m.After:
		flag = "--after"
	default:
		flag = "--before"
	}
	return m.Item, flag, m.Sibling
}
