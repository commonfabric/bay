package docket

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// RecentDays is how many days something finished stays on a status page.
const RecentDays = 7

// PageEntry is one entry on a status page that a key can act on.
type PageEntry struct {
	Line int    // the index in Page.Lines of the entry's first line
	Item string // the item the entry belongs to
	ID   string
	Kind string // KindQuestion, KindTrial, KindDecision or KindAlert
	Bay  string // the bay the entry came from, as dock/bay, or ""
	Fix  string // on an alert, the item that owns the fix, or ""
	// ItemBays are the bays of the entry's item, as dock/bay.
	ItemBays []string
	// Recommended is, on a question, the words of its recommendation, or
	// "" when it gives none.
	Recommended string
}

// Page is the status page of one item or area.
type Page struct {
	Lines   []Line
	Entries []PageEntry
}

// PageSource is what a status page is built from.
type PageSource struct {
	StateDir  string
	Items     map[string]Item
	RootOrder []string
	Facts     Facts
	Now       time.Time
	// Problems are what docket doctor finds in docket's files. The page
	// for the whole tree lists them.
	Problems []DoctorFinding
	// Ages are the ages of the goals in front, by name.
	Ages map[string]Age
	// Start is what decides whether a session can be started for an item.
	Start StartFacts
	// Session holds lines about the session of the item or area the page
	// is for. The page shows them under the line with the item's mark.
	Session []string
}

// pageBuilder collects the lines of a page.
type pageBuilder struct {
	src   PageSource
	width int
	page  Page
}

func (b *pageBuilder) line(style, text string) {
	b.page.Lines = append(b.page.Lines, Line{Spans: []Span{{" " + text, style}}})
}

func (b *pageBuilder) blank() { b.page.Lines = append(b.page.Lines, Line{}) }

// heading starts a section.
func (b *pageBuilder) heading(text string) {
	b.blank()
	b.line("heading", text)
}

// text adds wrapped text under a section heading.
func (b *pageBuilder) text(style, text string) {
	b.indented(style, "  ", text)
}

func (b *pageBuilder) indented(style, indent, text string) {
	for _, l := range Wrap(text, max(20, b.width-len(indent)-2)) {
		b.line(style, indent+l)
	}
}

// ago says how long ago a time written by docket was: "today", "3h ago",
// "2d ago". An unreadable time gives "".
func (b *pageBuilder) ago(stamp string) string {
	at, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		return ""
	}
	switch d := b.src.Now.Sub(at); {
	case d < time.Hour:
		return "just now"
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

// recent reports whether a time written by docket, or a date, is within
// RecentDays of now.
func (b *pageBuilder) recent(stamp string) bool {
	at, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		if at, err = time.ParseInLocation("2006-01-02", stamp, b.src.Now.Location()); err != nil {
			return false
		}
	}
	return b.src.Now.Sub(at) < RecentDays*24*time.Hour
}

// short returns text on one line, cut to width columns with "…" when it
// is longer.
func short(text string, width int) string {
	text = strings.Join(strings.Fields(text), " ")
	if TextWidth(text) <= width {
		return text
	}
	return clipText(text, width-1) + "…"
}

// kindLabel names an entry's kind as the page writes it.
func kindLabel(kind string) string {
	switch kind {
	case KindTrial:
		return "trial"
	case KindDecision:
		return "decided without you"
	case KindAlert:
		return "alert"
	}
	return "question"
}

// entry adds one open entry: a line with its id and what it is, then its
// text.
func (b *pageBuilder) entry(item Item, q Question) {
	id := q.ID
	parts := []string{kindLabel(q.KindOf())}
	if ago := b.ago(q.Added); ago != "" {
		parts = append(parts, ago)
	}
	if q.Bay != "" {
		parts = append(parts, "from "+q.Bay)
	}
	if q.BlocksAll {
		parts = append(parts, "stops all work")
	}
	if q.Item != "" {
		fix := "fix: " + q.Item
		if owner, ok := b.src.Items[q.Item]; ok {
			stand := Stand(owner, b.src.Facts)
			symbol, _ := stand.Mark.Symbol()
			fix += " " + symbol + " " + stand.Words()
		}
		parts = append(parts, fix)
	}
	style := "question"
	switch q.KindOf() {
	case KindDecision:
		style = "ready"
	case KindAlert:
		style = "blocking"
	}
	b.page.Entries = append(b.page.Entries, PageEntry{Line: len(b.page.Lines), Item: item.Name,
		ID: q.ID, Kind: q.KindOf(), Bay: q.Bay, Fix: q.Item, ItemBays: item.BayRefs()})
	if q.KindOf() == KindQuestion {
		b.page.Entries[len(b.page.Entries)-1].Recommended = Recommendation(q.Text)
	}
	b.line(style, "  "+id+"  "+strings.Join(parts, " · "))
	b.indented("", "      ", q.FullText())
}

