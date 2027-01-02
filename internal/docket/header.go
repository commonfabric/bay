package docket

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/commonfabric/bay/internal/tmux"
)

// TabFacts is what the header shows about a tab.
type TabFacts struct {
	Name   string // the bay's name, or "" when it has none
	Branch string
	PR     string // the PR's number, or ""
}

// HeaderTab is one tab in the header.
type HeaderTab struct {
	Name  string
	Shown bool // the right side shows this tab
	Waits bool // an agent in it waits for the person
}

// Header is the row at the top of the right side: the item's name, its
// tabs in their order, and the branch and PR of the tab shown.
type Header struct {
	Item   string
	Tabs   []HeaderTab
	Branch string
	PR     string
}

// MaxHeaderTabs is how many tabs a click can tell apart: tmux gives the
// click a name for the tab, which is one letter.
const MaxHeaderTabs = 26

const (
	// headerCut is the fewest columns that the name of a tab that is not
	// shown is cut to, before tabs are left out.
	headerCut = 4
	// headerItemCut is the same for the item's name.
	headerItemCut = 12
	moreLeft      = "‹"
	moreRight     = "›"
)

// headerPart is a piece of the header's left end.
type headerPart struct {
	text  string
	style string
	tab   int // the tab a click on it shows, or -1
}

// The styles of the header, as tmux writes them.
const (
	headerBase  = "fg=colour252,bg=colour236,nobold"
	headerItem  = "fg=colour255,bg=colour236,bold"
	headerTab   = "fg=colour250,bg=colour236,nobold"
	headerShown = "fg=colour255,bg=colour240,bold"
	headerWaits = "fg=colour208,bold"
	headerDim   = "fg=colour245,bg=colour236,nobold"
)

// cutName is name in at most width columns, with "…" when it is cut.
func cutName(name string, width int) string {
	if TextWidth(name) <= width {
		return name
	}
	return clipText(name, max(width-1, 0)) + "…"
}

// parts lays out the item's name in at most item columns, then the tabs
// from first up to last. The name of a tab that is not shown takes at most
// name columns.
func (h Header) parts(item, name, first, last int) []headerPart {
	parts := []headerPart{{" " + cutName(h.Item, item) + " ", headerItem, -1}}
	if first > 0 {
		parts = append(parts, headerPart{moreLeft, headerDim, -1})
	}
	for k := first; k < last; k++ {
		tab, style := h.Tabs[k], headerTab
		text := cutName(tab.Name, name)
		if tab.Shown {
			text, style = tab.Name, headerShown
		}
		if !tab.Waits {
			parts = append(parts, headerPart{" " + text + " ", style, k})
			continue
		}
		parts = append(parts, headerPart{" " + text + " ", style, k},
			headerPart{WaitingMark + " ", style + "," + headerWaits, k})
	}
	if last < len(h.Tabs) {
		parts = append(parts, headerPart{moreRight, headerDim, -1})
	}
	return parts
}

func partsWidth(parts []headerPart) int {
	n := 0
	for _, p := range parts {
		n += TextWidth(p.text)
	}
	return n
}

// layout fits the header into width columns. When it does not fit, the
// branch goes first. Then the names of the tabs that are not shown are cut
// short, the PR goes, and the item's name is cut short. Then tabs are left
// out at the ends, the ones farthest from the tab shown first. The name of
// the tab shown is never cut.
func (h Header) layout(width int) (left []headerPart, right string) {
	pr := ""
	if h.PR != "" {
		pr = "#" + h.PR + " "
	}
	full, all := 1<<20, len(h.Tabs)
	fits := func(parts []headerPart, right string) bool {
		room := width - partsWidth(parts)
		if right != "" {
			room -= TextWidth(right) + 1
		}
		return room >= 0
	}
	if h.Branch != "" {
		right = h.Branch + " "
		if pr != "" {
			right += " " + pr
		}
		if left = h.parts(full, full, 0, all); fits(left, right) {
			return left, right
		}
	}
	if left = h.parts(full, full, 0, all); fits(left, pr) {
		return left, pr
	}
	longest := headerCut
	for _, tab := range h.Tabs {
		longest = max(longest, TextWidth(tab.Name))
	}
	for name := longest; name >= headerCut; name-- {
		if left = h.parts(full, name, 0, all); fits(left, pr) {
			return left, pr
		}
	}
	if left = h.parts(full, headerCut, 0, all); fits(left, "") {
		return left, ""
	}
	first, last := 0, all
	shown := max(0, slices.IndexFunc(h.Tabs, func(t HeaderTab) bool { return t.Shown }))
	for left = h.parts(headerItemCut, headerCut, first, last); !fits(left, "") && last-first > 1; left = h.parts(headerItemCut, headerCut, first, last) {
		if shown-first >= last-1-shown {
			first++
		} else {
			last--
		}
	}
	return left, ""
}

