package docket

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/commonfabric/bay/internal/headless"
	"github.com/commonfabric/bay/internal/manifest"
)

// DeskRow is the name of the row for the desk, the agent session attached
// to the whole tree. The row stands for the root item, whose site is the
// desk.
const DeskRow = RootItem

// OldDeskRow is the desk row's name in marks saved before the row was the
// root item's.
const OldDeskRow = "the desk"

// deskLabel is how the desk row is shown.
const deskLabel = "the desk"

// Row is one line of the sidebar.
type Row struct {
	Name   string
	Title  string
	Depth  int
	Area   bool
	Folded bool
	Desk   bool
	Level  string
	Mark   Mark // who has the next move on the item; on a bay's row, in the bay, and MarkNoBay when the item is not open
	// Tally is set on an area and on the desk: where the area and the
	// shown items beneath it stand.
	Tally     Tally
	Open      int  // open questions
	Trials    int  // open trials
	Decisions int  // decisions made without the person, not yet dismissed
	Alerts    int  // on the desk, the open alerts about the whole tree
	Problems  int  // on the desk, the problems docket doctor finds in docket's files
	Blocking  bool // an open question or trial holds up all work
	Bays      []string
	Bay       string   // set on a row that stands for one bay of an item with several
	Gone      bool     // none of the row's bays exists
	Waiting   bool     // on a bay's row, the bay waits for the person
	Empty     bool     // an area with no open items at any level
	Age       int      // the item's level of age, 0 to 4
	Inside    int      // a folded area: the items its fold hides, areas not counted
	Hot       int      // the row's place in the hotlist, counted from 1; 0 when it is not in it
	Half      bool     // the item is closed and a bay of it is left
	Closed    bool     // the item is closed and nothing of it is left
	Note      string   // on a half-closed row, why the bay is left; on a closed row, when and how it closed
	Left      string   // on an open item, why its emptied bay could not be closed
	HotRow    bool     // the row is a copy in the hotlist, pinned or a reminder's, not the one in its area
	HotHead   bool     // the hotlist's own row
	Pinned    int      // on the hotlist's own row, how many rows are pinned
	Reminded  int      // on the hotlist's own row, how many reminders it holds
	Remind    int      // the level of the item's reminder, 1 to 3; 0 when it has none. On the hotlist's own row, the strongest
	Wait      string   // on a reminder's row, how long the conversation has waited, as 3h
	More      bool     // the row below the reminders that shows them all, or only the first MaxReminders
	Hidden    int      // on the "+N more" row, how many reminders are past the first MaxReminders
	Label     string   // a bay's row: the name it shows for the bay
	Load      AreaLoad // on an area: its front goals, ideas and paused items, and how many are due for review
	Round     string   // set on a headless round's row: its number, such as r12
	BayRow    string   // on a headless round's row: the row that shows its bay's window, or empty when none does
	review    reviewLine
}

// selectable reports whether the cursor can be on the row. The row that says
// how many more rounds there are is the one it passes over.
func (r Row) selectable() bool { return r.Round != "" || r.review.label.Text == "" }

// foldable reports whether the row folds: an area in the tree, or the
// hotlist's own row.
func (r Row) foldable() bool { return (r.Area || r.HotHead) && !r.HotRow }

// onFoldMark reports whether column, counted from 0, is on the mark before
// the name in text, a foldable row as it is drawn, or on the space after
// that mark.
func onFoldMark(text string, column int) bool {
	rest := strings.TrimLeft(text, " ")
	start := len(text) - len(rest)
	drawn := strings.HasPrefix(rest, FoldOpen) || strings.HasPrefix(rest, FoldFolded)
	return drawn && column >= start && column < start+2
}

// ofItem reports whether the row is an item's own row, and not one for a bay
// or a headless round of the item.
func (r Row) ofItem() bool { return r.Bay == "" && r.Round == "" && r.selectable() }

// roundRowNamed reports whether name is that of a headless round's row.
func roundRowNamed(name string) bool {
	_, id, ok := strings.Cut(name, " ")
	return ok && headless.IsRoundID(id)
}

// Sidebar is the state of the list: which items are shown, and where the
// cursor is. It has no terminal or tmux dependency.
type Sidebar struct {
	unfocused   bool // the keyboard is in another pane
	items       map[string]Item
	renames     map[string]string // each old name of an item, and the item's name now
	rootOrder   []string          // the order of the items at the top of the tree
	hotlist     []string          // the names of the rows in the hotlist, in order
	hotAfter    string            // the item at the top of the tree that the hotlist's section follows; "" when it comes first
	reminders   []Reminder        // the conversations that wait on the person, the longest wait first
	remindAt    time.Time         // the time the waits of the reminders are measured at
	remindOpen  bool              // every reminder is listed, not only the first MaxReminders
	dismiss     string            // the item whose reminder d asks to dismiss
	sibling     SiblingMove
	folded      map[string]bool
	pressed     string          // the key (rowKey) of the row the last mouse press was on; "" when it was on none
	pressedMark bool            // that press was on the mark before the row's name
	levels      int             // 0 front; 1 front and back; 2 every level
	allBays     bool            // every item and area with a bay gets a row for each bay
	saved       map[string]bool // the folds to restore while every area is unfolded; else nil
	filter      string
	typing      bool            // the filter is being typed
	search      string          // the text n and p go to; "" when no search is set
	searching   bool            // the text of a search is being typed
	query       string          // the text typed so far
	origin      string          // the key (rowKey) of the row the cursor was on when the search began
	originFolds map[string]bool // the folds when the search began
	wrapped     string          // "top" or "bottom" when the last search move went past the end of the list
	rows        []Row
	tabShown    bool              // the right side shows a bay's window, and not a status page
	tabs        map[string]string // for each item, the bay whose tab the right side showed last
	marks       map[string]string // for each mark, a letter or digit, the name of its row
	pending     string            // "m", "M" (from the right side) or "'" when the next key names a mark; "x" when it says how an item closes; "S" when it answers whether to start a session; "@", "#" or "%" while a status page sends a name; else ""
	closing     string            // the item x asks to close; else ""
	inspect     BayClose          // the bay InspectBay is about
	bayClose    BayClose          // the bay x or X asks to close; its Ref is "" when none
	dropping    bool              // the reason for dropping closing is being typed
	reason      string            // the reason typed so far
	outcome     string            // "finished" or "dropped", once chosen
	command     bool              // F12 came last: the next key is a command even while a filter is typed
	starting    *startPrompt      // what S asks; nil when it asks nothing
	second      *secondPrompt     // what S asks for a second session; nil when it asks nothing
	startFacts  StartFacts
	startAsk    StartAsk     // what S asks once the branch has been checked
	start       StartRequest // what StartSession asks for
	carryOn     PaneRef      // what CarryOn asks for
	target      string       // the name typed so far of the item a status page asks the list to go to
	treeFrom    string       // the key (rowKey) of the row ! left for the desk; "" when ! did not bring the cursor there
	// jumps are the keys (rowKey) of the rows that jumps left, the oldest
	// first, each once. jumpAt is the place in jumps of the row the cursor
	// is on while , and . walk through them, and len(jumps) when
	// the cursor is not on one of them. walking is set while such a walk
	// moves the cursor, so that the walk does not add to the list.
	jumps      []string
	jumpAt     int
	walking    bool
	back       string                          // the key (rowKey) of the row the cursor left on the last jump
	notice     string                          // what the last key has to tell the user
	missing    map[string]bool                 // the bays, as dock/bay, that do not exist
	waiting    map[string]bool                 // the bays, as dock/bay, whose agent waits for the person
	panes      map[string][]PaneFacts          // the agent panes of each bay, as dock/bay
	busy       map[string]bool                 // the bays, as dock/bay, with an agent in the middle of a turn
	states     map[string]string               // for each bay, as dock/bay, that has one, its lifecycle state word
	reviews    map[string][]reviewLine         // the review lines for each bay, as dock/bay
	ages       map[string]int                  // for each item that shows an age, its level
	blocks     map[string]*manifest.CloseBlock // why bay could not close a bay, as dock/bay
	closedToo  bool                            // items closed lately are listed
	now        func() time.Time                // the time, in a test
	keep       bool                            // the close being asked about keeps the bays
	ignored    []string                        // the open questions and trials it ignores
	details    []string                        // the lines above the foot while a prompt waits
	finish     Finish                          // the bays the finish prompt asks to close
	following  string                          // the item a follow-up is being typed for; else ""
	loses      bool                            // the bay x or X asks to close would lose something, or was not checked
	hidden     bool                            // the caller said last that the list is hidden
	cut        bool                            // the last Render had no room for all of details
	followText string                          // the follow-up's line so far
	footAt     int                             // the foot's line in the last Render
	problems   int                             // the problems docket doctor finds in docket's files
	cursor     int
	showing    string // the name of the row the right side was last asked to show
	moved      bool   // the cursor's row left the list, and the cursor is on another row
	top        int    // first row drawn
	bars       int    // lines of bars the last Render drew
	body       int    // rows the last Render had room for
	scrolled   bool   // the wheel or a click on a fold mark moved the rows since the last key
	inPlace    bool   // a click folded a row since the last key or turn of the wheel: the lines above it stay, with empty lines below the last row
	width      int    // columns the last Render had
	full       int    // columns the last Render had when it was not collapsed
}

// NewSidebar returns a sidebar over items with the cursor on the first row.
func NewSidebar(items map[string]Item) *Sidebar {
	s := &Sidebar{folded: map[string]bool{}, marks: map[string]string{}, tabs: map[string]string{}}
	s.SetItems(items)
	return s
}

// SetMarks replaces the marks: for each mark, the name of its row.
func (s *Sidebar) SetMarks(marks map[string]string) {
	s.marks = map[string]string{}
	for mark, name := range marks {
		s.marks[mark] = name
	}
}

// Marks returns the marks: for each mark, the name of its row.
func (s *Sidebar) Marks() map[string]string { return s.marks }

// ForgetMarks moves a mark on an old name of an item to the item's name
// now, drops the marks whose item is closed or no longer exists, and
// reports whether it changed any. It drops none when there are no items at
// all.
func (s *Sidebar) ForgetMarks() bool {
	changed := false
	if len(s.items) == 0 {
		return false
	}
	for mark, name := range s.marks {
		if now := Renamed(name, s.renames); now != name {
			s.marks[mark], name, changed = now, now, true
		}
		if !markLives(name, s.items) {
			delete(s.marks, mark)
			changed = true
		}
	}
	return changed
}

// markLives reports whether a mark's row can still be reached: it is the
// desk, or its item is open.
func markLives(name string, items map[string]Item) bool {
	if name == DeskRow {
		return true
	}
	itemName, _, _ := strings.Cut(name, " ")
	item, ok := items[itemName]
	return ok && item.Status == "open"
}

// MarkLines lists the marks, one line each: the mark as it is typed to go
// to it, the name of its row, and its item's title.
func MarkLines(marks map[string]string, items map[string]Item) []Line {
	var keys []string
	for mark := range marks {
		keys = append(keys, mark)
	}
	sort.Strings(keys)
	var lines []Line
	for _, mark := range keys {
		name := marks[mark]
		itemName, _, _ := strings.Cut(name, " ")
		title := ""
		switch item, ok := items[itemName]; {
		case name == DeskRow:
		case !ok || item.Status != "open":
			title = "closed or gone"
		default:
			title = item.Title
		}
		shown := name
		if name == DeskRow {
			shown = deskLabel
		}
		spans := []Span{{"  ", ""}, {"'" + mark, "key"}, {"  " + shown, ""}}
		if title != "" {
			spans = append(spans, Span{"  " + title, "dim"})
		}
		lines = append(lines, Line{Spans: spans})
	}
	if len(lines) == 0 {
		lines = []Line{{Spans: []Span{{"  none; m and a letter marks the row under the cursor", "dim"}}}}
	}
	return lines
}

// Notice returns what the last key has to tell the user, or "".
func (s *Sidebar) Notice() string { return s.notice }

// markKey reports whether a key can name a mark: one letter.
func markKey(key string) bool {
	r := []rune(key)
	return len(r) == 1 && unicode.IsLetter(r[0])
}

// digitKey returns the number a key of one digit from 1 to 9 stands for,
// and 0 for any other key.
func digitKey(key string) int {
	if len(key) == 1 && key[0] >= '1' && key[0] <= '9' {
		return int(key[0] - '0')
	}
	return 0
}

// mark applies the key that follows m or '.
func (s *Sidebar) mark(pending, key string) Action {
	switch {
	case pending == "'" && key == "'":
		if s.back == "" {
			s.notice = "no earlier row to return to"
			return None
		}
		if k := s.rowKeyed(s.back); k >= 0 && s.rows[k].HotRow {
			from := rowKey(s.Current())
			s.cursor = k
			s.leave(from)
			return Show
		}
		return s.jump("''", strings.TrimPrefix(s.back, hotPrefix))
	case (pending == "m" || pending == "M") && (digitKey(key) > 0 || key == "0"):
		s.notice = "a digit is a place in the hotlist, not a mark; * adds or removes this row"
		return None
	case pending == "'" && digitKey(key) > 0:
		from := rowKey(s.Current())
		action := s.jumpHot(digitKey(key))
		if action == Show {
			s.leave(from)
		}
		return action
	case !markKey(key):
		return None
	case pending == "m" || pending == "M":
		name := s.Current().Name
		if pending == "M" && s.showing != "" {
			name = s.showing
		}
		if roundRowNamed(name) {
			s.notice = roundRowNotice
			return None
		}
		// Setting a mark on the row that has it takes the mark off.
		if s.marks[key] == name {
			delete(s.marks, key)
			s.notice = "'" + key + " removed"
		} else {
			s.marks[key] = name
			s.notice = "'" + key + " is " + name
		}
		return MarksChanged
	}
	name, ok := s.marks[key]
	if !ok {
		s.notice = "no mark '" + key
		return None
	}
	return s.jump("'"+key, name)
}