// closedEntries adds the item's entries closed within RecentDays, and
// reports whether there were any.
func (b *pageBuilder) closedEntries(item Item) bool {
	any := false
	for _, q := range item.Questions {
		if q.Open() || !b.recent(*q.Answered) {
			continue
		}
		any = true
		// A closed entry is kept short: the start of its text, and how it
		// was closed.
		text := fmt.Sprintf("%s %s (%s): %s", q.ClosedAs(), q.ID, (*q.Answered)[:min(10, len(*q.Answered))],
			short(q.FullText(), 2*b.width))
		if q.Answer != "" {
			text += " -> " + short(q.Answer, 2*b.width)
		}
		b.text("dim", text)
	}
	return any
}

// standingLine adds the line that shows an item's mark beside its state
// in words.
func (b *pageBuilder) standingLine(stand Standing) {
	symbol, style := stand.Mark.Symbol()
	b.indented(style, "", symbol+" "+stand.Words())
	b.sessionLines()
}

// sessionLines adds the lines about the session of the page's item.
func (b *pageBuilder) sessionLines() {
	for _, text := range b.src.Session {
		b.indented("dim", "", text)
	}
}

// sinceWhen says how long ago a time was, or "never" when none is known.
func (b *pageBuilder) sinceWhen(at time.Time) string {
	if at.IsZero() {
		return "never, as far as is recorded"
	}
	return b.ago(at.Format(time.RFC3339))
}

// ageText says when the item was last worked on.
func (b *pageBuilder) ageText(age Age) string {
	return fmt.Sprintf("you: %s; an agent: %s; %.0f weekdays counted",
		b.sinceWhen(age.Person), b.sinceWhen(age.Agent), math.Floor(Weekdays(age.Since, b.src.Now)))
}

// ages lists the items that show an age, the longest untouched first.
func (b *pageBuilder) ages(items []Item) {
	var aged []Item
	for _, item := range items {
		if b.src.Ages[item.Name].Level > 0 {
			aged = append(aged, item)
		}
	}
	if len(aged) == 0 {
		return
	}
	sort.SliceStable(aged, func(i, j int) bool {
		return b.src.Ages[aged[i].Name].Since.Before(b.src.Ages[aged[j].Name].Since)
	})
	b.heading("Untouched, the longest first")
	for _, item := range aged {
		age := b.src.Ages[item.Name]
		mark, style := AgeMark(age.Level)
		b.text(style, mark+" "+item.Name+": "+b.ageText(age))
	}
	b.text("dim", "Work on an item, or > to move it to back. docket hold --until puts it aside to a date.")
}

// bays adds a line for each of the item's bays: its lifecycle mark, word
// and meaning, and whether its session waits for input.
func (b *pageBuilder) bays(item Item) bool {
	refs := item.BayRefs()
	for _, ref := range refs {
		text := ref + ": "
		switch state := b.src.Facts.States[ref]; {
		case b.src.Facts.Missing[ref]:
			text += "this bay no longer exists"
		case state == "":
			text += "its session has set no state (bay state)"
		default:
			mark, meaning, _ := strings.Cut(stateMeaning(state), " ")
			text += mark + " " + state + ", " + meaning
		}
		if b.src.Facts.Waiting[ref] {
			text += "; its session stopped and waits for input"
		}
		b.text("bay", text)
	}
	return len(refs) > 0
}

// beneath lists the open items under parent, in the tree's order, with
// the items under each item after it.
func beneath(items map[string]Item, rootOrder []string, parent string) []Item {
	var out []Item
	for _, item := range Children(items, rootOrder, parent) {
		if item.Name == RootItem || item.Status == "closed" {
			continue
		}
		out = append(out, item)
		out = append(out, beneath(items, rootOrder, item.Name)...)
	}
	return out
}