// Format is the header in width columns as a tmux status line. Each tab is
// a range that a click names by a letter, "a" for the first tab.
func (h Header) Format(width int) string {
	left, right := h.layout(width)
	var b strings.Builder
	fmt.Fprintf(&b, "#[%s,fill=colour236]", headerBase)
	for _, p := range left {
		fmt.Fprintf(&b, "#[%s]", p.style)
		if p.tab < 0 || p.tab >= MaxHeaderTabs {
			b.WriteString(tmux.MessageText(p.text))
			continue
		}
		// tmux counts the column after a range as part of it, so the range
		// ends before the space that ends the part.
		fmt.Fprintf(&b, "#[range=user|%c]%s#[norange] ", 'a'+p.tab, tmux.MessageText(strings.TrimSuffix(p.text, " ")))
	}
	if right != "" {
		fmt.Fprintf(&b, "#[%s]#[align=right]%s", headerDim, tmux.MessageText(right))
	}
	return b.String()
}

// tabNames names the item's bays as its tabs, in the order of BayRefs. A tab
// has its bay's own name, which says what the work in it is. A bay without
// a name has its role in the item, or else the name of its repository. A
// later tab whose name is taken gets a number: labs-2.
func tabNames(i Item, facts map[string]TabFacts) []string {
	var names []string
	for _, ref := range i.BayRefs() {
		dock, _, _ := strings.Cut(ref, "/")
		name := cmp.Or(facts[ref].Name, i.Roles[ref], dock)
		unique := name
		for n := 2; slices.Contains(names, unique); n++ {
			unique = fmt.Sprintf("%s-%d", name, n)
		}
		names = append(names, unique)
	}
	return names
}

// Tabs returns, for each item whose tab the right side has shown, the bay
// of the tab it showed last. A tab that is no longer the item's is left out.
func (s *Sidebar) Tabs() map[string]string {
	tabs := map[string]string{}
	for item, ref := range s.tabs {
		if slices.Contains(s.items[item].BayRefs(), ref) {
			tabs[item] = ref
		}
	}
	return tabs
}

// SetTabs gives the list the tabs that an earlier list returned from Tabs.
func (s *Sidebar) SetTabs(tabs map[string]string) {
	for item, ref := range tabs {
		s.tabs[item] = ref
	}
}

// lastTab returns the item's bay whose tab the right side showed last, or
// its first bay. It returns "" for an item with no bay.
func (s *Sidebar) lastTab(item string, refs []string) string {
	if last := s.tabs[item]; slices.Contains(refs, last) && !s.missing[last] {
		return last
	}
	if len(refs) == 0 {
		return ""
	}
	return refs[0]
}

// TabBeside is the tab after the bay's in the item the right side shows, or
// the one before it when the bay's is the last. It returns "" when the item
// has no other tab.
func (s *Sidebar) TabBeside(ref string) string {
	item, _ := s.itemShown()
	refs := item.BayRefs()
	k := slices.Index(refs, ref)
	if k < 0 {
		return ""
	}
	beside := slices.Clone(refs[:k])
	slices.Reverse(beside)
	for _, other := range append(slices.Clone(refs[k+1:]), beside...) {
		if !s.missing[other] {
			return other
		}
	}
	return ""
}

// HasTab reports whether the item the right side shows has the bay as a tab.
func (s *Sidebar) HasTab(ref string) bool {
	item, ok := s.itemShown()
	return ok && slices.Contains(item.BayRefs(), ref) && !s.missing[ref]
}

// SetTab makes the bay the tab that the item on the right side shows.
func (s *Sidebar) SetTab(ref string) {
	if item, ok := s.itemShown(); ok && s.HasTab(ref) {
		s.tabs[item.Name] = ref
	}
}

// itemShown is the item the right side shows, or false when it shows the
// desk or nothing.
func (s *Sidebar) itemShown() (Item, bool) {
	name, _, _ := strings.Cut(s.showing, " ")
	if name == DeskRow {
		return Item{}, false
	}
	item, ok := s.items[name]
	return item, ok
}