// jump moves the cursor to the row with the given name. When the row is
// not in the list it changes as little as brings the row in: it unfolds
// the areas above the row, then shows the row's level, then clears the
// filter, then shows every level. A bay's row that no longer exists
// stands for its item.
func (s *Sidebar) jump(label, name string) Action {
	from := rowKey(s.Current())
	if name == DeskRow {
		s.cursor = 0
		s.leave(from)
		return Show
	}
	itemName, _, _ := strings.Cut(name, " ")
	item, ok := s.items[itemName]
	if !ok || (item.Status != "open" && !s.listsClosed(item)) {
		s.notice = label + ": " + itemName + " is closed or gone"
		return None
	}
	steps := []func(){
		func() {},
		func() {
			for _, name := range s.ancestors(itemName) {
				delete(s.folded, name)
			}
			delete(s.folded, itemName)
		},
		func() {
			if rank := levelRank(item.Level); item.Kind != "area" && item.Status == "open" && rank > s.levels {
				s.levels = rank
				s.notice = "now showing " + levelNames[s.levels]
			}
		},
		func() {
			if s.filter != "" {
				s.filter, s.typing = "", false
				s.notice = "filter cleared"
			}
		},
		func() {
			if s.levels != len(levelNames)-1 {
				s.levels = len(levelNames) - 1
				s.notice = "now showing " + levelNames[s.levels]
			}
		},
	}
	for _, step := range steps {
		step()
		s.rebuild()
		if k := s.landing(name); k >= 0 {
			s.cursor = k
			s.leave(from)
			return Show
		}
	}
	s.notice = label + ": " + itemName + " has nothing to show"
	return None
}

// SetMissing replaces the set of bays, as dock/bay, that do not exist.
func (s *Sidebar) SetMissing(missing map[string]bool) {
	s.missing = missing
	s.rebuild()
}

// SetWaiting tells the list which bays, as dock/bay, have an agent waiting
// for the person, and reports whether that changed anything.
func (s *Sidebar) SetWaiting(waiting map[string]bool) bool {
	if maps.Equal(s.waiting, waiting) {
		return false
	}
	s.waiting = waiting
	s.rebuild()
	return true
}

// SetBusy tells the list which bays, as dock/bay, have an agent in the
// middle of a turn, and reports whether that changed anything.
func (s *Sidebar) SetBusy(busy map[string]bool) bool {
	if maps.Equal(s.busy, busy) {
		return false
	}
	s.busy = busy
	s.rebuild()
	return true
}

// SetPanes tells the list what is known about the agent panes of each
// bay, keyed by dock/bay. It reports whether that changed anything.
func (s *Sidebar) SetPanes(panes map[string][]PaneFacts) bool {
	if maps.EqualFunc(s.panes, panes, slices.Equal) {
		return false
	}
	s.panes = panes
	s.rebuild()
	return true
}

// SetStates tells the list each bay's lifecycle state word, keyed by
// dock/bay. It reports whether that changed what the list shows.
func (s *Sidebar) SetStates(states map[string]string) bool {
	if maps.Equal(s.states, states) {
		return false
	}
	s.states = states
	s.rebuild()
	return true
}

// SetProblems tells the list how many problems docket doctor finds in
// docket's files. The desk's row shows the number. It reports whether
// that changed what the list shows.
func (s *Sidebar) SetProblems(n int) bool {
	if s.problems == n {
		return false
	}
	s.problems = n
	s.rebuild()
	return true
}

// SetAges tells the list the level of age of each item that shows one. It
// reports whether that changed what the list shows.
func (s *Sidebar) SetAges(ages map[string]int) bool {
	if maps.Equal(s.ages, ages) {
		return false
	}
	s.ages = ages
	s.rebuild()
	return true
}

// Facts returns what the list knows about the bays.
func (s *Sidebar) Facts() Facts {
	return Facts{States: s.states, Waiting: s.waiting, Busy: s.busy, Missing: s.missing, Blocks: s.blocks, Panes: s.panes}
}

// SetItems replaces the items. The cursor stays on the row it was on when
// that row is still shown.
// The list's state that names rows follows an item that docket renamed:
// the folds, the row the right side shows, the row to jump back to, and the
// cursor. The marks and the hotlist follow it in ForgetMarks and
// ForgetHotlist, which report the change so that it is saved.
func (s *Sidebar) SetItems(items map[string]Item) {
	s.items = items
	s.renames = Renames(items)
	s.folded = renamedKeys(s.folded, s.renames)
	s.saved = renamedKeys(s.saved, s.renames)
	s.showing = Renamed(s.showing, s.renames)
	s.back = renamedRowKey(s.back, s.renames)
	s.rebuild()
}

// renamedKeys returns folds with each row name that is an old item name
// replaced by the item's name now. A nil map stays nil.
func renamedKeys(folds map[string]bool, renames map[string]string) map[string]bool {
	if folds == nil || len(renames) == 0 {
		return folds
	}
	out := make(map[string]bool, len(folds))
	for name, folded := range folds {
		out[Renamed(name, renames)] = folded
	}
	return out
}

// renamedRowKey is Renamed for a row's key, which may start with hotPrefix.
func renamedRowKey(key string, renames map[string]string) string {
	if rest, ok := strings.CutPrefix(key, hotPrefix); ok {
		return hotPrefix + Renamed(rest, renames)
	}
	return Renamed(key, renames)
}

// SetRootOrder sets the order of the items at the top of the tree.
func (s *Sidebar) SetRootOrder(order []string) {
	s.rootOrder = order
	s.rebuild()
}

// shown reports whether an item is listed: it is open and at one of the
// levels shown. A filter keeps, of those, the items whose name, title or
// bays contain it, and every item of an area whose name or title contains
// it; inArea says the item is in such an area.
func (s *Sidebar) shown(item Item, inArea bool) bool {
	if item.Status == "closed" {
		// A half-closed item is listed whatever its level.
		return s.listsClosed(item) && (s.filter == "" || inArea || s.matches(item))
	}
	if item.Status != "open" || levelRank(item.Level) > s.levels {
		return false
	}
	return s.filter == "" || inArea || s.matches(item)
}

// matches reports whether the filter is in the item's name, title or bays.
func (s *Sidebar) matches(item Item) bool {
	text := strings.ToLower(item.Name + " " + item.Title + " " + strings.Join(item.BayRefs(), " "))
	return strings.Contains(text, strings.ToLower(s.filter))
}

// levelRank orders the levels by which setting of Sidebar.levels shows
// them: front 0, paused and back 1, idea, shelved and any other value 2.
func levelRank(level string) int {
	switch level {
	case "front", "":
		return 0
	case LevelPaused, "back":
		return 1
	}
	return 2
}

// levelNames says which levels each setting of Sidebar.levels shows.
var levelNames = []string{"front", "front + paused + back", "every level"}

// CollapsedWidth is the width of the sidebar's pane while it is collapsed.
// A pane narrower than CollapsedBelow is drawn as collapsed.
const (
	CollapsedWidth = 2
	CollapsedBelow = 10
)

// rebuild recomputes the rows. An area is shown when an item beneath it is
// shown. A filter searches the levels shown and ignores folds.
func (s *Sidebar) rebuild() {
	current := ""
	if s.cursor < len(s.rows) {
		current = renamedRowKey(rowKey(s.rows[s.cursor]), s.renames)
	}
	hot := s.hotSection()
	tree, tally := s.tree(true)
	// The desk row stands for the root item: its own entries, the alerts
	// about the whole tree, and where every shown item stands.
	root := s.items[RootItem]
	alerts := len(root.OpenEntries(KindAlert))
	own := Stand(root, s.Facts())
	if own.Mark == MarkNeedsYou {
		tally.Add(own)
	}
	rows := []Row{{Name: DeskRow, Title: "ask about and reorganize the tree", Desk: true,
		Mark: own.Mark, Open: own.Questions, Trials: own.Trials, Decisions: own.Decisions,
		Alerts: alerts, Problems: s.problems, Tally: tally}}
	place := map[string]int{}
	for _, r := range hot {
		if r.Hot > 0 {
			place[r.Name] = r.Hot
		}
	}
	remind := map[string]Reminder{}
	for _, r := range s.shownReminders() {
		remind[r.Item] = r
	}
	for k := range tree {
		tree[k].Hot = place[tree[k].Name]
		if r, ok := remind[tree[k].Name]; ok && tree[k].Bay == "" {
			tree[k].Remind, tree[k].Wait = r.Level(s.remindAt), WaitText(s.remindAt.Sub(r.Since))
		}
	}
	rows = append(rows, s.reviewRows(root, root.BayRefs(), 0)...)
	split := s.hotPlace(tree)
	rows = append(rows, tree[:split]...)
	rows = append(rows, hot...)
	s.rows = append(rows, tree[split:]...)
	// The cursor stays on its row. When that row has left the list the
	// cursor goes to the row the right side shows. When that has left
	// too, the cursor goes to the first item a filter lists, or else to
	// the first row, and returns to the shown row when it is listed again.
	shown := s.rowNamed(s.showing)
	if k := s.rowKeyed(current); k >= 0 && !(s.moved && shown >= 0) {
		s.cursor = k
		return
	}
	if shown >= 0 {
		s.cursor, s.moved = shown, false
		return
	}
	// With no filter the cursor stays at its place in the list, on the
	// row that followed the one that left.
	s.moved = true
	at := s.cursor
	s.cursor = 0
	if s.filter != "" {
		s.moveToItem(1)
	} else if current != "" {
		at = min(at, len(s.rows)-1)
		if k := s.selectableFrom(at, 1); k >= 0 {
			s.cursor = k
		} else {
			s.cursor = s.selectableFrom(at, -1)
		}
	}
}

// tree returns the rows of the items under their areas, as the filter,
// the levels and the folds show them.
func (s *Sidebar) tree(withReviews bool) ([]Row, Tally) {
	facts := s.Facts()
	loads := AreaLoads(s.items, facts, s.remindAt)
	var walk func(parent string, depth int, inArea bool) ([]Row, Tally)
	walk = func(parent string, depth int, inArea bool) ([]Row, Tally) {
		var out []Row
		var tally Tally
		for _, item := range Children(s.items, s.rootOrder, parent) {
			inArea := inArea || (item.Kind == "area" && s.filter != "" && s.matches(item))
			below, belowTally := walk(item.Name, depth+1, inArea)
			if item.Kind == "area" {
				bays := item.BayRefs()
				// An area counts itself when it has a bay or an entry of
				// its own.
				own := Stand(item, facts)
				areaTally := belowTally
				if own.Mark != MarkNoBay {
					areaTally.Add(own)
				}
				// The area's own mark and entries are on its row beside
				// the token for everything in it.
				row := Row{Name: item.Name, Title: item.Title, Depth: depth, Area: true, Bays: bays,
					Mark: own.Mark, Open: own.Questions, Trials: own.Trials, Decisions: own.Decisions,
					Tally: areaTally, Load: loads[item.Name]}
				s.markClosed(&row, item)
				if len(below) == 0 {
					// An open area at a level shown is listed whatever is
					// beneath it. It is marked empty when it has no open
					// items at any level, and can then be closed.
					if !s.shown(item, inArea) {
						continue
					}
					row.Empty = item.Status == "open" && len(openBeneath(s.items, s.rootOrder, item.Name)) == 0
				}
				var reviews []Row
				if withReviews {
					reviews = s.reviewRows(item, bays, depth)
				}
				row.Folded = s.folded[item.Name] && s.filter == ""
				if row.Folded {
					for _, r := range below {
						if !r.Area && r.ofItem() {
							row.Inside++
						}
					}
				}
				out = append(out, row)
				if s.allBays || (row.Half && len(bays) > 1) {
					out = append(out, s.bayRows(item, depth)...)
				}
				if !row.Folded {
					out = append(out, reviews...)
					out = append(out, below...)
				}
				tally.Merge(areaTally)
				continue
			}
			if s.shown(item, inArea) {
				bays := item.BayRefs()
				gone := len(bays) > 0
				for _, ref := range bays {
					gone = gone && s.missing[ref]
				}
				stand := Stand(item, facts)
				row := Row{Name: item.Name, Title: item.Title, Depth: depth,
					Level: item.Level, Mark: stand.Mark, Open: stand.Questions,
					Trials: stand.Trials, Decisions: stand.Decisions, Blocking: stand.Blocking,
					Bays: bays, Gone: gone, Age: s.ages[item.Name]}
				s.markClosed(&row, item)
				out = append(out, row)
				if len(bays) > 1 || s.allBays {
					out = append(out, s.bayRows(item, depth)...)
				}
				if withReviews {
					out = append(out, s.reviewRows(item, bays, depth)...)
				}
				if item.Status == "open" || stand.Mark == MarkNeedsYou {
					tally.Add(stand)
				}
				tally.AddAge(s.ages[item.Name])
			}
			out = append(out, below...)
			tally.Merge(belowTally)
		}
		return out, tally
	}
	return walk("", 0, false)
}