// under reports whether the named item is beneath area in the tree. Every
// item is beneath the root.
func under(items map[string]Item, name, area string) bool {
	if area == RootItem {
		return name != RootItem
	}
	for seen := 0; seen < len(items); seen++ {
		parent := items[name].Parent
		if parent == nil {
			return false
		}
		if *parent == area {
			return true
		}
		name = *parent
	}
	return false
}

// closing is one line of docket's log that says an item was closed.
type closing struct {
	At      string `json:"at"`
	Event   string `json:"event"`
	Name    string `json:"name"`
	Outcome string `json:"outcome"`
}

// closings reads from docket's log the items closed within RecentDays,
// the latest first.
func (b *pageBuilder) closings() []closing {
	f, err := os.Open(filepath.Join(b.src.StateDir, "log.jsonl"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []closing
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scan.Scan() {
		var c closing
		if json.Unmarshal(scan.Bytes(), &c) == nil && c.Event == "closed" && b.recent(c.At) {
			out = append([]closing{c}, out...)
		}
	}
	return out
}

// levelNote says an item's level after its name when it is not front.
func levelNote(item Item) string {
	if item.Level != "" && item.Level != "front" {
		return " (" + item.Level + ")"
	}
	return ""
}

// StatusPage builds the status page of the named item or area, wrapped
// to width columns. The page of the root item is the page for the whole
// tree, and begins with the alerts.
//
// The page shows the item's mark beside its state in words, then: the
// picture (the State section of the item's record), what needs the
// person, what is in progress, what is left, and what finished recently.
// An area's page gathers the same from the area and the open items
// beneath it at every level. It begins with the area's purpose (the
// Purpose section of its record) and a list, in order, of the items that
// ask something of the person, with one line for each saying what is
// needed. The items whose session stopped with nothing asked follow in a
// list of their own.
func StatusPage(src PageSource, name string, width int) (Page, error) {
	item, ok := src.Items[name]
	if !ok {
		return Page{}, fmt.Errorf("docket has no item named %q", name)
	}
	b := &pageBuilder{src: src, width: width}
	record := filepath.Join(src.StateDir, "items", name, "record.md")
	state, err := recordSection(record, "State")
	if err != nil {
		return Page{}, err
	}
	if item.Kind == "area" {
		purpose, err := recordSection(record, "Purpose")
		if err != nil {
			return Page{}, err
		}
		b.area(item, purpose, state)
	} else {
		history, err := recordSection(record, "History")
		if err != nil {
			return Page{}, err
		}
		b.item(item, state, history)
	}
	return b.page, nil
}

// title adds the page's first lines: the name and title, and facts about
// the item.
func (b *pageBuilder) title(item Item) {
	name := item.Name
	if name == RootItem {
		name = "the whole tree"
	}
	b.indented("heading", "", name+": "+item.Title)
	facts := []string{item.Kind, item.Level}
	if item.Parent != nil {
		if parent, ok := b.src.Items[*item.Parent]; ok {
			facts = append(facts, "under "+parent.Name)
		}
	}
	if item.Status == "closed" {
		facts = append(facts, "closed")
	}
	if item.Name != RootItem {
		b.line("dim", strings.Join(facts, ", "))
	}
}

func (b *pageBuilder) item(item Item, state, history string) {
	b.title(item)
	b.standingLine(Stand(item, b.src.Facts))
	if age, ok := b.src.Ages[item.Name]; ok {
		mark, style := AgeMark(age.Level)
		if style == "" {
			style = "dim"
		}
		b.indented(style, "", strings.TrimSpace(mark+" Last worked on: "+b.ageText(age)))
	}

	b.heading("Picture")
	if state == "" {
		state = "The record has no State section."
	}
	b.text("", state)

	b.heading("Needs you")
	open := item.OpenEntries(KindQuestion, KindTrial, KindDecision)
	for _, q := range open {
		b.entry(item, q)
	}
	if len(open) == 0 {
		b.text("dim", "Nothing waits for you.")
	}

	b.heading("In progress")
	if !b.bays(item) {
		text := "No bay works on this item."
		if StartRefusal(b.src.Items, item.Name, b.src.Start) == "" {
			text += " S in the list starts a session for it."
		}
		b.text("dim", text)
	}
	for _, hold := range item.Holds {
		b.text("held", "Waits on: "+hold.On)
	}

	b.heading("Left")
	if item.Remaining != nil && *item.Remaining != "" {
		b.text("", *item.Remaining)
	} else {
		b.text("dim", "Not recorded. The item's session records it with: docket set "+item.Name+" --remaining \"...\"")
	}

	b.heading("Finished recently")
	any := b.closedEntries(item)
	for line := range strings.SplitSeq(history, "\n") {
		text := strings.TrimPrefix(strings.TrimSpace(line), "- ")
		if date, _, ok := strings.Cut(text, ":"); ok && b.recent(date) {
			b.text("dim", text)
			any = true
		}
	}
	if !any {
		b.text("dim", fmt.Sprintf("Nothing in the last %d days.", RecentDays))
	}
}

// needing is an item that needs the person, or has a decision to dismiss.
type needing struct {
	item  Item
	stand Standing
	open  []Question // its open questions, trials and decisions
	// waits says, for each of the item's bays whose lifecycle state waits
	// for the person, what that state means.
	waits []string
	// stopped is true when the item needs the person only because a
	// session stopped and waits for input: nothing is asked.
	stopped bool
	// left is what the item's record says is left: its remaining line, or
	// else the first line of the State section of its record.
	left string
}

// entryRank orders an item's open entries by how much they need the
// person: a question or trial that stops all work, a question, a trial,
// then a decision.
func entryRank(q Question) int {
	switch {
	case q.KindOf() == KindDecision:
		return 3
	case q.BlocksAll:
		return 0
	case q.KindOf() == KindQuestion:
		return 1
	}
	return 2
}

// need says what the item needs from the person, and counts the open
// entries the text does not name. The text names one entry and gives its
// text: the first question or trial that stops all work, or else the
// first question, or else the first trial. With no question or trial, an
// item with a bay whose lifecycle state waits for the person gives what
// that state means, and an item whose session stopped gives what is left.
// An item that only has decisions to dismiss names the first.
func (n needing) need() (text, also string) {
	var lead *Question
	left := map[string]int{}
	for k, q := range n.open {
		left[q.KindOf()]++
		if lead == nil || entryRank(q) < entryRank(*lead) {
			lead = &n.open[k]
		}
	}
	// A decision does not wait for the person, so a session that does
	// comes first.
	if lead != nil && lead.KindOf() == KindDecision && (len(n.waits) > 0 || n.stopped) {
		lead = nil
	}
	switch {
	case lead != nil:
		left[lead.KindOf()]--
		text = "answer " + lead.ID
		switch lead.KindOf() {
		case KindTrial:
			text = "try " + lead.ID
		case KindDecision:
			text = "dismiss or reverse " + lead.ID
		}
		if entryRank(*lead) == 0 {
			text += ", which stops all work"
		}
		text += ": " + lead.FullText()
	case len(n.waits) > 0:
		text = "its session is " + list(n.waits)
		if n.left != "" {
			text += ". Left: " + n.left
		}
	case n.left != "":
		text = "left: " + n.left
	default:
		text = "its record does not say what is left"
	}
	var more []string
	for _, kind := range []string{KindQuestion, KindTrial, KindDecision} {
		if left[kind] > 0 {
			more = append(more, count(left[kind], kind))
		}
	}
	if len(more) > 0 {
		also = " (also " + list(more) + ")"
	}
	return text, also
}

// needing lists the area and the items beneath it that need the person or
// have a decision to dismiss, in two lists. The first holds the items with
// something asked, in the order the page shows them: the items on which
// all work is stopped, then the others with a question, a trial or a bay
// that waits for the person, then the items with decisions only. The
// second holds the items whose session stopped with nothing asked. Within
// each group the items keep the order they are given in.
func (b *pageBuilder) needing(all []Item, stands map[string]Standing) (asked, stopped []needing) {
	var groups [4][]needing
	for _, item := range all {
		n := needing{item: item, stand: stands[item.Name],
			open: item.OpenEntries(KindQuestion, KindTrial, KindDecision)}
		if len(n.open) == 0 && n.stand.Mark != MarkNeedsYou {
			continue
		}
		refs := item.BayRefs()
		for _, ref := range refs {
			if state := b.src.Facts.States[ref]; !b.src.Facts.Missing[ref] && lifecycle[state] == MarkNeedsYou {
				_, meaning, _ := strings.Cut(stateMeaning(state), " ")
				// The bay is named only when the item has several.
				if len(refs) > 1 {
					meaning += " in " + ref
				}
				n.waits = append(n.waits, meaning)
			}
		}
		asks := n.stand.Questions+n.stand.Trials > 0
		n.stopped = n.stand.Mark == MarkNeedsYou && !asks && len(n.waits) == 0
		if !asks {
			if item.Remaining != nil && *item.Remaining != "" {
				n.left = *item.Remaining
			} else if state, err := recordSection(filepath.Join(b.src.StateDir, "items", item.Name, "record.md"), "State"); err == nil {
				n.left, _, _ = strings.Cut(state, "\n")
			}
		}
		group := 2
		switch {
		case n.stopped:
			group = 3
		case n.stand.Blocking:
			group = 0
		case n.stand.Mark == MarkNeedsYou:
			group = 1
		}
		groups[group] = append(groups[group], n)
	}
	return slices.Concat(groups[0], groups[1], groups[2]), groups[3]
}

func (b *pageBuilder) area(area Item, purpose, state string) {
	b.title(area)
	parent := area.Name
	if parent == RootItem {
		parent = ""
	}
	items := beneath(b.src.Items, b.src.RootOrder, parent)
	stands := map[string]Standing{}
	var tally Tally
	own := Stand(area, b.src.Facts)
	if own.Mark != MarkNoBay {
		tally.Add(own)
	}
	for _, item := range items {
		if item.Kind == "area" {
			if s := Stand(item, b.src.Facts); s.Mark != MarkNoBay {
				stands[item.Name] = s
				tally.Add(s)
			}
			continue
		}
		stands[item.Name] = Stand(item, b.src.Facts)
		tally.Add(stands[item.Name])
	}
	// The mark is the strongest among the items, beside what it means here.
	symbol, style := tally.Strongest.Symbol()
	where := " in this area"
	if area.Name == RootItem {
		where = " in the whole tree"
	}
	b.indented(style, "", symbol+" "+strings.Replace(tally.Words(), " here", where, 1))
	b.sessionLines()

	if area.Name == RootItem {
		if alerts := area.OpenEntries(KindAlert); len(alerts) > 0 {
			b.heading("Alerts")
			for _, q := range alerts {
				b.entry(area, q)
			}
		}
	}

	if area.Name == RootItem && len(b.src.Problems) > 0 {
		b.heading("Problems in docket's files")
		for _, f := range b.src.Problems {
			b.text("held", f.Text())
		}
		b.text("dim", "docket doctor lists them and says what would repair each.")
	}

	if purpose != "" {
		b.heading("Purpose")
		b.text("", purpose)
	} else if area.Name != RootItem {
		b.heading("Purpose")
		b.text("dim", "The record has no Purpose section.")
	}

	// The area's own standing is looked up with the others from here on.
	stands[area.Name] = own
	asked, stopped := b.needing(append([]Item{area}, items...), stands)
	name := func(item Item) string {
		if item.Name == area.Name {
			return "this area"
		}
		return item.Name + levelNote(item)
	}
	// oneLine adds an item's line. What is needed is cut to leave room for
	// the count of the other entries.
	oneLine := func(number string, n needing) {
		symbol, style := n.stand.Mark.Symbol()
		text, also := n.need()
		lead := number + symbol + " " + name(n.item) + ": "
		width := max(20, b.width-4)
		if room := width - TextWidth(lead) - TextWidth(also); room >= 20 {
			text = short(text, room)
		}
		b.line(style, "  "+short(lead+text+also, width))
	}

	b.heading("Needs you, in order")
	for k, n := range asked {
		oneLine(fmt.Sprintf("%d. ", k+1), n)
	}
	if len(asked) == 0 {
		b.text("dim", "Nothing is asked of you.")
	}
	if len(stopped) > 0 {
		b.heading("A session stopped, with nothing asked of you")
		for _, n := range stopped {
			oneLine("", n)
		}
	}

	b.heading("Picture")
	b.text("", tally.Counts()+", counting every level. The list counts the levels it shows.")
	if state != "" {
		b.text("", state)
	}

	// Each of the same items, in the same order, gets a line with its mark
	// and its state in words, then its entries.
	b.heading("Needs you, in full")
	for _, n := range slices.Concat(asked, stopped) {
		symbol, style := n.stand.Mark.Symbol()
		b.text(style, symbol+" "+name(n.item)+": "+n.stand.Words())
		for _, q := range n.open {
			b.entry(n.item, q)
		}
	}
	if len(asked)+len(stopped) == 0 {
		b.text("dim", "Nothing waits for you.")
	}

	section := func(title string, mark Mark, none string) {
		b.heading(title)
		any := false
		for _, item := range items {
			stand, ok := stands[item.Name]
			if !ok || stand.Mark != mark {
				continue
			}
			any = true
			symbol, style := mark.Symbol()
			text := symbol + " " + item.Name + levelNote(item) + ": " + item.Title
			if stand.Why != "" {
				text += " (" + stand.Why + ")"
			}
			b.text(style, text)
		}
		if !any {
			b.text("dim", none)
		}
	}
	b.ages(items)

	section("In progress", MarkWorking, "No agent is working.")
	if StartRefusal(b.src.Items, area.Name, b.src.Start) == "" {
		b.text("dim", "This area has no session of its own. S in the list starts one.")
	}
	section("Waiting outside", MarkOutside, "Nothing waits on something outside.")
	section("Landing", MarkLanding, "Nothing is landing.")

	b.heading("Left")
	any := false
	for _, item := range items {
		stand, ok := stands[item.Name]
		if !ok {
			continue
		}
		remaining := ""
		if item.Remaining != nil {
			remaining = *item.Remaining
		}
		if stand.Mark > MarkIdle && remaining == "" {
			continue
		}
		any = true
		symbol, style := stand.Mark.Symbol()
		text := symbol + " " + item.Name + levelNote(item) + ": " + item.Title
		if remaining != "" {
			text += ". Left: " + remaining
		}
		b.text(style, text)
	}
	if !any {
		b.text("dim", "No item is idle or without a bay, and none records what is left.")
	}

	b.heading("Finished recently")
	any = false
	if area.Name == RootItem {
		for _, q := range area.Questions {
			if !q.Open() && q.KindOf() == KindAlert && b.recent(*q.Answered) {
				b.text("dim", fmt.Sprintf("alert %s cleared (%s): %s -> %s", q.ID, (*q.Answered)[:min(10, len(*q.Answered))], q.Text, q.Answer))
				any = true
			}
		}
	}
	for _, c := range b.closings() {
		item, ok := b.src.Items[c.Name]
		if !ok || !under(b.src.Items, c.Name, area.Name) || item.Status != "closed" {
			continue
		}
		text := fmt.Sprintf("%s closed as %s (%s): %s", c.Name, c.Outcome, c.At[:min(10, len(c.At))], item.Title)
		if item.Note != "" {
			text += " -> " + item.Note
		}
		b.text("dim", text)
		any = true
	}
	if !any {
		b.text("dim", fmt.Sprintf("Nothing in the last %d days.", RecentDays))
	}
}

// recordSection returns the text under the "## title" heading of a record
// file, up to the next "## " heading. A missing file or section gives "".
func recordSection(path, title string) (string, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var lines []string
	inside := false
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "## ") {
			inside = strings.TrimSpace(strings.TrimPrefix(line, "## ")) == title
			continue
		}
		if inside {
			lines = append(lines, line)
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n")), nil
}

var (
	recommendRe    = regexp.MustCompile(`(?i)\b(?:i recommend|recommend(?:ed|ation)?(?: now| unchanged| updated)?)\s*[:,]?\s*([^.\n]+)`)
	confidenceRe   = regexp.MustCompile(`(?i)[,;]?\s*(?:with\s+)?(?:low|medium|high|medium-high)(?:\s+confidence)?\s*$`)
	markedOptionRe = regexp.MustCompile(`(?i)\(recommended\b`)
)

// Recommendation returns the words of a question's recommendation, such as
// "(a)" from "Recommended: (a), medium confidence", or "" when it gives
// none. A recommendation still pending is none. An option marked
// "(recommended)" gives "the option marked recommended".
func Recommendation(text string) string {
	for _, m := range recommendRe.FindAllStringSubmatchIndex(text, -1) {
		if m[0] > 0 && text[m[0]-1] == '(' {
			continue // "(recommended)" marks an option
		}
		words := strings.TrimSpace(text[m[2]:m[3]])
		lower := strings.ToLower(words)
		if !strings.HasPrefix(lower, "pending") && !strings.HasPrefix(lower, "once") {
			words = strings.TrimSpace(confidenceRe.ReplaceAllString(words, ""))
			words = strings.TrimRight(words, ",;: ")
			if words != "" {
				return words
			}
		}
		break
	}
	if markedOptionRe.MatchString(text) {
		return "the option marked recommended"
	}
	return ""
}
