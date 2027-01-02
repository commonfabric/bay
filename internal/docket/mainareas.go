package docket

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// Looks is when the person last looked at each item, by the item's fixed
// id, or by its name in a store that keys items by name.
type Looks map[string]time.Time

// LookKey is the key of the item in Looks.
func LookKey(item Item) string {
	if item.ID != "" {
		return item.ID
	}
	return item.Name
}

// forPerson reports whether an entry is counted in a main area's row: an
// open question that is not minor, an open trial, or a major decision made
// without the person and not yet acknowledged.
func forPerson(q Question) bool {
	if !q.Open() {
		return false
	}
	switch q.KindOf() {
	case KindQuestion:
		return !q.CanWait()
	case KindTrial:
		return true
	}
	return q.Major()
}

// entriesForPerson lists the entries that wait for the person on the named
// item and on every front item beneath it, the most urgent first.
func entriesForPerson(items map[string]Item, name string) []raised {
	var out []raised
	for _, item := range items {
		if item.Status != "open" || (item.Name != name && (levelRank(item.Level) != 0 || !under(items, item.Name, name))) {
			continue
		}
		for _, q := range item.Questions {
			if forPerson(q) {
				out = append(out, raised{item, q})
			}
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].item.Name < out[b].item.Name })
	inOrder(out)
	return out
}

// News is what changed on an item and beneath it since the person last
// looked at it.
type News struct {
	Since   time.Time
	entries []raised // the entries that wait for the person and were added since
	closed  []Item   // the items beneath it closed since, except those the person closed in the list
}

// Any reports whether anything changed.
func (n News) Any() bool { return len(n.entries)+len(n.closed) > 0 }

// NewsOf works out what changed on the named item since the person last
// looked at it. An item never looked at has no news.
func NewsOf(items map[string]Item, name string, looks Looks) News {
	n := News{Since: looks[LookKey(items[name])]}
	if n.Since.IsZero() {
		return n
	}
	for _, r := range entriesForPerson(items, name) {
		if addedAt(r.q).After(n.Since) {
			n.entries = append(n.entries, r)
		}
	}
	for _, item := range items {
		if item.Status != "closed" || !stamp(item.ClosedAt).After(n.Since) || closedInList(item) || !under(items, item.Name, name) {
			continue
		}
		n.closed = append(n.closed, item)
	}
	sort.Slice(n.closed, func(a, b int) bool {
		ta, tb := stamp(n.closed[a].ClosedAt), stamp(n.closed[b].ClosedAt)
		if !ta.Equal(tb) {
			return ta.Before(tb)
		}
		return n.closed[a].Name < n.closed[b].Name
	})
	return n
}

// closedInList reports whether the person closed the item in the list.
func closedInList(item Item) bool {
	return item.ClosedBy != nil && item.ClosedBy.By == "owner" && item.ClosedBy.Via == "list"
}

// MaxNews is how many changes a page names before it counts the rest.
const MaxNews = 5

// Text says what changed, in one sentence, and "" when nothing did.
func (n News) Text(now time.Time) string {
	if !n.Any() {
		return ""
	}
	var asked, decided, closed []string
	for _, r := range n.entries {
		if r.q.KindOf() == KindDecision {
			decided = append(decided, r.item.Name+" "+r.q.ID)
		} else {
			asked = append(asked, r.item.Name+" "+r.q.ID)
		}
	}
	for _, item := range n.closed {
		closed = append(closed, item.Name)
	}
	room, left := MaxNews, 0
	var parts []string
	for _, group := range []struct {
		verb  string
		names []string
	}{{"asked", asked}, {"decided without you", decided}, {"closed", closed}} {
		names := group.names[:min(room, len(group.names))]
		room -= len(names)
		left += len(group.names) - len(names)
		if len(names) > 0 {
			parts = append(parts, group.verb+" "+strings.Join(names, ", "))
		}
	}
	text := "Since you last looked, " + lookedText(n.Since, now) + ": " + strings.Join(parts, "; ")
	if left > 0 {
		text += fmt.Sprintf("; and %d more", left)
	}
	return text + "."
}