// deeperLevel is the level Deeper moves an item to from each level:
// front work is paused, and paused work becomes an idea. An item still on
// back or shelved, the levels from before paused and idea, moves to the
// one of those two shown with it.
var deeperLevel = map[string]string{
	"front": LevelPaused, "": LevelPaused, LevelPaused: LevelIdea, "back": LevelPaused, "shelved": LevelIdea,
}

// LevelChange returns the item under the cursor and the level that Deeper
// or Nearer moves it to. Nearer moves an item on any other level to the
// front. ok is false on the desk, on an area, and when the item is already
// at the last level in that direction.
func (s *Sidebar) LevelChange(action Action) (item, level string, ok bool) {
	row := s.Current()
	if _, closed := s.closedRow(); row.Desk || row.Area || closed {
		return "", "", false
	}
	item, _, _ = strings.Cut(row.Name, " ")
	now := s.items[item].Level
	if action == Deeper {
		level, ok = deeperLevel[now]
		return item, level, ok
	}
	if now == "front" || now == "" {
		return item, "", false
	}
	return item, "front", true
}

// rowNamed returns the index of the row with the given name, or -1.
// A row of the hotlist is not found by this: it has the name of the row
// in its area.
func (s *Sidebar) rowNamed(name string) int {
	for k, r := range s.rows {
		if r.Name == name && !r.HotRow && r.selectable() {
			return k
		}
	}
	return -1
}

// landing returns the index of the row a jump to the given name goes to in
// the list as it is drawn: the row of that name, or for a bay that has no
// row of its own, its item's row. It returns -1 when neither is drawn.
func (s *Sidebar) landing(name string) int {
	if k := s.rowNamed(name); k >= 0 {
		return k
	}
	itemName, _, _ := strings.Cut(name, " ")
	return s.rowNamed(itemName)
}

// hotPrefix starts the key of a row in the hotlist.
const hotPrefix = "\x00"

// rowKey names a row so that the row in the hotlist and the one in its
// area differ.
func rowKey(r Row) string {
	if r.HotRow {
		return hotPrefix + r.Name
	}
	return r.Name
}

// rowKeyed returns the index of the row with the given key, or -1.
func (s *Sidebar) rowKeyed(key string) int {
	for k, r := range s.rows {
		if r.selectable() && rowKey(r) == key {
			return k
		}
	}
	return -1
}

// ShownKey names the row the right side was last asked to show, for
// ReturnTo after the list starts again. It is "" before any row is shown.
func (s *Sidebar) ShownKey() string {
	if s.showing == "" {
		return ""
	}
	return rowKey(s.Current())
}

// ReturnTo puts the cursor on the row with the key ShownKey gave, and
// records that the right side shows it. A row that is not in the list is
// brought in: its level is shown. It reports whether the row could be
// reached; a row whose item is closed or gone cannot.
func (s *Sidebar) ReturnTo(key string) bool {
	k := s.rowKeyed(key)
	if key != "" && k < 0 && !strings.HasPrefix(key, hotPrefix) {
		// The row is not in the list as it starts, as when its level is
		// not shown. It is brought in as a jump brings a row in, without
		// counting as a jump.
		back := s.back
		s.walking = true
		if s.jump("", key) == Show {
			k = s.cursor
		}
		s.walking, s.back, s.notice = false, back, ""
	}
	if key == "" || k < 0 {
		return false
	}
	s.cursor = k
	s.showing, s.moved = s.Shown().Name, false
	return true
}

// did does what every action shares, and drops a show the row cannot
// give.
func (s *Sidebar) did(action Action) Action {
	// Once the cursor has left the desk's row, ! no longer has a row to
	// return to.
	if s.treeFrom != "" && !s.Current().Desk {
		s.treeFrom = ""
	}
	s.closeReminders()
	// The hotlist's own row and its "+N more" row have nothing to show:
	// the right side stays as it is.
	if row := s.Current(); (action == Show || action == ShowAndFocus) && (row.HotHead || row.More) {
		return None
	}
	// The person chose the cursor's row, so the cursor stays on it.
	if action == Show || action == ShowAndFocus {
		s.moved = false
	}
	return action
}

// Showed records that the right side now shows the row Shown returns. The
// caller calls it once the right side has changed, so the list knows only
// what the right side shows, not what it was asked to show.
func (s *Sidebar) Showed() {
	row := s.Shown()
	s.showing, s.moved = row.Name, false
	if item, ok := s.itemShown(); ok && len(row.Bays) > 0 && row.Round == "" {
		s.tabs[item.Name] = row.Bays[0]
	}
}

// ShowsOther returns the name of the row the right side shows when that is
// not the row the cursor is on, and "" when the two agree. The hotlist's
// own row and its "+N more" row show nothing of their own, so the right
// side does not disagree with them.
func (s *Sidebar) ShowsOther() string {
	if s.showing == "" || len(s.rows) == 0 {
		return ""
	}
	if row := s.Current(); row.HotHead || row.More || s.Shown().Name == s.showing {
		return ""
	}
	return s.showing
}

// Showing returns the name of the row the right side shows, and "" before
// any row is shown.
func (s *Sidebar) Showing() string { return s.showing }

// Collapsed reports whether the last Render drew the sidebar collapsed.
func (s *Sidebar) Collapsed() bool { return s.width > 0 && s.width < CollapsedBelow }

// FullWidth is the width to give the sidebar when it is expanded: the
// width it last had while not collapsed, or SidebarWidth.
func (s *Sidebar) FullWidth() int {
	if s.full >= CollapsedBelow {
		return s.full
	}
	return SidebarWidth
}

// Items returns the items the list was last given.
func (s *Sidebar) Items() map[string]Item { return s.items }

// Rows returns the rows in display order.
func (s *Sidebar) Rows() []Row { return s.rows }

// Current returns the row under the cursor.
func (s *Sidebar) Current() Row { return s.rows[s.cursor] }

// Shown returns the row the right side shows for the row under the
// cursor. For an area with a bay of its own that is the area as a row for
// that bay. For an item with more than one bay it is the item with no
// bay, which shows its status page: each bay's own row shows that bay's
// window. For any other row it is the row under the cursor; an area with
// no bay shows its status page.
func (s *Sidebar) Shown() Row {
	row := s.rows[s.cursor]
	if row.Area && len(row.Bays) > 0 {
		return Row{Name: row.Name, Title: row.Title, Bays: []string{s.lastTab(row.Name, row.Bays)}}
	}
	if row.severalBays() {
		row.Bays = []string{s.lastTab(row.Name, row.Bays)}
	}
	return row
}

// severalBays reports whether the row is an item's own row and the item
// has more than one bay.
func (r Row) severalBays() bool {
	return !r.Area && !r.Desk && r.Bay == "" && len(r.Bays) > 1
}

// Action is what the caller must do after a key.
type Action int

const (
	// None needs nothing beyond a redraw.
	None Action = iota
	// Show displays the current row's session beside the sidebar.
	Show
	// ShowAndFocus displays it and moves the keyboard focus to it.
	ShowAndFocus
	// Quit asks the caller to take the terminal out of the view.
	Quit
	// Help asks the caller to show KeysHelp.
	Help
	// State asks the caller to switch the right side between the status
	// page of the current row and the row's window.
	State
	// Window asks the caller to show the current row's window in place
	// of its status page, and to move the keyboard there.
	Window
	// ShowTab asks the caller to show the current row's window in place of
	// its status page. The keyboard stays where it is.
	ShowTab
	// StatusOf asks the caller to show the current row's status page in place
	// of its window.
	StatusOf
	// Collapse asks the caller to shrink the sidebar to CollapsedWidth.
	Collapse
	// Expand asks the caller to give the sidebar the width FullWidth.
	Expand
	// MarksChanged asks the caller to save the marks.
	MarksChanged
	// HotlistChanged asks the caller to save the hotlist.
	HotlistChanged
	// MoveSibling asks the caller to move an item among its siblings.
	// SiblingRequest names it.
	MoveSibling
	// Deeper and Nearer ask the caller to move the item under the cursor
	// away from the front (front to paused, paused to idea) or to it.
	// LevelChange names the item and its new level.
	Deeper
	Nearer
	// ResetWidth asks the caller to give the sidebar the width
	// SidebarWidth.
	ResetWidth
	// CloseItem asks the caller to close an item. CloseRequest names it.
	CloseItem
	// CloseBay asks the caller to close a bay, or to take a bay that no
	// longer exists off its item. BayCloseRequest says which.
	CloseBay
	// InspectBay asks the caller what closing the bay of BayAsked loses,
	// and to pass that to AskBayClose.
	InspectBay
	// ShowOpenEntries asks the caller to show the ClosingPage of the item
	// Asked names, while the list asks whether to close it.
	ShowOpenEntries
	// InspectFinish asks the caller what is left in the bays of the
	// half-closed item under the cursor, for AskFinish.
	InspectFinish
	// FinishClose asks the caller to close the bays FinishRequest names.
	FinishClose
	// Reopen asks the caller to reopen the item ReopenRequest names.
	Reopen
	// FollowUp asks the caller to make the item FollowUpRequest describes.
	FollowUp
	// StartSession asks the caller to start a session for an item.
	// StartRequest names it.
	StartSession
	// CheckBranch asks the caller to find out whether the branch of
	// StartAsk holds work that is not merged, and to call BranchChecked.
	CheckBranch
	// EditOpening asks the caller to have the person edit the opening of the
	// second session that EditRequest names, and to call OpeningEdited.
	EditOpening
	// CarryOn asks the caller to carry on the session that CarryOnRequest
	// names under another login.
	CarryOn
	// Dismiss asks the caller to dismiss the reminder of the item that
	// DismissRequest names.
	Dismiss
)

// SiblingMove is a move of an item to just before or just after a sibling.
type SiblingMove struct {
	Item, Sibling string
	After         bool
}

// BayClose is a bay that x or X asks to close.
type BayClose struct {
	Item  string // the item that lists the bay
	Ref   string // the bay, as dock/bay
	Gone  bool   // the bay no longer exists: take it off the item
	Force bool   // asked with X
	// Snapshot names the content the bay had when the person was asked.
	Snapshot string
}

// move steps the cursor to the next selectable row in the given direction.
func (s *Sidebar) move(delta int) bool {
	k := s.selectableFrom(s.cursor+delta, delta)
	if k < 0 {
		return false
	}
	s.cursor = k
	return true
}

func (s *Sidebar) selectableFrom(at, dir int) int {
	for k := at; k >= 0 && k < len(s.rows); k += dir {
		if s.rows[k].selectable() {
			return k
		}
	}
	return -1
}

// bayRows returns a row for each of item's bays, one level deeper. On an
// open item each bay's row has its own mark, and counts the questions and
// trials the bay asked.
func (s *Sidebar) bayRows(item Item, depth int) []Row {
	facts := s.Facts()
	var rows []Row
	for _, ref := range item.BayRefs() {
		row := Row{Name: item.Name + " " + ref, Title: item.Title,
			Depth: depth + 1, Bays: []string{ref}, Bay: ref, Label: item.BayLabel(ref),
			Gone: s.missing[ref]}
		if item.Status == "open" && !row.Gone {
			stand := StandBay(item, ref, facts)
			row.Mark, row.Open, row.Trials, row.Blocking = stand.Mark, stand.Questions, stand.Trials, stand.Blocking
			row.Waiting = stand.Mark == MarkNeedsYou
		}
		rows = append(rows, row)
	}
	return rows
}

// listsBays reports whether the item row at k is followed by a row for
// each of its bays.
func (s *Sidebar) listsBays(k int) bool {
	r := s.rows[k]
	return !r.Area && r.Bay == "" && len(r.Bays) > 0 && k+1 < len(s.rows) && s.rows[k+1].Bay != ""
}

// moveToItem moves the cursor to the next row in the direction of delta
// that is neither an area nor an item followed by a row for each of its
// bays, and reports whether there was one.
func (s *Sidebar) moveToItem(delta int) bool {
	for k := s.cursor + delta; k >= 0 && k < len(s.rows); k += delta {
		if s.rows[k].selectable() && s.rows[k].Round == "" && !s.rows[k].Area && !s.listsBays(k) {
			s.cursor = k
			return true
		}
	}
	return false
}

// moveToWaiting moves the cursor to the next row, after the cursor's and
// wrapping to the first, that needs the person and that n would stop
// on. It reports whether there is one.
func (s *Sidebar) moveToWaiting() bool {
	for i := 1; i <= len(s.rows); i++ {
		k := (s.cursor + i) % len(s.rows)
		r := s.rows[k]
		// An item that lists its bays is passed over when one of the
		// bays waits: the bay's own row is the place to go.
		// An area or the desk is a stop when it needs the person on
		// its own account, not for what is beneath it.
		item := r.Bay == "" && r.Mark == MarkNeedsYou && !s.bayRowWaits(k)
		if item || (r.Bay != "" && r.Waiting) {
			s.cursor = k
			return true
		}
	}
	return false
}