// Header is the header for what the right side shows. tab is the bay whose
// window it shows, or "" while it shows a status page. facts has an entry
// for each bay with a worktree.
func (s *Sidebar) Header(tab string, facts map[string]TabFacts) Header {
	item, ok := s.itemShown()
	if !ok {
		if s.showing == DeskRow {
			return Header{Item: OldDeskRow}
		}
		return Header{}
	}
	h := Header{Item: item.Name}
	names, stands := tabNames(item, facts), s.Facts()
	for k, ref := range item.BayRefs() {
		waits := item.Status == "open" && !s.missing[ref] && StandBay(item, ref, stands).Mark == MarkNeedsYou
		h.Tabs = append(h.Tabs, HeaderTab{Name: names[k], Shown: ref == tab, Waits: waits})
		if ref == tab {
			h.Branch, h.PR = facts[ref].Branch, facts[ref].PR
			// A branch that the tab is named after is not said twice.
			if h.Branch == names[k] {
				h.Branch = ""
			}
		}
	}
	return h
}

// HeaderFor is the header for a row that the right side is about to show.
func (s *Sidebar) HeaderFor(row Row, tab string, facts map[string]TabFacts) Header {
	was := s.showing
	s.showing = row.Name
	defer func() { s.showing = was }()
	return s.Header(tab, facts)
}

// WithoutBay is the items with the bay taken off the item that has it.
func WithoutBay(items map[string]Item, ref string) map[string]Item {
	for name, item := range items {
		if !slices.Contains(item.BayRefs(), ref) {
			continue
		}
		items = maps.Clone(items)
		item.Sites = slices.DeleteFunc(slices.Clone(item.Sites), func(site Site) bool { return site.Kind == "bay" && site.Ref == ref })
		items[name] = item
	}
	return items
}

// chooseTab makes the bay that a row's name gives the tab that its item
// shows, when the cursor is on the item's own row.
func (s *Sidebar) chooseTab(name string) {
	item, ref, ok := strings.Cut(name, " ")
	if ok && s.Current().Name == item && slices.Contains(s.items[item].BayRefs(), ref) {
		s.tabs[item] = ref
	}
}

// chooseWaitingTab makes the first bay that needs the person the tab that
// the cursor's item shows, when the cursor is on the item's own row and the
// tab shown last does not need the person.
func (s *Sidebar) chooseWaitingTab() {
	row, first := s.Current(), ""
	item, ok := s.items[row.Name]
	if !ok {
		return
	}
	facts, last := s.Facts(), s.lastTab(row.Name, item.BayRefs())
	for _, ref := range item.BayRefs() {
		if s.missing[ref] || StandBay(item, ref, facts).Mark != MarkNeedsYou {
			continue
		}
		if ref == last {
			return
		}
		if first == "" {
			first = ref
		}
	}
	if first != "" {
		s.tabs[row.Name] = first
	}
}

// SetTabShown tells the list whether the right side shows a bay's window, and
// not a status page.
func (s *Sidebar) SetTabShown(shown bool) { s.tabShown = shown }

// goTab goes to a tab of the item shown: the one that a letter names, as
// Format gives the tabs their letters, or with "<" or ">" the one before or
// after the tab shown. From a status page "<" and ">" go to the tab that was
// shown last. At the first or last tab the tab stays, and a notice says so.
func (s *Sidebar) goTab(key string) Action {
	item, ok := s.itemShown()
	if !ok {
		s.notice = "the right side shows no item with tabs"
		return None
	}
	refs := item.BayRefs()
	if len(refs) == 0 {
		s.notice = item.Name + " has no tab"
		return None
	}
	k := slices.Index(refs, s.lastTab(item.Name, refs))
	switch {
	case key == "<" || key == ">":
		if !s.tabShown {
			break
		}
		if key == "<" {
			k--
		} else {
			k++
		}
		if len(refs) == 1 {
			s.notice = item.Name + " has one tab"
			return None
		}
		if k < 0 {
			s.notice = "this is the first tab"
			return None
		}
		if k == len(refs) {
			s.notice = "this is the last tab"
			return None
		}
	case len(key) == 1 && key[0] >= 'a' && int(key[0]-'a') < len(refs):
		k = int(key[0] - 'a')
	default:
		return None
	}
	// The cursor stays on a main area's row.
	if row := s.Current(); !(row.HotRow && row.Name == item.Name) && s.jump("go to", item.Name) != Show {
		return None
	}
	s.tabs[item.Name] = refs[k]
	return ShowTab
}