// lookedText says when the person last looked: "today 09:15", "yesterday
// 16:10", or the date and the time.
func lookedText(at, now time.Time) string {
	at, now = at.Local(), now.Local()
	day := func(t time.Time) string { return t.Format(time.DateOnly) }
	clock := at.Format("15:04")
	switch day(at) {
	case day(now):
		return "today " + clock
	case day(now.AddDate(0, 0, -1)):
		return "yesterday " + clock
	}
	return day(at) + " " + clock
}

// SetLooks tells the list when the person last looked at each item. It
// reports whether that changed what the list shows.
func (s *Sidebar) SetLooks(looks Looks) bool {
	before := s.newsShown()
	s.looks = looks
	s.rebuild()
	return !slices.Equal(before, s.newsShown())
}

// newsShown lists the rows of the main areas that are drawn with a dot.
func (s *Sidebar) newsShown() []string {
	var out []string
	for _, r := range s.rows {
		if r.News {
			out = append(out, rowKey(r))
		}
	}
	return out
}

// LookedAt returns the item that the person looks at while the right side
// shows what it shows now: an area, or an item among the main areas. It
// returns false for any other row, and for the desk.
func (s *Sidebar) LookedAt() (Item, bool) {
	item, ok := s.itemShown()
	if !ok || item.Name == RootItem || roundRowNamed(s.showing) {
		return Item{}, false
	}
	return s.Follows(item.Name)
}

// Follows returns the named item, and whether the view keeps when the
// person last looked at it: it is an area, or among the main areas.
func (s *Sidebar) Follows(name string) (Item, bool) {
	item, ok := s.items[name]
	if !ok || name == RootItem {
		return Item{}, false
	}
	return item, item.Kind == "area" || slices.Contains(s.hotlist, name)
}

// OnMainArea reports whether the cursor is on a main area's row, and
// whether the right side is to show its status page there. It is, until s
// or a tab asks for the window of its bay; that lasts until the cursor
// leaves the row.
func (s *Sidebar) OnMainArea() (on, page bool) {
	row := s.Current()
	return row.HotRow, row.HotRow && s.mainWindow != rowKey(row)
}

// SetMainPage chooses between the status page and the window of the main
// area under the cursor. It reports whether the cursor is on one.
func (s *Sidebar) SetMainPage(page bool) bool {
	row := s.Current()
	if !row.HotRow {
		return false
	}
	s.mainWindow = ""
	if !page {
		s.mainWindow = rowKey(row)
	}
	return true
}

// ChangedMark is drawn after a main area in which something changed since
// the person last looked at it.
const ChangedMark = "•"

// tailSpans draws what follows the name of a main area: how many entries
// wait for the person, "!" when one of them stops all work, and the dot.
func tailSpans(r Row) []Span {
	var spans []Span
	if r.ForYou > 0 {
		spans = append(spans, Span{fmt.Sprint(r.ForYou), "waiting"})
		if r.Stops {
			spans = append(spans, Span{"!", "blocking"})
		}
		spans = append(spans, Span{" for you", "dim"})
	}
	if r.News {
		if len(spans) > 0 {
			spans = append(spans, Span{" ", ""})
		}
		spans = append(spans, Span{ChangedMark, "changed"})
	}
	return spans
}

func spansWidth(spans []Span) int {
	width := 0
	for _, span := range spans {
		width += TextWidth(span.Text)
	}
	return width
}

// mainSpans draws a main area's row in width columns, or as wide as it
// needs when width is 0. The name is shortened to leave room for what
// follows it, which begins in the same column on each row.
func mainSpans(r Row, width int) []Span {
	style := ""
	if r.Area {
		style = "area"
	}
	start := []Span{{"  ", ""}, {fmt.Sprint(r.Hot) + " ", "key"}}
	tail := tailSpans(r)
	if len(tail) == 0 {
		return append(start, Span{r.Name, style})
	}
	room := r.NameWidth
	if width > 0 {
		room = max(1, min(room, width-spansWidth(start)-2-r.TailWidth))
	}
	name := short(r.Name, room)
	pad := strings.Repeat(" ", max(0, room-TextWidth(name))+2)
	return append(append(start, Span{name, style}, Span{pad, ""}), tail...)
}