// moveToAged moves the cursor to the next item, after the cursor's and
// wrapping to the first, that shows an age. An item in the hotlist is a
// stop only in its area. An area that is folded over such an item is a
// stop. It reports whether there is a stop.
func (s *Sidebar) moveToAged() bool {
	for i := 1; i <= len(s.rows); i++ {
		k := (s.cursor + i) % len(s.rows)
		r := s.rows[k]
		if r.HotRow || r.Bay != "" {
			continue
		}
		if r.Age > 0 || (r.Area && r.Folded && r.Tally.Aged > 0) {
			s.cursor = k
			return true
		}
	}
	return false
}

// MaxJumps is how many rows the jump list keeps.
const MaxJumps = 30

// leave records that a jump has left the row with the given key. The row
// is the one ” goes back to, and it joins the end of the jump list.
func (s *Sidebar) leave(from string) {
	s.back = from
	if s.walking {
		return
	}
	s.jumps = append(slices.DeleteFunc(s.jumps, func(k string) bool { return k == from }), from)
	if len(s.jumps) > MaxJumps {
		s.jumps = s.jumps[len(s.jumps)-MaxJumps:]
	}
	s.jumpAt = len(s.jumps)
}

// walkJumps moves the cursor back (dir -1) or forward (dir 1) through the
// rows that jumps left, as Ctrl-o and Ctrl-i do in vim. The first step
// back adds the row the cursor is on, so that stepping forward returns to
// it. A row that has left the tree is passed over. The walk does not
// change the list; the next jump adds to its end.
func (s *Sidebar) walkJumps(dir int) Action {
	here := rowKey(s.Current())
	if s.jumpAt >= len(s.jumps) {
		if dir > 0 || len(s.jumps) == 0 {
			s.notice = "no later jump"
			if dir < 0 {
				s.notice = "no earlier jump"
			}
			return None
		}
		// The cursor is on no row of the list: it joins the end.
		s.jumps = append(slices.DeleteFunc(s.jumps, func(k string) bool { return k == here }), here)
		s.jumpAt = len(s.jumps) - 1
	}
	s.walking = true
	defer func() { s.walking = false }()
	for at := s.jumpAt + dir; at >= 0 && at < len(s.jumps); at += dir {
		key := s.jumps[at]
		action := None
		if k := s.rowKeyed(key); k >= 0 {
			s.cursor, action = k, Show
			s.leave(here)
		} else if !strings.HasPrefix(key, hotPrefix) {
			action = s.jump("jump", key)
		}
		if action == Show {
			s.jumpAt, s.notice = at, ""
			return Show
		}
	}
	s.notice = "no later jump"
	if dir < 0 {
		s.notice = "no earlier jump"
	}
	return None
}

// toParent handles -. It moves the cursor to the row that holds the
// cursor's row: from a bay's row to its item, from an item or an area to
// the item or area it is under, and from a row at the top of the tree to
// the desk. A row of the hotlist goes to what holds its item in the tree.
// The row it leaves is the row that ” goes back to. A parent that is not
// in the list is brought in as a jump to a mark brings a row in.
func (s *Sidebar) toParent() Action {
	row := s.Current()
	if row.Desk {
		s.notice = "the desk is the top of the tree"
		return None
	}
	name, _, _ := strings.Cut(row.Name, " ")
	parent := DeskRow
	switch item := s.items[name]; {
	case (row.Bay != "" || row.Round != "") && !row.HotRow:
		parent = name
	case item.Parent != nil && *item.Parent != "" && *item.Parent != RootItem:
		parent = *item.Parent
	}
	return s.jump("-", parent)
}

// wholeTree handles !. It moves the cursor to the desk's row, where the
// right side shows the status page for the whole tree whatever it showed
// before. Pressed again there, it returns the cursor to the row it left,
// and the right side to what it showed. The row it left is also the row
// that ” goes back to.
func (s *Sidebar) wholeTree() Action {
	if s.AtWholeTree() {
		from := s.treeFrom
		s.treeFrom = ""
		if k := s.rowKeyed(from); k >= 0 {
			s.cursor = k
		}
		return Show
	}
	from := rowKey(s.Current())
	s.cursor, s.treeFrom = 0, from
	s.leave(from)
	return Show
}

// AtWholeTree reports whether ! brought the cursor to the desk's row and
// the cursor is still there. The right side then shows the status page
// for the whole tree.
func (s *Sidebar) AtWholeTree() bool {
	return s.treeFrom != "" && s.Current().Desk
}

// bayRowWaits reports whether the item row at k is followed by a row of
// one of its bays that waits for the person.
func (s *Sidebar) bayRowWaits(k int) bool {
	for j := k + 1; j < len(s.rows) && s.rows[j].Bay != ""; j++ {
		if s.rows[j].Waiting {
			return true
		}
	}
	return false
}

// roundRowNotice says why a key that acts on an item does nothing on a
// headless round's row.
const roundRowNotice = "this row is a headless round; - goes to its item"

// JumpRows is how many rows J and K move the cursor.
const JumpRows = 10

// Key applies one key press and reports what the caller must do.
//
// Moving the cursor shows the row it lands on. KeysHelp lists the keys.
func (s *Sidebar) Key(key string) Action { return s.did(s.key(key)) }

func (s *Sidebar) key(key string) Action {
	// The wheel scrolls the rows and leaves the cursor where it is, so
	// the cursor's row can go out of sight. Any other key brings the
	// cursor's row back into sight.
	s.inPlace = false
	switch key {
	case "wheelup":
		s.top, s.scrolled = s.top-1, true
		return None
	case "wheeldown":
		s.top, s.scrolled = s.top+1, true
		return None
	}
	s.scrolled = false
	// The view's tmux keys send function keys, which act the same whether
	// or not a filter is being typed. F12 makes the key after it act so:
	// the bookmark keys send F12, then m or ', then the mark.
	if key == "f12" {
		s.command = true
		return None
	}
	// A status page asks the list to go to an item and show its window:
	// it sends F12, @, the item's name and Enter. With # in place of @, the
	// list shows the item's status page. With %, the list goes to the
	// item's own row and starts closing it, as x does.
	if s.pending == "@" || s.pending == "#" || s.pending == "%" {
		switch {
		case key == "enter":
			name, pending := s.target, s.pending
			s.pending, s.target = "", ""
			if s.jump("go to", name) == Show {
				switch pending {
				case "%":
					return s.startClose(false)
				case "#":
					return StatusOf
				}
				// The window of an item with more than one bay is on
				// the row of its first bay.
				if s.Current().severalBays() && s.listsBays(s.cursor) {
					s.cursor++
				}
				return Window
			}
		case key == "esc":
			s.pending, s.target = "", ""
		case len([]rune(key)) == 1:
			s.target += key
		}
		return None
	}
	if s.command && (key == "@" || key == "#" || key == "%") {
		// A line being typed or a question asked in the list is given up.
		s.command, s.pending, s.target, s.second = false, key, "", nil
		s.dropping, s.following, s.closing = false, "", ""
		return None
	}
	sent := map[string]string{"f5": "j", "f6": "k", "f7": " ", "f8": "s", "f9": "n", "f10": "p", "f11": "b"}[key]
	if sent != "" {
		key = sent
	} else if s.command {
		sent = key
		if key == "T" {
			// A click on a tab in the header sends F12, T and the tab's
			// letter. Option-h and Option-l send F12, T and < or >.
			s.command, s.pending = false, "T"
			return None
		}
		if key == "m" {
			// Option-M on the right side marks the row shown there.
			s.command, s.pending = false, "M"
			return None
		}
	}
	s.command = false
	s.notice = ""
	// A key gives up a branch check that has not ended.
	s.startAsk = StartAsk{}
	if pending := s.pending; pending != "" {
		s.pending = ""
		if pending == "T" {
			return s.goTab(key)
		}
		if pending == "S" {
			if p := s.starting; sent == "" && p != nil {
				open, start, req := p.key(key)
				if open {
					s.pending = "S"
					return None
				}
				s.starting = nil
				if start {
					s.start = req
					return StartSession
				}
				return None
			}
			s.starting = nil
		} else if sent == "" && pending == "x" {
			return s.chooseOutcome(key)
		} else if sent == "" && pending == "ignore" {
			if key == "y" {
				return CloseItem
			}
			s.closing = ""
			return Show
		} else if sent == "" && pending == "finish" {
			if key == "y" && s.lossHidden() {
				s.notice = lossHiddenNotice
			} else if key == "y" {
				return FinishClose
			}
			s.finish = Finish{}
			return None
		} else if sent == "" {
			return s.mark(pending, key)
		}
	}
	if p := s.second; p != nil {
		if sent == "" {
			open, action := p.key(key)
			if action == StartSession {
				s.start = p.request()
			}
			if !open {
				s.second = nil
			}
			return action
		}
		// A key sent from the right side gives the question up.
		s.second = nil
	}
	if s.dropping {
		if sent == "" {
			return s.typeReason(key)
		}
		// A key sent from the right side gives up the close.
		s.dropping, s.closing = false, ""
	}
	if s.following != "" {
		if sent == "" {
			return s.typeFollowUp(key)
		}
		s.following = ""
	}
	if s.pending == "" {
		s.closing, s.bayClose, s.finish = "", BayClose{}, Finish{}
		s.keep, s.ignored, s.details = false, nil, nil
	}
	if s.typing && sent == "" {
		return s.typeFilter(key)
	}
	if s.searching && sent == "" {
		return s.typeSearch(key)
	}
	if row := s.Current(); row.HotHead || row.More {
		switch key {
		case "enter", " ":
			if row.More {
				s.toggleReminders()
			} else {
				s.toggleFold()
			}
			return None
		case "x", "X", "S", "C", ">", "<", "R", "N", "m", "o", "s":
			s.notice = "this row is the hotlist's own; it has no item"
			return None
		}
	}
	if s.Current().Round != "" && slices.Contains([]string{" ", "x", "X", "S", "C", ">", "<", "R", "N", "m", "*", "d", "o", "[", "]", "s"}, key) {
		s.notice = roundRowNotice
		return None
	}
	switch key {
	case "j", "down":
		if s.move(1) {
			return Show
		}
	case "k", "up":
		if s.move(-1) {
			return Show
		}
	case "n", "p":
		dir := map[string]int{"n": 1, "p": -1}[key]
		if s.search != "" {
			return s.stepMatch(dir)
		}
		return s.stepSibling(dir)
	case "r":
		if from := rowKey(s.Current()); s.moveToWaiting() {
			s.leave(from)
			return Show
		}
		s.notice = "no row is waiting"
	case "Z":
		if from := rowKey(s.Current()); s.moveToAged() {
			s.leave(from)
			return Show
		}
		s.notice = "no item shows an age"
	case "J", "K":
		was := s.cursor
		dir := map[string]int{"J": 1, "K": -1}[key]
		for range JumpRows {
			if !s.move(dir) {
				break
			}
		}
		if s.cursor != was {
			return Show
		}
	case "g", "G":
		was := s.cursor
		s.cursor = 0
		if key == "G" {
			s.cursor = s.selectableFrom(len(s.rows)-1, -1)
		}
		if s.cursor != was {
			return Show
		}
	case "enter":
		return ShowAndFocus
	case " ":
		s.toggleFold()
	case "a":
		s.levels = (s.levels + 1) % len(levelNames)
		s.rebuild()
	case "u":
		s.toggleUnfoldAll()
	case "s":
		return State
	case "!":
		return s.wholeTree()
	case ",":
		return s.walkJumps(-1)
	case ".":
		return s.walkJumps(1)
	case "-":
		return s.toParent()
	case "c":
		s.closedToo = !s.closedToo
		s.rebuild()
		s.notice = "closed items are not listed"
		if s.closedToo {
			s.notice = fmt.Sprintf("items closed in the last %d days are listed", ClosedDays)
		}
	case "R":
		if _, ok := s.closedRow(); !ok {
			s.notice = "R reopens a closed item; c lists those"
			return None
		}
		return Reopen
	case "N":
		s.startFollowUp()
	case "B":
		s.allBays = !s.allBays
		s.rebuild()
	case "b":
		if s.Collapsed() {
			return Expand
		}
		return Collapse
	case "=":
		return ResetWidth
	case "m", "'":
		s.pending = key
	case "*":
		return s.toggleHot()
	case "d":
		return s.dismissReminder()
	case "o":
		return s.otherPlace()
	case "[", "]":
		return s.reorder(key == "]")
	case "1", "2", "3", "4", "5", "6", "7", "8", "9":
		from := rowKey(s.Current())
		action := s.jumpHot(digitKey(key))
		if action == Show && from != rowKey(s.Current()) {
			s.leave(from)
		}
		return action
	case "x":
		return s.startClose(false)
	case "X":
		return s.startClose(true)
	case "S":
		return s.askStart()
	case "C":
		return s.askCarryOn()
	case ">":
		return Deeper
	case "<":
		return Nearer
	case "F":
		s.typing, s.filter = true, ""
		s.rebuild()
	case "/":
		s.startSearch()
	case "esc":
		if s.search != "" {
			s.search = ""
			s.notice = "search cleared"
		} else if s.filter != "" {
			s.filter = ""
			s.rebuild()
		}
	case "?":
		return Help
	case "q":
		s.notice = "Q leaves the view; q does nothing"
	case "Q":
		return Quit
	}
	return None
}

// PaneRef names an agent pane of a bay.
type PaneRef struct {
	Bay  string // the bay, as dock/bay
	Pane string // the pane's name in the bay
}

// CarryOnRequest returns the session that CarryOn asks to carry on.
func (s *Sidebar) CarryOnRequest() PaneRef { return s.carryOn }

// askCarryOn asks the caller to carry on the first session of the row under
// the cursor that is out of quota, or says that there is none. On an item's
// row it looks in every bay of the item.
func (s *Sidebar) askCarryOn() Action {
	row := s.Current()
	name, _, _ := strings.Cut(row.Name, " ")
	refs := []string{row.Bay}
	if row.Bay == "" {
		refs = s.items[name].BayRefs()
	}
	for _, ref := range refs {
		for _, p := range s.panes[ref] {
			if p.OutOfQuota != "" {
				s.carryOn = PaneRef{Bay: ref, Pane: p.Name}
				return CarryOn
			}
		}
	}
	s.notice = "C carries on a session that is out of quota; this row has none"
	return None
}

// SetStartFacts replaces what the docks of a new session are chosen from.
func (s *Sidebar) SetStartFacts(f StartFacts) { s.startFacts = f }

// askStart asks whether to start a session for the item under the cursor,
// or says why none can be started.
func (s *Sidebar) askStart() Action {
	row := s.Current()
	name, _, _ := strings.Cut(row.Name, " ")
	if row.Desk {
		name = RootItem
	}
	if s.second = newSecondPrompt(s.items, name, s.startFacts); s.second != nil {
		return None
	}
	if s.notice = StartRefusal(s.items, name, s.startFacts); s.notice != "" {
		return None
	}
	s.startAsk = NewStartAsk(s.items, name, s.startFacts)
	if s.startAsk.Branch != "" {
		return CheckBranch
	}
	s.openStart()
	return None
}

// openStart asks what startAsk holds.
func (s *Sidebar) openStart() { s.starting, s.pending = newStartPrompt(s.startAsk), "S" }

// StartAsk returns what S is to ask.
func (s *Sidebar) StartAsk() StartAsk { return s.startAsk }

// BranchChecked opens the prompt of S for ask, with its branch when that
// holds work that is not merged. It does nothing when the person has gone
// on to something else.
func (s *Sidebar) BranchChecked(ask StartAsk, unmerged bool) {
	if s.startAsk.Item != ask.Item || !s.CanShowStarted(ask.Item) ||
		StartRefusal(s.items, ask.Item, s.startFacts) != "" {
		return
	}
	if !unmerged {
		s.startAsk.Branch = ""
	}
	s.openStart()
}

// StartRequest returns the session that StartSession asks for.
func (s *Sidebar) StartRequest() StartRequest { return s.start }

// CanShowStarted reports whether the session just started for the named
// item may take the right side: the cursor is still on its row, and no
// prompt or typing waits.
func (s *Sidebar) CanShowStarted(item string) bool {
	name, _, _ := strings.Cut(s.Current().Name, " ")
	return name == item && s.Idle()
}

// ShowCurrent records that the caller shows the cursor's row.
func (s *Sidebar) ShowCurrent() { s.did(Show) }

// startClose asks how the item under the cursor closes, or says why it
// cannot. An item or area with open items under it, at any depth, is not
// closed. On a half-closed item it asks the caller what is left in its bays.
func (s *Sidebar) startClose(force bool) Action {
	row := s.Current()
	if row.Desk {
		s.notice = "the desk cannot be closed"
		return None
	}
	name, _, _ := strings.Cut(row.Name, " ")
	if row.Bay != "" {
		b := BayClose{Item: name, Ref: row.Bay, Gone: row.Gone, Force: force && !row.Gone}
		if b.Gone {
			s.bayClose, s.pending, s.details = b, "x", nil
			return None
		}
		s.inspect = b
		return InspectBay
	}
	if force {
		s.notice = "X closes a bay; on a bay's row"
		return None
	}
	item, ok := s.items[name]
	if !ok {
		return None
	}
	if item.Status == "closed" {
		if len(liveBays(item, s.missing)) == 0 {
			s.notice = name + " is closed and nothing of it is left; R reopens it"
			return None
		}
		return InspectFinish
	}
	s.startItemClose(name, item)
	return None
}

// chooseOutcome applies the key after x: f closes the item as finished, d
// asks for the reason it is dropped, and any other key gives up.
func (s *Sidebar) chooseOutcome(key string) Action {
	if s.bayClose.Ref != "" {
		if key == "y" && s.loses && s.lossHidden() {
			s.notice, s.bayClose = lossHiddenNotice, BayClose{}
			return None
		}
		if key == "y" {
			return CloseBay
		}
		s.bayClose = BayClose{}
		return None
	}
	s.keep = key == "F" || key == "D"
	switch key {
	case "f", "F":
		s.outcome, s.reason = "finished", ""
		return s.closeChosen()
	case "d", "D":
		s.dropping, s.reason = true, ""
		return None
	}
	s.closing = ""
	return None
}

const lossHiddenNotice = "the list is too small to show all that would be lost"

// lossHidden reports whether the list does not show all of what the prompt
// that waits says would be lost.
func (s *Sidebar) lossHidden() bool { return s.cut || (s.hidden && len(s.details) > 0) }

// typeReason applies one key while the reason for dropping an item is
// typed.
func (s *Sidebar) typeReason(key string) Action {
	switch key {
	case "enter":
		if strings.TrimSpace(s.reason) == "" {
			s.notice = "a dropped item needs a reason"
			return None
		}
		s.dropping, s.outcome = false, "dropped"
		return s.closeChosen()
	case "esc":
		s.dropping, s.closing = false, ""
	case "backspace":
		if r := []rune(s.reason); len(r) > 0 {
			s.reason = string(r[:len(r)-1])
		}
	default:
		if len([]rune(key)) == 1 {
			s.reason += key
		}
	}
	return None
}

// CloseRequest returns the item that CloseItem asks to close, how it
// closes, and the reason when it is dropped.
func (s *Sidebar) CloseRequest() (item, outcome, reason string) {
	item, outcome, reason = s.closing, s.outcome, strings.TrimSpace(s.reason)
	s.closing, s.outcome, s.reason = "", "", ""
	s.keep, s.ignored, s.details = false, nil, nil
	return item, outcome, reason
}

// BayCloseRequest returns the bay that CloseBay asks to close.
func (s *Sidebar) BayCloseRequest() BayClose {
	b := s.bayClose
	s.bayClose = BayClose{}
	return b
}

// typeFilter applies one key while the filter is being typed.
func (s *Sidebar) typeFilter(key string) Action {
	switch key {
	case "enter":
		// Keeping the filter shows the row the cursor is on.
		s.typing = false
		s.rebuild()
		if s.filter != "" && len(s.rows) == 1 {
			// Only the desk row is left, so no item matches and nothing
			// is shown.
			s.notice = "nothing matches " + s.filter
			return None
		}
		return Show
	case "esc":
		// Leaving the filter returns the cursor to the row the right
		// side shows, when that row is in the list.
		s.typing, s.filter = false, ""
		s.rebuild()
		if k := s.rowNamed(s.showing); k >= 0 {
			s.cursor = k
		}
		return None
	case "backspace":
		if s.filter != "" {
			r := []rune(s.filter)
			s.filter = string(r[:len(r)-1])
		}
	default:
		if len([]rune(key)) == 1 {
			s.filter += key
		}
	}
	s.rebuild()
	return None
}

// searchable reports whether a span of a row holds text that a search looks
// in and highlights: an item's name, an area's name, or a bay.
func searchable(span Span) bool {
	return (span.Style == "" || span.Style == "area" || span.Style == "bay" || span.Style == "closed") && strings.TrimSpace(span.Text) != ""
}

// rowMatches reports whether the search text is in an item's or area's
// title, or in the text the row shows: an item's or area's name, or the bay
// on a bay's row.
func rowMatches(r Row, text string) bool {
	if r.Desk || text == "" {
		return false
	}
	needle := strings.ToLower(text)
	if r.Bay == "" && strings.Contains(strings.ToLower(r.Title), needle) {
		return true
	}
	for _, span := range baseSpans(r) {
		if searchable(span) && strings.Contains(strings.ToLower(span.Text), needle) {
			return true
		}
	}
	return false
}

// matchRows returns the indexes of the rows that match the text. An item
// and its bay rows are one match, at the first of them that matches.
func matchRows(rows []Row, text string) []int {
	var out []int
	last := ""
	for k, r := range rows {
		item, _, _ := strings.Cut(r.Name, " ")
		if !rowMatches(r, text) || (r.Bay != "" && item == last) {
			continue
		}
		out, last = append(out, k), item
	}
	return out
}

// unfoldedTree returns the rows of the items under their areas at the
// levels up to the given one, with every area unfolded. The hotlist is not
// among them.
func (s *Sidebar) unfoldedTree(levels int) []Row {
	shown, folded := s.levels, s.folded
	s.levels, s.folded = levels, map[string]bool{}
	rows, _ := s.tree(false)
	s.levels, s.folded = shown, folded
	return rows
}

// searchHits lists, in the order of the list, the names of the rows that
// match the text in the levels up to the given one. It looks inside folded
// areas.
func (s *Sidebar) searchHits(text string, levels int) []string {
	rows := s.unfoldedTree(levels)
	var hits []string
	for _, k := range matchRows(rows, text) {
		hits = append(hits, rows[k].Name)
	}
	return hits
}

// nextMatch returns the name of the row that matches the text next after
// the row named from, going down the list when dir is 1 and up when it is
// -1. With here set, from itself can be the match. It wraps past the end of
// the list and sets s.wrapped. ok is false when nothing matches. A row of
// the hotlist stands for its row in its area.
func (s *Sidebar) nextMatch(text, from string, dir int, here bool) (name string, ok bool) {
	rows := s.unfoldedTree(s.levels)
	from, _, _ = strings.Cut(strings.TrimPrefix(from, hotPrefix), " ")
	at := -1
	for k, r := range rows {
		if r.Name == from {
			at = k
		}
	}
	s.wrapped = ""
	pick, wrap := -1, -1
	for _, k := range matchRows(rows, text) {
		ahead := k > at || (here && k == at)
		if dir < 0 {
			ahead = k < at
		}
		switch {
		case ahead && (dir < 0 || pick < 0):
			pick = k
		case !ahead && (dir < 0 || wrap < 0):
			wrap = k
		}
	}
	switch {
	case pick >= 0:
		return rows[pick].Name, true
	case wrap >= 0:
		s.wrapped = map[int]string{1: "top", -1: "bottom"}[dir]
		return rows[wrap].Name, true
	}
	return "", false
}

// reveal moves the cursor to the row in its area with the given name,
// unfolding the areas above it, and reports whether the row is in the list.
func (s *Sidebar) reveal(name string) bool {
	itemName, _, _ := strings.Cut(name, " ")
	for _, above := range s.ancestors(itemName) {
		delete(s.folded, above)
	}
	s.rebuild()
	k := s.rowNamed(name)
	if k >= 0 {
		s.cursor = k
	}
	return k >= 0
}

// startSearch begins typing the text of a search. The cursor goes to the
// first match as the text is typed, and returns where it was when the typing
// is cancelled.
func (s *Sidebar) startSearch() {
	s.searching, s.query = true, ""
	s.origin = rowKey(s.Current())
	s.originFolds = maps.Clone(s.folded)
}

// follow moves the cursor to the first match of the text typed so far, from
// the row the search began on, and reports whether there is one. With no
// text, or no match, the cursor is on the row the search began on.
func (s *Sidebar) follow() bool {
	s.folded = maps.Clone(s.originFolds)
	if s.folded == nil {
		s.folded = map[string]bool{}
	}
	s.rebuild()
	if s.query != "" {
		if name, ok := s.nextMatch(s.query, s.origin, 1, true); ok && s.reveal(name) {
			return true
		}
	}
	if k := s.rowKeyed(s.origin); k >= 0 {
		s.cursor = k
	}
	return false
}

// typeSearch applies one key while the text of a search is typed. The right
// side shows nothing new until Enter.
func (s *Sidebar) typeSearch(key string) Action {
	switch key {
	case "enter":
		s.searching = false
		if s.query == "" {
			s.follow()
			return None
		}
		if !s.follow() {
			s.notice = "no match for " + s.query
			return None
		}
		s.search = s.query
		if s.origin != rowKey(s.Current()) {
			s.leave(s.origin)
		}
		s.noticeWrap()
		return Show
	case "esc":
		s.searching, s.query = false, ""
		s.follow()
		return None
	case "backspace":
		if r := []rune(s.query); len(r) > 0 {
			s.query = string(r[:len(r)-1])
		}
	default:
		if len([]rune(key)) == 1 {
			s.query += key
		}
	}
	s.follow()
	return None
}

// noticeWrap tells that the last search move went past the end of the list.
func (s *Sidebar) noticeWrap() {
	if s.wrapped != "" {
		s.notice = "search wrapped to the " + s.wrapped
	}
}

// stepMatch moves the cursor to the next or previous match of the search.
func (s *Sidebar) stepMatch(dir int) Action {
	from := rowKey(s.Current())
	name, ok := s.nextMatch(s.search, from, dir, false)
	if !ok || !s.reveal(name) {
		s.notice = "no match for " + s.search
		return None
	}
	if from != rowKey(s.Current()) {
		s.leave(from)
	}
	s.noticeWrap()
	if s.cursor == s.rowKeyed(from) {
		s.notice = "only match"
	}
	return Show
}

// stepSibling moves the cursor to the next or previous row with the same
// parent, passing over the rows inside the rows it skips. The bay rows of an
// item are siblings of each other, and so are the rows of the hotlist. At
// the first or last sibling the cursor stays where it is.
func (s *Sidebar) stepSibling(dir int) Action {
	row := s.Current()
	edge := map[int]string{1: "last", -1: "first"}[dir]
	if row.Desk {
		s.notice = "the desk has no siblings"
		return None
	}
	if row.Bay != "" || row.Round != "" {
		item, _, _ := strings.Cut(row.Name, " ")
		if k := s.cursor + dir; k >= 0 && k < len(s.rows) && (s.rows[k].Bay != "") == (row.Bay != "") && (s.rows[k].Round != "") == (row.Round != "") && strings.HasPrefix(s.rows[k].Name, item+" ") {
			s.cursor = k
			return Show
		}
		s.notice = edge + " under " + item
		return None
	}
	// The rows inside the hotlist are siblings of each other. The
	// hotlist's own row is a sibling of the rows at the top of the tree.
	inner := row.HotRow || row.More
	for k := s.cursor + dir; k >= 0 && k < len(s.rows); k += dir {
		r := s.rows[k]
		if !r.selectable() {
			continue
		}
		if r.Desk || r.Depth < row.Depth || (inner && !(r.HotRow || r.More)) {
			break
		}
		if !inner && (r.HotRow || r.More) {
			continue
		}
		if r.Depth == row.Depth && r.ofItem() {
			s.cursor = k
			return Show
		}
	}
	s.notice = edge + " " + s.parentLabel()
	return None
}

// parentLabel says what the row under the cursor is under: "in the
// hotlist", "under" and the name of the nearest row above it that is less
// deep, or "at the top level".
func (s *Sidebar) parentLabel() string {
	row := s.rows[s.cursor]
	if row.HotRow || row.More {
		return "in the hotlist"
	}
	for k := s.cursor - 1; k >= 0; k-- {
		r := s.rows[k]
		if r.Desk || r.inSection() {
			break
		}
		if r.Depth < row.Depth && r.ofItem() {
			return "under " + r.Name
		}
	}
	return "at the top level"
}

// searchStatus describes the search that is set: its text, which match the
// cursor is on, and how many matches the levels not shown hold.
func (s *Sidebar) searchStatus() string {
	hits := s.searchHits(s.search, s.levels)
	out := "/" + s.search
	here, _, _ := strings.Cut(s.Current().Name, " ")
	at := slices.IndexFunc(hits, func(name string) bool {
		item, _, _ := strings.Cut(name, " ")
		return item == here
	})
	switch {
	case len(hits) == 0:
		out += " no match"
	case at >= 0:
		out += fmt.Sprintf(" %d of %d", at+1, len(hits))
	default:
		out += fmt.Sprintf(" %d matches", len(hits))
	}
	if more := len(s.searchHits(s.search, len(levelNames)-1)) - len(hits); more > 0 {
		out += fmt.Sprintf(", %d more in other levels", more)
	}
	return out
}

// highlight splits the spans that a search looks in so that the text found
// is drawn in the style "match".
func highlight(spans []Span, text string) []Span {
	if text == "" {
		return spans
	}
	needle := strings.ToLower(text)
	var out []Span
	for _, span := range spans {
		lower := strings.ToLower(span.Text)
		if !searchable(span) || len(lower) != len(span.Text) {
			out = append(out, span)
			continue
		}
		from := 0
		for {
			at := strings.Index(lower[from:], needle)
			if at < 0 {
				break
			}
			at += from
			if at > from {
				out = append(out, Span{span.Text[from:at], span.Style})
			}
			out = append(out, Span{span.Text[at : at+len(needle)], "match"})
			from = at + len(needle)
		}
		if from < len(span.Text) || from == 0 {
			out = append(out, Span{span.Text[from:], span.Style})
		}
	}
	return out
}

// found is the text whose matches the rows draw highlighted: the text of
// the search, as it is typed or once it is set.
func (s *Sidebar) found() string {
	if s.searching {
		return s.query
	}
	return s.search
}

// toggleUnfoldAll unfolds every area, or puts the folds back as they were
// before it did. Folds made in between are dropped. The areas above the
// cursor's row stay unfolded, so that the row stays in the list.
func (s *Sidebar) toggleUnfoldAll() {
	if s.saved == nil {
		s.saved, s.folded = s.folded, map[string]bool{}
		s.rebuild()
		return
	}
	s.folded, s.saved = s.saved, nil
	name, _, _ := strings.Cut(s.Current().Name, " ")
	for _, name := range s.ancestors(name) {
		delete(s.folded, name)
	}
	s.rebuild()
}

// ancestors returns the names of the items above name, nearest first. It
// stops at an item it has already passed, so a cycle of parents in
// damaged data ends the walk.
func (s *Sidebar) ancestors(name string) []string {
	var out []string
	seen := map[string]bool{name: true}
	for item, ok := s.items[name]; ok && item.Parent != nil && !seen[*item.Parent]; item, ok = s.items[*item.Parent] {
		seen[*item.Parent] = true
		out = append(out, *item.Parent)
	}
	return out
}

// Click applies a mouse press at the given line and column of the last
// Render, both counted from 0. On the mark before an area's name, or before
// the hotlist's own row, it folds or unfolds that row and leaves the cursor
// where it is. Elsewhere on a row it moves the cursor there. On the mark at
// the start of the last bar it collapses the sidebar, and anywhere on a
// collapsed sidebar it expands it. Elsewhere it does nothing.
func (s *Sidebar) Click(line, column int) Action { return s.did(s.click(line, column)) }

// DoubleClick applies the second press of a double click, after Click
// applied the first. It acts on the row of the first press, which can have
// moved to another line since. On the name of an area or of the hotlist's
// own row it folds or unfolds the row, and on the hotlist's "+N more" row
// it lists every reminder, or only the first ones. On the mark before a
// name the first press has folded or unfolded the row, and the second does
// nothing. Elsewhere it is a further click.
func (s *Sidebar) DoubleClick(line, column int) Action {
	return s.did(s.doubleClick(line, column))
}

func (s *Sidebar) click(line, column int) Action {
	s.pressed = ""
	if s.width < CollapsedBelow {
		return Expand
	}
	if line == s.footAt {
		if column < 2 {
			return Collapse
		}
		return None
	}
	k := s.top + line
	if line < 0 || line >= s.body || k >= len(s.rows) || !s.rows[k].selectable() {
		return None
	}
	row := s.rows[k]
	s.pressed = rowKey(row)
	s.pressedMark = row.foldable() && onFoldMark(Line{Spans: s.rowLine(row, s.width)}.String(), column)
	if s.pressedMark {
		return s.foldInPlace(k)
	}
	s.cursor = k
	return Show
}

func (s *Sidebar) doubleClick(line, column int) Action {
	k := -1
	if s.pressed != "" {
		k = s.rowKeyed(s.pressed)
	}
	switch {
	case k < 0:
		return s.click(line, column)
	case s.pressedMark:
		return None
	}
	s.cursor = k
	switch row := s.rows[k]; {
	case row.More:
		s.toggleReminders()
	case row.foldable():
		s.foldInPlace(k)
	}
	return Show
}

// foldInPlace folds or unfolds the row at index k, and keeps the lines
// above it where they are. The cursor stays on its row, and goes to the
// folded row when its own row is no longer listed.
func (s *Sidebar) foldInPlace(k int) Action {
	name, at := s.rows[k].Name, rowKey(s.Current())
	s.scrolled, s.inPlace = true, true
	s.folded[name] = !s.folded[name]
	s.rebuild()
	if s.rowKeyed(at) >= 0 {
		return None
	}
	s.cursor, s.moved = s.rowKeyed(name), false
	return Show
}

// Folds returns the names of the folded areas, sorted. While every area
// is unfolded for a time, they are the folds that will be put back.
func (s *Sidebar) Folds() []string {
	folds := s.folded
	if s.saved != nil {
		folds = s.saved
	}
	var names []string
	for name, folded := range folds {
		if folded {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// SetFolds folds the named areas and unfolds every other. A name that is
// not an open area folds nothing.
func (s *Sidebar) SetFolds(names []string) {
	s.folded, s.saved = map[string]bool{}, nil
	for _, name := range names {
		s.folded[name] = true
	}
	s.rebuild()
}

func (s *Sidebar) toggleFold() {
	row := s.Current()
	if !row.foldable() {
		return
	}
	s.folded[row.Name] = !s.folded[row.Name]
	s.rebuild()
}

// Span is a run of text drawn in one style. The styles are "" for plain
// text, "area", "desk", "bay", "dim", "waiting", "question" and "blocking",
// on a status page also "ready", "held" and "heading", and in a bar "key".
type Span struct {
	Text  string
	Style string
}

// Line is one line of the sidebar. Bar marks the lines at the bottom that
// describe the view and are not rows.
type Line struct {
	Spans []Span
	Bar   bool
	Shown bool // the row the right side shows, when the cursor is on another row
	Twin  bool // the other copy of the cursor's row: in the hotlist or in the tree
}

// String returns the line's text without its styles.
func (l Line) String() string {
	var b strings.Builder
	for _, span := range l.Spans {
		b.WriteString(span.Text)
	}
	return b.String()
}

// Render draws the sidebar as plain text. See RenderLines.
func (s *Sidebar) Render(width, height int) ([]string, int) {
	lines, cursor := s.RenderLines(width, height)
	text := make([]string, len(lines))
	for k, line := range lines {
		text[k] = line.String()
	}
	return text, cursor
}

// RenderLines draws the sidebar as height lines of at most width columns.
// The rows come first. Then come two bars: the title of the
// item or area under the cursor, and a line that reminds of the key that
// lists the keys and says the list's mode when that is not the default. The
// second result is the index of the cursor's line, which is outside the
// rows when the wheel has scrolled the cursor's row out of sight. A
// sidebar narrower than CollapsedBelow is drawn as the bar with a mark
// on it, and no rows.
func (s *Sidebar) RenderLines(width, height int) ([]Line, int) {
	s.width = width
	if width < CollapsedBelow {
		s.cut = len(s.details) > 0
		// The mark that expands the sidebar is where the mark that
		// collapses it was: at the start of the last bar.
		lines := make([]Line, max(height, 1))
		lines[len(lines)-1] = Line{Spans: clipSpans([]Span{{"»", "key"}}, width), Bar: true}
		return lines, -1
	}
	s.full = width
	// A pane too short for a row above both bars leaves out the title.
	s.bars = Bars
	if height <= Bars {
		s.bars = 1
	}
	var above []Line
	details := s.details
	if s.pending == "" && !s.dropping {
		details = nil
	}
	for _, d := range details {
		for _, l := range Wrap(d, max(1, width-2)) {
			above = append(above, Line{Spans: []Span{{"  " + l, ""}}, Bar: true})
		}
	}
	s.cut = len(above) > max(0, height-s.bars-1)
	if s.cut {
		above = above[:max(0, height-s.bars-1)]
	}
	body := height - s.bars - len(above)
	if body < 1 {
		body = 1
	}
	s.body = body
	if !s.scrolled {
		if s.cursor < s.top {
			s.top = s.cursor
		}
		if s.cursor >= s.top+body {
			s.top = s.cursor - body + 1
		}
	}
	last := len(s.rows) - body
	if s.inPlace {
		last = len(s.rows) - 1
	}
	s.top = max(0, min(s.top, last))
	var lines []Line
	shown, twin := s.shownRow(), s.twinRow()
	for k := s.top; k < len(s.rows) && k < s.top+body; k++ {
		row := s.rows[k]
		if !row.selectable() {
			lines = append(lines, Line{Spans: s.rowLine(row, width)})
			continue
		}
		lines = append(lines, Line{Spans: s.rowLine(row, width), Shown: k == shown && k != s.cursor && s.rows[k].Name != s.rows[s.cursor].Name, Twin: k == twin})
	}
	for len(lines) < body {
		lines = append(lines, Line{})
	}
	if s.bars > 1 {
		lines = append(lines, Line{Spans: s.titleLine(width), Bar: true})
	}
	lines = append(lines, above...)
	s.footAt = len(lines)
	lines = append(lines, Line{Spans: s.foot(width), Bar: true})
	return lines, s.cursor - s.top
}

// rowLine draws a row in at most width columns, with what a search found
// highlighted. The row's marks are at its end, and the rest of the row is
// shortened to leave room for them.
func (s *Sidebar) rowLine(row Row, width int) []Span {
	spans := rowSpans(row)
	if !row.selectable() {
		return clipSpans(spans, width)
	}
	if row.Round == "" {
		spans = highlight(spans, s.found())
	}
	if marks := s.marksOf(row.Name); marks != "" {
		spans = append(clipSpans(spans, width-TextWidth(marks)-1), Span{" " + marks, "key"})
	}
	return clipSpans(spans, width)
}

// keyQuestion is a prompt that waits for one key: the question in full
// and in short, and the keys it accepts with what each does.
type keyQuestion struct {
	full, short string
	keys        []string
}

// keyPrompt returns the prompt that waits for a key, and false when none
// does.
func (s *Sidebar) keyPrompt() (keyQuestion, bool) {
	switch {
	case s.pending == "m":
		return keyQuestion{"mark this row:", "mark:", []string{"a-z", "marks", "esc", "cancels"}}, true
	case s.pending == "'":
		return keyQuestion{"go to a mark:", "go to:", []string{"a-z", "goes", "'", "back", "esc", "cancels"}}, true
	case s.second != nil:
		return s.second.question(), true
	case s.pending == "S" && s.starting != nil:
		return s.starting.question(), true
	case s.pending == "x" && s.bayClose.Gone:
		return keyQuestion{"take " + s.bayClose.Ref + " off " + s.bayClose.Item + "?", "take off?",
			[]string{"y", "takes it off", "esc", "cancels"}}, true
	case s.pending == "x" && s.bayClose.Force:
		return keyQuestion{"close " + s.bayClose.Ref + "?", "close?",
			[]string{"y", "loses changes", "esc", "cancels"}}, true
	case s.pending == "x" && s.bayClose.Ref != "":
		return keyQuestion{"close bay " + s.bayClose.Ref + "?", "close bay?", []string{"y", "closes it", "esc", "cancels"}}, true
	case s.pending == "ignore":
		return keyQuestion{fmt.Sprintf("ignore %d open?", len(s.ignored)), "ignore?", []string{"y", "ignore, close", "esc", "cancels"}}, true
	case s.pending == "finish":
		return keyQuestion{"finish closing " + s.finish.Item + "?", "finish?", []string{"y", "closes it", "esc", "cancels"}}, true
	case s.pending == "x":
		return keyQuestion{"close " + s.closing + "?", "close?", []string{"f", "finished", "d", "dropped", "esc", "cancels"}}, true
	}
	return keyQuestion{}, false
}

// PromptMessage returns the prompt that waits for a key, in full, when
// the list cannot show the keys it accepts: the list is hidden, as the
// caller says, or collapsed, or narrower than the keys. The caller shows
// it on the terminal's bottom row until the key is pressed. It returns ""
// when no prompt waits or the foot line shows the keys.
func (s *Sidebar) PromptMessage(hidden bool) string {
	s.hidden = hidden
	question, ok := s.keyPrompt()
	if !ok {
		return ""
	}
	keys := Line{Spans: keyHints(question.keys...)}.String()
	if !hidden && !s.Collapsed() && 2+TextWidth(keys) <= s.width {
		return ""
	}
	return strings.Join(append([]string{question.full, keys}, s.details...), "  ")
}

// levelTags says which levels are shown, in the style of the tag after a
// row that is not at the front: nothing for front alone, (fb) for front
// with paused and back, (fbs) for every level.
var levelTags = []string{"", "(fb)", "(fbs)"}

// ListFocusHint and PageFocusHint are what the foot of the list and the
// bar of a status page say while the keyboard is in another pane.
const (
	ListFocusHint = "Option-H to type here"
	PageFocusHint = "Option-L to type here"
)

// SetFocused says whether the keyboard is in the list's pane. While it is
// not, the foot names the key that brings it there in place of the key
// that lists the list's keys.
func (s *Sidebar) SetFocused(focused bool) { s.unfocused = !focused }

// footPart is one part of the foot line. A part with a larger drop is
// left out sooner when the line does not fit; a part with drop 0 stays.
type footPart struct {
	spans []Span
	drop  int
}

// foot draws the line at the foot of the list in exactly width columns.
//
// On the left it reminds of the key that lists the keys, or, while the
// keyboard is in another pane, of the key that brings it here. It says the
// list's mode there when that is not the default: the levels shown, a filter,
// a search, every area unfolded. While a key waits for another key or for
// typing, the left shows that instead; the keys a prompt accepts are
// never left out, and the prompt's question gives way to them. On the right it repeats what the
// desk's row says, so that it is seen wherever the list is scrolled: the
// alerts and the problems in docket's files in a strong colour, and the
// number of items that need the person; each only when it is not zero.
//
// A line too long for the list leaves out its least important parts
// first, and is then cut.
func (s *Sidebar) foot(width int) []Span {
	var left, right []footPart
	add := func(drop int, spans ...Span) { left = append(left, footPart{spans, drop}) }
	prompt := func(text string) { left = []footPart{{[]Span{{text, ""}}, 0}} }
	if s.unfocused {
		add(4, Span{ListFocusHint, "dim"})
	} else {
		add(4, keyHints("?", "help")...)
	}
	if tag := levelTags[s.levels]; tag != "" {
		add(3, Span{" " + tag, ""})
	}
	prompting := true
	question, ok := s.keyPrompt()
	switch {
	case ok:
		// The keys the prompt accepts are always shown. The question
		// gives way to them: in full, or short, or not at all.
		keys := keyHints(question.keys...)
		room := width - 2 - TextWidth(Line{Spans: keys}.String())
		left = nil
		for _, text := range []string{question.full, question.short} {
			if TextWidth(text)+2 <= room {
				left = []footPart{{[]Span{{text + "  ", ""}}, 0}}
				break
			}
		}
		left = append(left, footPart{keys, 0})
	case s.dropping:
		prompt("why drop it: " + tailText(s.reason, width-TextWidth("« why drop it: _")) + "_")
	case s.following != "":
		prompt("follow-up: " + tailText(s.followText, width-TextWidth("« follow-up: _")) + "_")
	case s.typing:
		prompt("filter: " + tailText(s.filter, width-TextWidth("« filter: _")) + "_")
	case s.searching:
		prompt("/" + tailText(s.query, width-TextWidth("« /_")) + "_")
	default:
		prompting = false
		if s.closedToo {
			add(2, Span{" (closed)", ""})
		}
		if s.filter != "" {
			add(2, Span{" · filter: " + s.filter, ""})
		}
		if s.search != "" {
			add(1, Span{" · " + s.searchStatus(), ""})
		}
		if s.saved != nil && s.filter == "" && s.search == "" {
			add(5, Span{" · all unfolded", ""})
		}
	}
	// What the desk's row says: each count that is not zero. The number
	// of items that need the person is the first part left out of a line
	// that is too long. While something is typed or a key is awaited, the
	// other counts give way too.
	if desk := s.rows[0]; desk.Desk {
		drop := 0
		if prompting {
			drop = 7
		}
		if desk.Alerts > 0 {
			right = append(right, footPart{[]Span{{fmt.Sprintf(" %s%d", AlertMark, desk.Alerts), "blocking"}}, drop})
		}
		if desk.Problems > 0 {
			right = append(right, footPart{[]Span{{fmt.Sprintf(" %s%d", ProblemMark, desk.Problems), "blocking"}}, drop})
		}
		if desk.Tally.Need > 0 {
			right = append(right, footPart{[]Span{{fmt.Sprintf(" %s%d", WaitingMark, desk.Tally.Need), ""}}, 8})
		}
	}
	join := func(parts []footPart) []Span {
		var spans []Span
		for _, p := range parts {
			spans = append(spans, p.spans...)
		}
		return spans
	}
	spanWidth := func(spans []Span) int {
		n := 0
		for _, sp := range spans {
			n += TextWidth(sp.Text)
		}
		return n
	}
	const mark = 2 // the collapse mark and the space after it
	for mark+spanWidth(join(left))+spanWidth(join(right)) > width {
		// Leave out the part that matters least.
		side, at, most := &left, -1, 0
		for _, parts := range []*[]footPart{&left, &right} {
			for k, p := range *parts {
				if p.drop > most {
					side, at, most = parts, k, p.drop
				}
			}
		}
		if at < 0 {
			break
		}
		*side = slices.Delete(*side, at, at+1)
	}
	rightSpans := join(right)
	leftSpans := clipSpans(join(left), max(0, width-mark-spanWidth(rightSpans)))
	line := append([]Span{{"«", "key"}, {" ", ""}}, leftSpans...)
	if len(rightSpans) > 0 {
		pad := width - mark - spanWidth(leftSpans) - spanWidth(rightSpans)
		line = append(line, Span{strings.Repeat(" ", max(0, pad)), ""})
		line = append(line, rightSpans...)
	}
	return clipSpans(line, width)
}

// titleLine draws the title of the item or area under the cursor, with the
// text of the search highlighted. It is empty on the desk's row. While the
// right side shows another row, it names that row in place of the title.
func (s *Sidebar) titleLine(width int) []Span {
	if other := s.ShowsOther(); other != "" {
		return clipSpans([]Span{{"right side shows ", "blocking"}, {other, "heading"}}, width)
	}
	row := s.rows[s.cursor]
	if row.Desk {
		return nil
	}
	return clipSpans(highlight([]Span{{row.Title, ""}}, s.found()), width)
}

// Bars is how many lines at the foot of the list are bars: the title line
// and the foot line.
const Bars = 2

// keyHints draws a reminder of keys from pairs of a key's name and what
// the key does.
func keyHints(pairs ...string) []Span {
	var spans []Span
	for k := 0; k+1 < len(pairs); k += 2 {
		if k > 0 {
			spans = append(spans, Span{"  ", ""})
		}
		spans = append(spans, Span{pairs[k], "key"}, Span{" " + pairs[k+1], ""})
	}
	return spans
}

// shownRow is the index of the row whose window the right side shows, or
// -1 when that row is not in the list, as under a folded area. For an
// item with one bay that is followed by a row for the bay, it is the
// bay's row.
func (s *Sidebar) shownRow() int {
	name := s.showing
	if name == "" {
		name = s.Shown().Name
	}
	for k, r := range s.rows {
		if r.Name != name || r.HotRow {
			continue
		}
		if s.listsBays(k) && !r.severalBays() {
			return k + 1
		}
		return k
	}
	return -1
}

// marksOf returns the marks on the row with the given name, each written
// as it is typed to go to it, such as "'a'q".
func (s *Sidebar) marksOf(name string) string {
	var marks []string
	for mark, row := range s.marks {
		if row == name {
			marks = append(marks, "'"+mark)
		}
	}
	sort.Strings(marks)
	return strings.Join(marks, "")
}

// rowSpans draws one row. A row of the hotlist starts with its number; a
// row in an area that is in the hotlist ends with it.
func rowSpans(r Row) []Span {
	switch {
	case r.HotHead:
		return headSpans(r)
	case r.More:
		if r.Folded {
			return []Span{{fmt.Sprintf("  +%d more", r.Hidden), "dim"}}
		}
		return []Span{{"  only the first " + fmt.Sprint(MaxReminders), "dim"}}
	}
	spans := baseSpans(r)
	switch {
	case r.HotRow && r.Hot > 0:
		return append([]Span{{fmt.Sprint(r.Hot) + " ", "key"}}, spans...)
	case r.HotRow:
		return append([]Span{{"  ", ""}}, spans...)
	case r.Hot > 0:
		return append(spans, Span{fmt.Sprintf(" *%d", r.Hot), "key"})
	}
	return spans
}

// headSpans draws the hotlist's own row. Folded, it says how many rows
// are pinned and how many reminders it holds.
func headSpans(r Row) []Span {
	if !r.Folded {
		return []Span{{FoldOpen + " hotlist", "area"}}
	}
	spans := []Span{{FoldFolded + " hotlist", "area"}, {fmt.Sprintf(" (%d)", r.Pinned), "dim"}}
	if r.Reminded > 0 {
		spans = append(spans, Span{fmt.Sprintf(" %s%d", RemindMark, r.Reminded), RemindStyle(r.Remind)})
	}
	return spans
}

func baseSpans(r Row) []Span {
	indent := strings.Repeat("  ", r.Depth)
	if r.review.label.Text != "" {
		return []Span{{indent + r.review.label.Text, r.review.label.Style}, {r.review.age, "dim"}}
	}
	var marks []Span
	if r.Alerts > 0 {
		marks = append(marks, Span{fmt.Sprintf(" %s%d", AlertMark, r.Alerts), "blocking"})
	}
	if r.Problems > 0 {
		marks = append(marks, Span{fmt.Sprintf(" %s%d", ProblemMark, r.Problems), "blocking"})
	}
	if r.Area || r.Desk {
		if token, style := r.Tally.Token(); token != "" {
			token, stopped := strings.CutSuffix(token, "!")
			marks = append(marks, Span{" " + token, style})
			if stopped {
				marks = append(marks, Span{"!", "blocking"})
			}
		}
	}
	if r.Open > 0 {
		marks = append(marks, Span{fmt.Sprintf(" ?%d", r.Open), "question"})
	}
	if r.Trials > 0 {
		marks = append(marks, Span{" " + TrialMark, "question"})
	}
	if r.Blocking {
		marks = append(marks, Span{"!", "blocking"})
	}
	if r.Decisions > 0 {
		marks = append(marks, Span{fmt.Sprintf(" +%d", r.Decisions), "dim"})
	}
	marks = append(marks, remindSpans(r)...)
	switch {
	case r.Bay != "":
		// A bay's row shows no age; its item's row does.
	case r.Age > 0:
		mark, style := AgeMark(r.Age)
		marks = append(marks, Span{" " + mark, style})
	case (r.Desk || (r.Area && r.Folded)) && r.Tally.Aged > 0:
		mark, style := AgeMark(r.Tally.Oldest)
		marks = append(marks, Span{fmt.Sprintf(" %s%d", mark, r.Tally.Aged), style})
	}
	if r.Area && !r.Closed {
		marks = append(marks, loadSpans(r.Load)...)
	}
	switch {
	case r.Desk:
		return append([]Span{{"◆ " + deskLabel, "desk"}}, marks...)
	case r.Bay != "" && r.Gone:
		return []Span{{indent + "↳ " + r.bayText() + " (gone)", "dim"}}
	case r.Bay != "" && r.Mark == MarkNoBay:
		return []Span{{indent + "↳ " + r.bayText(), "bay"}}
	case r.Bay != "":
		symbol, style := r.Mark.Symbol()
		return append([]Span{{indent + "↳ ", "bay"}, {symbol, style}, {" " + r.bayText(), "bay"}}, marks...)
	case r.Area:
		fold := FoldOpen
		if r.Folded {
			fold = FoldFolded
		}
		if r.HotRow {
			// A pinned area folds only in the tree.
			fold = " "
		}
		if r.Closed {
			return append(append([]Span{{indent + fold + " " + r.Name, "closed"}}, remindSpans(r)...), closedTail(r)...)
		}
		if r.Half {
			spans := []Span{{indent + fold + " " + r.Name, "closed"}}
			if r.Mark == MarkNeedsYou {
				spans = append(spans, Span{" " + WaitingMark, "waiting"})
			}
			return append(append(spans, Span{"  " + r.Note, "dim"}), marks...)
		}
		if r.Empty {
			return append([]Span{{indent + fold + " " + r.Name + " (empty)", "dim"}}, marks...)
		}
		spans := []Span{{indent + fold + " " + r.Name, "area"}}
		if r.Folded {
			spans = append(spans, Span{fmt.Sprintf(" (%d)", r.Inside), "dim"})
		}
		return append(spans, marks...)
	}
	switch {
	case r.Half:
		return append(halfSpans(r, indent), marks...)
	case r.Closed:
		return append(append([]Span{{indent, ""}, {ClosedMark + " ", "dim"}, {r.Name, "closed"}}, remindSpans(r)...), closedTail(r)...)
	}
	symbol, style := r.Mark.Symbol()
	spans := append([]Span{{indent, ""}, {symbol, style}, {" " + r.Name, ""}}, marks...)
	if r.Gone {
		spans = append(spans, Span{" (bay gone)", "dim"})
	}
	if r.Left != "" {
		spans = append(spans, Span{" (not closed: " + r.Left + ")", "dim"})
	}
	if r.Level != "front" && r.Level != "" {
		spans = append(spans, Span{" (" + r.Level + ")", "dim"})
	}
	return spans
}

// The marks before an area's name, and before the hotlist's own row:
// FoldOpen when its rows are shown, FoldFolded when they are hidden.
const (
	FoldOpen   = "⌄"
	FoldFolded = "›"
)

// The marks after an area's name for the goals it holds: how many front
// goals it holds when they are over FrontLimit, how many are built and wait
// for the area to review and merge them, then its ideas and paused items,
// and how many of those are due for review.
const (
	LandMark   = "↑"
	IdeaMark   = "◇"
	PausedMark = "□"
	DueMark    = "↻"
)

// loadSpans draws an area's load: 9/7 when it holds nine front goals, ↑2
// for two goals built and waiting for the area's review, then ◇3 for three
// ideas, □2 for two paused items, and ↻1 for one of them due for review.
func loadSpans(l AreaLoad) []Span {
	var spans []Span
	if l.Over() {
		spans = append(spans, Span{fmt.Sprintf(" %d/%d", l.Front, FrontLimit), "blocking"})
	}
	if l.Review > 0 {
		spans = append(spans, Span{fmt.Sprintf(" %s%d", LandMark, l.Review), "question"})
	}
	if l.Ideas > 0 {
		spans = append(spans, Span{fmt.Sprintf(" %s%d", IdeaMark, l.Ideas), "dim"})
	}
	if l.Paused > 0 {
		spans = append(spans, Span{fmt.Sprintf(" %s%d", PausedMark, l.Paused), "dim"})
	}
	if l.Due > 0 {
		spans = append(spans, Span{fmt.Sprintf(" %s%d", DueMark, l.Due), "question"})
	}
	return spans
}

// halfSpans draws a half-closed item's row: ▶ in the mark column when the
// item needs the person and ⊡ otherwise, then its name, dim as a closed
// item's, and the reason a bay is left.
func halfSpans(r Row, indent string) []Span {
	mark := Span{ClosingMark, "dim"}
	if r.Mark == MarkNeedsYou {
		mark = Span{WaitingMark, "waiting"}
	}
	return []Span{{indent, ""}, mark, {" " + r.Name, "closed"}, {"  " + r.Note, "dim"}}
}

// remindSpans draws the row's reminder, ↺ and how long the conversation
// has waited, when it has one.
func remindSpans(r Row) []Span {
	if r.Remind == 0 {
		return nil
	}
	return []Span{{" " + RemindMark + r.Wait, RemindStyle(r.Remind)}}
}

// closedTail draws when and how a closed row's item was closed.
func closedTail(r Row) []Span {
	spans := []Span{{"  " + r.Note, "dim"}}
	if r.Decisions > 0 {
		spans = append(spans, Span{fmt.Sprintf(" +%d", r.Decisions), "dim"})
	}
	return spans
}

// bayText is the text of a bay's row: the bay's label, and in the hotlist
// the item's name before it.
func (r Row) bayText() string {
	label := r.Label
	if label == "" {
		label = r.Bay
	}
	if item, _, ok := strings.Cut(r.Name, " "); ok && r.HotRow {
		return item + " · " + label
	}
	return label
}

// WaitingMark is the mark of an item that needs the person, and of a
// bay's row while the bay needs the person. It is also drawn before the
// number of items that need the person after an area's name.
const WaitingMark = "▶"

// legendEntry is one line of the legend: a mark and what it means.
func legendEntry(mark Span, meaning string) Line {
	pad := strings.Repeat(" ", max(1, 16-TextWidth(mark.Text)))
	return Line{Spans: []Span{{"  ", ""}, mark, {pad + meaning, ""}}}
}

// MarkLegend explains the six marks that begin an item's row, which say
// who has the next move. It is the start of the legend.
func MarkLegend() []Line {
	item := func(m Mark, meaning string) Line {
		symbol, style := m.Symbol()
		return legendEntry(Span{symbol + " item", style}, meaning)
	}
	return []Line{
		item(MarkNeedsYou, "needs you: a question, a trial, a session"),
		item(MarkWorking, "an agent is busy, whatever the bay's state"),
		item(MarkOutside, "waits on something outside, such as a hold"),
		item(MarkLanding, "done and landing: its PR is open or merged"),
		item(MarkIdle, "idle: nothing is moving and nothing is asked"),
		item(MarkNoBay, "no bay yet: yours to start"),
	}
}

// Legend explains every mark and style of the rows, one line each. It
// begins with MarkLegend.
func Legend() []Line {
	return append(MarkLegend(), OtherLegend()...)
}

// OtherLegend is the legend after the six marks of MarkLegend.
func OtherLegend() []Line {
	entry := legendEntry
	return []Line{
		entry(Span{"?2", "question"}, "two questions wait for your answer"),
		entry(Span{TrialMark, "question"}, "a trial waits for you to try it"),
		entry(Span{"!", "blocking"}, "all work is stopped until you answer"),
		entry(Span{"+3", "dim"}, "three decisions made without you; see s"),
		entry(Span{"▁ ▃ ▅", "age"}, "you could advance it, and it has gone"),
		entry(Span{"▇", "oldest"}, "2, 4, 8 or 16 weekdays with no work on it"),
		entry(Span{"⌄ area ▅3", "age"}, "on the desk or a folded area: three items"),
		entry(Span{"", ""}, "show an age, and the oldest is this old"),
		entry(Span{RemindMark + "3h", "remind1"}, "a conversation has waited 3 hours on you"),
		entry(Span{RemindMark + "2d", "remind3"}, "the same, stronger after 4 hours and a day"),
		entry(Span{"› hotlist (2) " + RemindMark + "3", "area"}, "the hotlist folded: 2 pinned, 3 reminders"),
		entry(Span{"(paused)", "dim"}, "the item's level, when it is not front"),
		entry(Span{"⌄ area 9/7", "blocking"}, "nine front goals, over the limit of seven"),
		entry(Span{"⌄ area " + LandMark + "2", "question"}, "two built, waiting for the area to land them"),
		entry(Span{"⌄ area " + IdeaMark + "3 " + PausedMark + "2", "dim"}, "three ideas and two paused items in it"),
		entry(Span{"⌄ area " + DueMark + "2", "question"}, "two of them are due for review; see s"),
		entry(Span{ClosingMark + " item  3 files", "dim"}, "closing: closed, and a bay is left; why"),
		entry(Span{WaitingMark + " item  3 files", "waiting"}, "the same, and the bay needs you"),
		entry(Span{"⌄ area " + WaitingMark + "  3 files", "closed"}, "a closing area whose bay needs you"),
		entry(Span{ClosedMark + " item", "dim"}, "closed; c lists those of the last 14 days"),
		entry(Span{"(not closed: …)", "dim"}, "why its emptied bay could not be closed"),
		entry(Span{"(bay gone)", "dim"}, "the item's bay no longer exists"),
		entry(Span{"⌄ area", "area"}, "an area; "+FoldFolded+" when it is folded"),
		entry(Span{"⌄ area " + WaitingMark + "3", "waiting"}, "three items in the area need you; with !,"),
		entry(Span{"", ""}, "all work is stopped on one; ?2 and +3"),
		entry(Span{"", ""}, "after it are the area's own"),
		entry(Span{"⌄ area ●", "dim"}, "nothing in it needs you; its strongest"),
		entry(Span{"", ""}, "mark: ● before "+OutsideMark+" before ✓"),
		entry(Span{"↳ ● dock/bay", "bay"}, "one bay of an item that has several, with"),
		entry(Span{"", ""}, "its own mark"),
		entry(Span{"↳ " + WaitingMark + " dock/bay ?1", "waiting"}, "that bay needs you; it asked a question"),
		entry(Span{"◆ " + deskLabel, "desk"}, "the agent session for the whole tree"),
		entry(Span{AlertMark + "1", "blocking"}, "on the desk and at the foot: an alert about"),
		entry(Span{"", ""}, "the whole tree, such as a failing main"),
		entry(Span{ProblemMark + "2", "blocking"}, "on the desk and at the foot: docket doctor"),
		entry(Span{"", ""}, "finds two problems in docket's files"),
		entry(Span{"(fb)", ""}, "at the foot: paused and back items are"),
		entry(Span{"", ""}, "shown; (fbs): every level, ideas too"),
		entry(Span{"match", "match"}, "text the search found"),
		entry(Span{"'a", "key"}, "a mark on the row; type 'a to go to it"),
		entry(Span{"*2", "key"}, "row 2 of the hotlist; type 2 to go to it"),
		entry(Span{"shaded row", "shown"}, "the row the right side shows, when the"),
		entry(Span{"", ""}, "cursor is on another row of the same item"),
		entry(Span{"dim shaded row", "twin"}, "the row o goes to: the cursor's row in the"),
		entry(Span{"", ""}, "hotlist, or in its area"),
	}
}

// clipSpans shortens a line to width columns, ending it with "…".
func clipSpans(spans []Span, width int) []Span {
	total := 0
	for _, span := range spans {
		total += TextWidth(span.Text)
	}
	if width <= 0 || total <= width {
		return spans
	}
	var out []Span
	room := width - 1
	for _, span := range spans {
		if w := TextWidth(span.Text); w >= room {
			out = append(out, Span{clipText(span.Text, room) + "…", span.Style})
			return out
		} else {
			room -= w
		}
		out = append(out, span)
	}
	return out
}

// TextWidth is the number of terminal columns text takes up: wide
// characters take two, and combining marks and control characters none.
func TextWidth(text string) int {
	n := 0
	for _, r := range text {
		n += runeWidth(r)
	}
	return n
}

func runeWidth(r rune) int {
	switch {
	case r == 0 || unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Cf, r) || unicode.IsControl(r):
		return 0
	case r >= 0x1100 && r <= 0x115F, r >= 0x2E80 && r <= 0xA4CF, r >= 0xAC00 && r <= 0xD7A3,
		r >= 0xF900 && r <= 0xFAFF, r >= 0xFE30 && r <= 0xFE6F, r >= 0xFF00 && r <= 0xFF60,
		r >= 0xFFE0 && r <= 0xFFE6, r >= 0x1F300 && r <= 0x1F64F, r >= 0x1F680 && r <= 0x1F6FF,
		r >= 0x1F900 && r <= 0x1F9FF, r >= 0x1FA70 && r <= 0x1FAFF, r == 0x270A, r == 0x270B,
		r >= 0x20000 && r <= 0x3FFFD:
		return 2
	}
	return 1
}

// tailText returns text when it fits in width columns, and otherwise "…"
// followed by the end of text, so that what was typed last stays visible.
func tailText(text string, width int) string {
	if TextWidth(text) <= width {
		return text
	}
	room := max(width-1, 0)
	runes := []rune(text)
	n, k := 0, len(runes)
	for k > 0 && n+runeWidth(runes[k-1]) <= room {
		k--
		n += runeWidth(runes[k])
	}
	return "…" + string(runes[k:])
}

// clipText returns the longest start of text that is at most width columns.
func clipText(text string, width int) string {
	n := 0
	for k, r := range text {
		n += runeWidth(r)
		if n > width {
			return text[:k]
		}
	}
	return text
}
