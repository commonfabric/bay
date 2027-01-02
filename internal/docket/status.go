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

	"github.com/commonfabric/bay/internal/manifest"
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
	// Options are, on a question, the options it was asked with, as
	// docket stored them.
	Options []Option
	// Advice is, on an item offered for review, the recommendation for
	// its review, or nil.
	Advice *Advice
}

// Option is one lettered or numbered option of a question: its label,
// such as "a" or "1", and its words.
type Option struct {
	Label string `json:"label"`
	Words string `json:"words"`
}

// Page is the status page of one item or area.
type Page struct {
	Lines   []Line
	Entries []PageEntry
	// Area is set on the page of an open area, whose session can be asked
	// for a new summary.
	Area bool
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
	// Found is what was found just now in the bays of a half-closed item,
	// by dock/bay. A nil entry found nothing that closing would lose.
	Found map[string]*manifest.CloseBlock
	// Looking has the bays that are being looked in, by dock/bay, of which
	// nothing is in Found yet.
	Looking map[string]bool
	// Ages are the ages of the goals in front, by name.
	Ages map[string]Age
	// Start is what decides whether a session can be started for an item.
	Start StartFacts
	// Session holds lines about the session of the item or area the page
	// is for. The page shows them under the line with the item's mark.
	Session []string
	// SummaryAsked is when the area's session was last asked for a new
	// summary, or zero.
	SummaryAsked time.Time
}

// pageBuilder collects the lines of a page.
type pageBuilder struct {
	src    PageSource
	width  int
	page   Page
	byName map[string]Item // from itemNames, made when first needed
	// unshown counts, by sightKind, the entries beneath an area that its
	// summary does not raise.
	unshown map[string]int
}

// noneHere is the line of a section that shows no entry of the kind: none,
// or that the entries the area's summary does not raise are counted below.
func (b *pageBuilder) noneHere(kind, none string) string {
	if n := b.unshown[kind]; n > 0 {
		return fmt.Sprintf("The summary raises no %s. \"Not shown here\" counts %d.", kind, n)
	}
	return none
}

// marked is text from item's record or entries with the state now of each
// entry it points to after the pointer.
func (b *pageBuilder) marked(item Item, text string) string {
	if len(item.PointsTo) == 0 {
		return text
	}
	if b.byName == nil {
		b.byName = itemNames(b.src.Items)
	}
	return MarkPointers(text, item, b.byName)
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

// closedEntries adds the item's entries closed within RecentDays, and
// reports whether there were any.
func (b *pageBuilder) closedEntries(item Item) bool {
	any := false
	for _, q := range item.Questions {
		if q.Open() || q.Minor() || !b.recent(*q.Answered) {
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
// and meaning, whether its session waits for input, and whether its agent
// is in the middle of a turn. When the bay has several agent panes, a line
// follows for each, and the bay's line says its session waits, or its
// agent is in a turn, only when no pane's line does.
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
		panes := b.src.Facts.Panes[ref]
		switch {
		case len(panes) == 1 && panes[0].OutOfQuota != "":
			text += "; its session is out of quota " + panes[0].OutOfQuota
		case b.src.Facts.Waiting[ref] && !(b.src.Facts.paneNamed(ref) && paneWaits(panes)):
			text += "; its session stopped and waits for input"
		}
		if b.src.Facts.Busy[ref] && !(b.src.Facts.paneNamed(ref) && paneBusy(panes)) {
			text += "; its agent is in the middle of a turn"
		}
		if block := b.src.Facts.Blocks[ref]; block != nil && item.Status != "closed" {
			text += "; bay could not close it: " + block.Short()
			if block.Detail != "" {
				text += " (" + block.Detail + ")"
			}
		}
		b.text("bay", text)
		if b.src.Facts.paneNamed(ref) && !b.src.Facts.Missing[ref] {
			for _, p := range panes {
				b.indented("bay", "    ", paneLine(ref, p))
			}
		}
	}
	return len(refs) > 0
}

// paneLine says in one line where one agent pane of a bay stands: its
// lifecycle state, whether its agent waits for input or is out of quota,
// and whether it is in the middle of a turn.
func paneLine(ref string, p PaneFacts) string {
	var parts []string
	if p.State == "" {
		parts = append(parts, "its agent has set no state")
	} else {
		mark, meaning, _ := strings.Cut(stateMeaning(p.State), " ")
		parts = append(parts, mark+" "+p.State+", "+meaning)
	}
	switch {
	case p.OutOfQuota != "":
		parts = append(parts, "out of quota "+p.OutOfQuota)
	case p.Waiting:
		parts = append(parts, "stopped and waits for input")
	}
	if p.Busy {
		parts = append(parts, "in the middle of a turn")
	}
	return ref + "/" + p.Name + ": " + strings.Join(parts, "; ")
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
// A page begins with the item's mark beside its state in words, and then
// what the person needs in order to act:
//
//   - "Where this stands": the first lines of the State section of the
//     item's record, with its date.
//   - "Decide": the open questions, whole: what is asked, the context, the
//     options, the recommendation, and the keys that answer it.
//   - "Acknowledge": the major decisions made without the person, whole,
//     and a count of the others.
//   - "Try": the open trials, whole.
//   - On an area's page, "From below": one line for each of the area's
//     children, saying what it raises and where it stands.
//
// The page of an area that has a summary begins with it, in place of "Where
// this stands". It shows the area's own entries and, of the entries beneath,
// those that the summary names under Decisions, and counts the others.
//
// The page of an area without one takes entries from the area and from each
// child: the open questions and trials and the major decisions of the child
// and of every open item beneath it, at most RaisedPerChild for a child. A
// key on an entry acts on the item the entry is on.
//
// The rest follows: the entries the first sections left out, what is in
// progress, what is left, and what finished recently.
func StatusPage(src PageSource, name string, width int) (Page, error) {
	item, ok := src.Items[name]
	if !ok {
		return Page{}, fmt.Errorf("docket has no item named %q", name)
	}
	b := &pageBuilder{src: src, width: width}
	record := filepath.Join(ItemDir(src.StateDir, item), "record.md")
	state, err := recordSection(record, "State")
	if err != nil {
		return Page{}, err
	}
	state = b.marked(item, state)
	if item.Kind == "area" {
		purpose, err := recordSection(record, "Purpose")
		if err != nil {
			return Page{}, err
		}
		b.area(item, b.marked(item, purpose), state)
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
		closed := "closed"
		if item.Outcome != nil {
			closed += " as " + *item.Outcome
		}
		if item.ClosedAt != "" {
			closed += " " + item.ClosedAt[:min(10, len(item.ClosedAt))]
		}
		if item.Note != "" {
			closed += ": " + item.Note
		}
		facts = append(facts, closed)
	}
	if item.Name != RootItem {
		b.line("dim", strings.Join(facts, ", "))
	}
}

// RaisedPerChild is the most entries an area's page takes from one of its
// children and the items beneath that child.
const RaisedPerChild = 5

// raised is an open entry with the item it is on.
type raised struct {
	item Item
	q    Question
}

// addedAt is when an entry was added, or the zero time when that is not
// recorded.
func addedAt(q Question) time.Time {
	at, _ := time.Parse(time.RFC3339, q.Added)
	return at
}

// urgency orders entries by how much they hold up: a question or trial
// that stops all work, a trial, a question, then a decision.
func urgency(q Question) int {
	switch {
	case q.KindOf() == KindDecision:
		return 3
	case q.BlocksAll:
		return 0
	case q.KindOf() == KindTrial:
		return 1
	}
	return 2
}

// weightRank orders entries of one kind by weight: major, normal, minor.
var weightRank = map[string]int{"major": 0, "normal": 1, "minor": 2}

// inOrder sorts entries by urgency, then by weight, then the oldest
// first. Entries that tie keep the order they are given in, which is the
// order of the tree.
func inOrder(list []raised) {
	sort.SliceStable(list, func(i, j int) bool {
		if a, b := urgency(list[i].q), urgency(list[j].q); a != b {
			return a < b
		}
		if a, b := weightRank[list[i].q.WeightOf()], weightRank[list[j].q.WeightOf()]; a != b {
			return a < b
		}
		return addedAt(list[i].q).Before(addedAt(list[j].q))
	})
}

// shown lists an item's open entries that a page shows: its questions and
// trials, and its decisions that are not minor.
func shown(item Item) []raised {
	var out []raised
	for _, q := range item.OpenEntries(KindQuestion, KindTrial, KindDecision) {
		if !q.Minor() {
			out = append(out, raised{item, q})
		}
	}
	return out
}

// only returns the entries for which keep is true.
func only(list []raised, keep func(Question) bool) []raised {
	var out []raised
	for _, r := range list {
		if keep(r.q) {
			out = append(out, r)
		}
	}
	return out
}

func isKind(kind string) func(Question) bool {
	return func(q Question) bool { return q.KindOf() == kind }
}

// from says where an entry came from when that is not the entry's own
// item: the item whose bay it was added from. An entry added from one of
// several bays of its own item names the bay.
func (b *pageBuilder) from(item Item, q Question) string {
	if q.Bay == "" {
		return ""
	}
	refs := item.BayRefs()
	if slices.Contains(refs, q.Bay) {
		if len(refs) > 1 {
			return "from " + q.Bay
		}
		return ""
	}
	var owners []string
	for name, other := range b.src.Items {
		if other.Status != "closed" && slices.Contains(other.BayRefs(), q.Bay) {
			owners = append(owners, name)
		}
	}
	if len(owners) == 1 {
		return "from " + owners[0]
	}
	return ""
}

// header adds the first line of an entry and makes the entry one the keys
// act on. The line names the entry by its item and id, which name it in
// any session.
func (b *pageBuilder) header(r raised) {
	item, q := r.item, r.q
	label := item.Name + " " + q.ID
	kind := kindLabel(q.KindOf())
	if weight := q.WeightOf(); weight != "normal" {
		kind += ", " + weight
	}
	parts := []string{kind}
	if ago := b.ago(q.Added); ago != "" {
		parts = append(parts, ago)
	}
	if from := b.from(item, q); from != "" {
		parts = append(parts, from)
	}
	if q.BlocksAll {
		parts = append(parts, "stops all work")
	}
	if q.Item != "" {
		fix := "fix: " + q.Item
		if owner, ok := b.src.Items[q.Item]; ok {
			stand := Stand(owner, b.src.Facts)
			symbol, _ := stand.Mark.Symbol()
			fix += " " + symbol + " " + stand.Mark.Meaning()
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
	entry := PageEntry{Line: len(b.page.Lines), Item: item.Name, ID: q.ID, Kind: q.KindOf(),
		Bay: q.Bay, Fix: q.Item, ItemBays: item.BayRefs()}
	if q.KindOf() == KindQuestion {
		entry.Recommended = Recommendation(q.Text)
		entry.Options = q.Options
	}
	b.page.Entries = append(b.page.Entries, entry)
	b.line(style, "  "+label+"  "+strings.Join(parts, " · "))
}

// entryIndent is the indent of an entry's text under its first line.
const entryIndent = "      "

// entry adds one open entry: a line with its id and what it is, then its
// text in full, without the keys.
func (b *pageBuilder) entry(item Item, q Question) {
	b.header(raised{item, q})
	b.body(raised{item, q})
}

// whole adds an entry's text in full, part by part, and the keys that act
// on it. No part is cut.
func (b *pageBuilder) whole(r raised) {
	b.body(r)
	b.keys(r.q)
}

// keys adds the line that says which keys act on an entry.
func (b *pageBuilder) keys(q Question) {
	text := "Keys: a types an answer."
	switch q.KindOf() {
	case KindDecision:
		text = "Keys: d acknowledges it and lets it stand. r reverses it: you type what to do instead."
	case KindTrial:
		text = "Keys: y accepts it. r says what to change."
	case KindAlert:
		text = "Keys: c clears it: you type what fixed it. Enter goes to the item that owns the fix."
	default:
		if rec := Recommendation(q.Text); rec != "" {
			text += " y accepts the recommendation: " + rec + "."
		}
		if len(q.Options) > 0 {
			text += " An answer that begins with one option's label, such as \"b: ...\", records that option; otherwise a key names it."
		}
		text += " Enter goes to its item."
	}
	b.indented("dim", entryIndent, text)
}

// body adds an entry's text in full, part by part, with the entries it
// points to marked. No part is cut.
func (b *pageBuilder) body(r raised) {
	const in = entryIndent
	q := r.q
	q.Text, q.Because = b.marked(r.item, q.Text), b.marked(r.item, q.Because)
	switch q.KindOf() {
	case KindDecision:
		b.indented("", in, "What: "+q.Text)
		if q.Because != "" {
			b.indented("", in, "Why: "+q.Because)
		}
	case KindTrial, KindAlert:
		b.indented("", in, q.Text)
	default:
		parts := QuestionParts(q.Text)
		if parts.Ask != "" {
			b.indented("", in, parts.Ask)
		}
		if parts.Context != "" {
			b.indented("", in, "Context: "+parts.Context)
		}
		if len(q.Options) > 0 {
			b.indented("", in, "Options:")
			for _, o := range q.Options {
				b.indented("", in+"  ", "("+o.Label+") "+o.Words)
			}
			if q.OptionsChanged != "" {
				b.indented("held", in, strings.TrimSpace("Its options were changed "+b.ago(q.OptionsChanged))+".")
			}
		} else if len(parts.Options) > 0 {
			b.indented("", in, "Options:")
			for _, option := range parts.Options {
				b.indented("", in+"  ", option)
			}
		}
		if parts.Recommendation != "" {
			b.indented("", in, "Recommendation: "+parts.Recommendation)
		}
		if len(parts.Lacks) > 0 {
			b.indented("held", in, "This question does not give "+list(parts.Lacks)+". It is shown as it was asked.")
		}
	}
}

// decide adds the "Decide" section: each open question that is not minor
// whole, with its keys, in the order inOrder gives, and a line that
// counts the minor questions, which canWait shows further down.
func (b *pageBuilder) decide(questions []raised) {
	b.heading("Decide")
	var minor int
	for _, r := range questions {
		if r.q.CanWait() {
			minor++
			continue
		}
		b.header(r)
		b.whole(r)
	}
	switch {
	case minor == len(questions) && minor == 0:
		b.text("dim", b.noneHere("question", "No question waits for you."))
	case minor == len(questions):
		b.text("dim", fmt.Sprintf("%s Further down, under \"Can wait\": %s.",
			b.noneHere("question", "No question waits for you."), count(minor, "minor question")))
	case minor > 0:
		b.text("dim", fmt.Sprintf("Further down, under \"Can wait\": %s.", count(minor, "minor question")))
	}
}

// canWait adds, further down the page, the minor questions: those whose
// answer would only override a recommendation the work goes on with.
func (b *pageBuilder) canWait(minor []raised) {
	if len(minor) == 0 {
		return
	}
	b.heading("Can wait")
	for _, r := range minor {
		b.header(r)
		b.whole(r)
	}
}

// acknowledge adds the "Acknowledge" section: the major decisions made
// without the person, whole, then a line that counts the others, and a
// count of the minor decisions recorded on owner, the page's item. below
// is how many more wait on the pages of the items beneath an area.
func (b *pageBuilder) acknowledge(owner Item, major []raised, normal, below int) {
	b.heading("Acknowledge")
	for _, r := range major {
		b.header(r)
		b.whole(r)
	}
	total := len(major) + normal
	var text string
	switch {
	case total == 0:
		text = b.noneHere("major decision", "Nothing decided without you waits here.")
	case len(major) == 0:
		text = fmt.Sprintf("%s not yet acknowledged, none major. Each is further down under \"Decided without you\".",
			count(normal, "decision"))
	case normal == 0:
		text = fmt.Sprintf("%s not yet acknowledged, shown above.", count(total, "major decision"))
	default:
		text = fmt.Sprintf("%s not yet acknowledged: %d major, shown above; %d further down under \"Decided without you\".",
			count(total, "decision"), len(major), normal)
	}
	b.text("dim", text)
	minor := 0
	for _, q := range owner.Questions {
		if q.Minor() {
			minor++
		}
	}
	if minor > 0 {
		b.text("dim", fmt.Sprintf("%d minor, recorded and not shown here: docket show %s", minor, owner.Name))
	}
	if below > 0 {
		b.text("dim", fmt.Sprintf("Not counted here: %d not yet acknowledged and not major, on the pages of items beneath this area. \"From below\" says which items.", below))
	}
}

// try adds the "Try" section: the open trials, whole.
func (b *pageBuilder) try(trials []raised) {
	b.heading("Try")
	for _, r := range trials {
		b.header(r)
		b.whole(r)
	}
	if len(trials) == 0 {
		b.text("dim", b.noneHere("trial", "Nothing waits for you to try."))
	}
}

// later adds, further down the page, the decisions that are not major.
func (b *pageBuilder) later(normal []raised) {
	if len(normal) == 0 {
		return
	}
	b.heading("Decided without you")
	for _, r := range normal {
		b.header(r)
		b.whole(r)
	}
}

var datedRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}`)

// StandsLines is how many lines of the State section a page shows under
// "Where this stands".
const StandsLines = 6

// stands adds the "Where this stands" section: the first lines of the
// State section of the item's record, with its date. The date is the one
// the State begins with, or else the day the record was last written. It
// reports whether the State is longer than what it shows.
func (b *pageBuilder) stands(item Item, state string) bool {
	title := "Where this stands"
	if !datedRe.MatchString(state) {
		if info, err := os.Stat(filepath.Join(ItemDir(b.src.StateDir, item), "record.md")); err == nil && state != "" {
			title += " (record last written " + info.ModTime().In(b.src.Now.Location()).Format("2006-01-02") + ")"
		}
	}
	b.heading(title)
	if state == "" {
		b.text("dim", "The record has no State section.")
		return false
	}
	lines := Wrap(state, max(20, b.width-4))
	// A State a little longer than that is shown whole.
	cut := len(lines) > StandsLines+2
	if cut {
		lines = lines[:StandsLines]
	}
	for _, l := range lines {
		b.line("", "  "+l)
	}
	if cut {
		b.text("dim", "The State goes on further down, under \"State, whole\".")
	}
	return cut
}

// firstLine returns the first line of the State section of an item's
// record, or "".
func (b *pageBuilder) firstLine(item Item) string {
	state, err := recordSection(filepath.Join(ItemDir(b.src.StateDir, item), "record.md"), "State")
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(state, "\n")
	return b.marked(item, strings.TrimSpace(line))
}

func (b *pageBuilder) item(item Item, state, history string) {
	b.title(item)
	if item.Status == "closed" {
		b.halfClosed(item)
	} else {
		b.standingLine(Stand(item, b.src.Facts))
		if age, ok := b.src.Ages[item.Name]; ok {
			mark, style := AgeMark(age.Level)
			if style == "" {
				style = "dim"
			}
			b.indented(style, "", strings.TrimSpace(mark+" Last worked on: "+b.ageText(age)))
		}
		b.notClosed(item)
	}

	cut := b.stands(item, state)
	open := shown(item)
	inOrder(open)
	major := only(open, Question.Major)
	normal := only(open, func(q Question) bool { return q.KindOf() == KindDecision && !q.Major() })
	b.decide(only(open, isKind(KindQuestion)))
	b.acknowledge(item, major, len(normal), 0)
	b.try(only(open, isKind(KindTrial)))
	b.canWait(only(open, Question.CanWait))
	b.later(normal)
	if cut {
		b.heading("State, whole")
		b.text("", state)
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

// child is what an area's page says about one of the area's children.
type child struct {
	item   Item
	mark   Mark
	raises []raised // the entries the area's page takes from it
	more   int      // the entries it could not take, over RaisedPerChild
	normal int      // the decisions that are not major, on it and beneath it
	// waits says, for each of its bays whose lifecycle state waits for the
	// person, what that state means.
	waits []string
	// stopped is true when it needs the person only because a session
	// stopped and waits for input: nothing is asked.
	stopped bool
}

// childOf works out what an area's page says about one child: the
// entries it raises, from the child and every open item beneath it, and
// where the child stands. It raises the open questions and trials and
// the major decisions, the most urgent first, and at most RaisedPerChild.
func (b *pageBuilder) childOf(item Item) child {
	c := child{item: item}
	group := append([]Item{item}, beneath(b.src.Items, b.src.RootOrder, item.Name)...)
	var tally Tally
	for _, one := range group {
		for _, r := range shown(one) {
			if r.q.KindOf() == KindDecision && !r.q.Major() {
				c.normal++
				continue
			}
			c.raises = append(c.raises, r)
		}
		if stand := Stand(one, b.src.Facts); one.Kind != "area" || stand.Mark != MarkNoBay {
			tally.Add(stand)
		}
	}
	c.mark = tally.Strongest
	inOrder(c.raises)
	if len(c.raises) > RaisedPerChild {
		c.more = len(c.raises) - RaisedPerChild
		c.raises = c.raises[:RaisedPerChild]
	}
	if item.Kind == "area" {
		return c
	}
	refs := item.BayRefs()
	for _, ref := range refs {
		if b.src.Facts.Missing[ref] {
			continue
		}
		// The bay is named only when the item has several, and the pane
		// only when the bay has several agent panes.
		where := func(pane string) string {
			switch {
			case pane != "" && len(refs) > 1:
				return " in " + ref + "/" + pane
			case pane != "":
				return " in pane " + pane
			case len(refs) > 1:
				return " in " + ref
			}
			return ""
		}
		f := b.src.Facts
		onPanes := false
		for _, p := range f.Panes[ref] {
			onPanes = onPanes || p.State != ""
			pane := ""
			if f.paneNamed(ref) {
				pane = p.Name
			}
			switch {
			case p.OutOfQuota != "":
				c.waits = append(c.waits, "out of quota "+p.OutOfQuota+where(pane))
			case lifecycle[p.State] == MarkNeedsYou:
				_, meaning, _ := strings.Cut(stateMeaning(p.State), " ")
				c.waits = append(c.waits, meaning+where(pane))
			}
		}
		if state := f.States[ref]; !onPanes && lifecycle[state] == MarkNeedsYou {
			_, meaning, _ := strings.Cut(stateMeaning(state), " ")
			c.waits = append(c.waits, meaning+where(""))
		}
	}
	stand := Stand(item, b.src.Facts)
	c.stopped = stand.Mark == MarkNeedsYou && stand.Questions+stand.Trials == 0 && len(c.waits) == 0 && len(c.raises) == 0
	return c
}

// line says in one line what a child raises and where it stands: what
// the area's page took from it, what it left, the decisions that wait on
// its own page, and the first line of the State section of its record.
func (b *pageBuilder) childLine(c child) {
	var raises []string
	for _, kind := range []struct {
		keep  func(Question) bool
		thing string
	}{{isKind(KindQuestion), "question"}, {isKind(KindTrial), "trial"}, {Question.Major, "major decision"}} {
		if n := len(only(c.raises, kind.keep)); n > 0 {
			raises = append(raises, count(n, kind.thing))
		}
	}
	var parts []string
	if len(raises) > 0 {
		parts = append(parts, "raises "+list(raises))
	}
	if c.more > 0 {
		parts = append(parts, fmt.Sprintf("%d more in %s", c.more, c.item.Name))
	}
	if len(c.waits) > 0 {
		parts = append(parts, "its session is "+list(c.waits))
	}
	if c.normal > 0 {
		parts = append(parts, count(c.normal, "decision")+" to acknowledge on its page")
	}
	text := strings.Join(parts, "; ")
	stands := b.firstLine(c.item)
	if c.item.Kind == "area" && c.item.Summary != nil {
		if p, err := recordPartsOf(b.src.StateDir, c.item); err == nil && p.summary != "" {
			stands = b.marked(c.item, summaryPart(p.summary, partNow))
		}
	}
	switch {
	case c.stopped && c.item.Remaining != nil && *c.item.Remaining != "":
		stands = "Left: " + *c.item.Remaining
	case stands == "":
		stands = c.item.Title
	}
	if text != "" {
		text += ". "
	}
	symbol, style := c.mark.Symbol()
	b.line(style, "  "+short(symbol+" "+c.item.Name+levelNote(c.item)+": "+text+stands, max(20, b.width-4)))
}

// summary adds the section with the area's summary, when it was written and
// what changed since, and returns its words. An area that has none gets a
// line that says so.
func (b *pageBuilder) summary(area Item) string {
	parts, err := recordPartsOf(b.src.StateDir, area)
	if err != nil {
		b.text("held", "Its summary cannot be read: "+err.Error())
		return ""
	}
	asked := ""
	if at := b.src.SummaryAsked; !at.IsZero() && b.src.Now.Sub(at) < SummaryEvery &&
		(area.Summary == nil || stamp(area.Summary.Confirmed).Before(at)) {
		asked = "Its session was asked for a new one at " + at.In(b.src.Now.Location()).Format("15:04") + "."
	}
	if area.Summary == nil || parts.summary == "" {
		if area.Status == "open" {
			b.indented("dim", "", strings.TrimSpace("No summary is written yet; u asks the area's session for one. "+asked))
		}
		return ""
	}
	if alerts := len(area.OpenEntries(KindAlert)); area.Name == RootItem && alerts > 0 {
		b.indented("blocking", "", plural(alerts, "alert is", "alerts are")+" open; see below the summary.")
	}
	title := "Summary, written " + b.ago(area.Summary.Written)
	if confirmed := b.ago(area.Summary.Confirmed); confirmed != b.ago(area.Summary.Written) {
		title += ", confirmed " + confirmed
	}
	b.heading(title)
	b.text("", b.marked(area, parts.summary))
	if area.Status != "open" {
		return parts.summary
	}
	changes, newer, err := SummaryChanges(b.src.StateDir, b.src.Items, b.src.RootOrder, area.Name)
	text := ChangesText(changes, newer)
	switch {
	case err != nil:
		b.text("held", "Whether it is out of date is not known: "+err.Error())
	case text != "":
		b.text("held", "Out of date: "+text+".")
	}
	var late []string
	_, areas := belowArea(b.src.Items, b.src.RootOrder, area.Name)
	for _, a := range areas {
		if changes, newer, err := SummaryChanges(b.src.StateDir, b.src.Items, b.src.RootOrder, a.Name); err == nil && len(changes)+len(newer) > 0 {
			late = append(late, a.Name)
		}
	}
	if len(late) > 0 {
		b.text("dim", "Out of date beneath: the summary of "+list(late)+".")
	}
	switch {
	case asked != "":
		b.text("dim", asked)
	case text != "":
		b.text("dim", "u asks for a new one now.")
	}
	return parts.summary
}

// sightKind names the kind of an entry that a summary can raise.
func sightKind(q Question) string {
	switch {
	case q.Major():
		return "major decision"
	case q.KindOf() == KindTrial:
		return "trial"
	}
	return "question"
}

// rankIn is the place of the entry in named, or the end when it is not there.
func rankIn(named []Pointer, r raised) int {
	if k := slices.Index(named, Pointer{Item: r.item.Name, ID: r.q.ID}); k >= 0 {
		return k
	}
	return len(named)
}

// raisedBy splits the open questions, trials and major decisions of a child
// and of the open items beneath it into those that named lists and the rest.
func (b *pageBuilder) raisedBy(kid Item, named []Pointer) (raises, rest []raised) {
	for _, one := range append([]Item{kid}, beneath(b.src.Items, b.src.RootOrder, kid.Name)...) {
		for _, q := range sightEntries(one) {
			if r := (raised{one, q}); rankIn(named, r) < len(named) {
				raises = append(raises, r)
			} else {
				rest = append(rest, r)
			}
		}
	}
	return raises, rest
}

// unseen returns what reports whether an entry was opened after the area's
// session read the facts of its summary. The session reads the entries of
// the area's own items, and of an area directly beneath that has no summary.
func (b *pageBuilder) unseen(area Item) func(raised) bool {
	if area.Summary == nil {
		return func(raised) bool { return false }
	}
	reads := map[string]bool{}
	own, areas := belowArea(b.src.Items, b.src.RootOrder, area.Name)
	for _, item := range own {
		reads[item.Name] = true
	}
	for _, a := range areas {
		reads[a.Name] = a.Summary == nil
	}
	return func(r raised) bool {
		return reads[r.item.Name] && !slices.Contains(area.Summary.Saw.Items[itemKey(r.item)].Entries, r.q.ID)
	}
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
	b.page.Area = area.Status == "open"
	summary := b.summary(area)

	if area.Name == RootItem {
		if alerts := area.OpenEntries(KindAlert); len(alerts) > 0 {
			b.heading("Alerts")
			for _, q := range alerts {
				b.header(raised{area, q})
				b.whole(raised{area, q})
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

	cut := false
	switch {
	case summary != "":
		cut = state != ""
	case state != "" || area.Name != RootItem:
		cut = b.stands(area, state)
	}
	if area.Status == "closed" {
		b.halfClosed(area)
	}
	b.halfBeneath(area)

	// The page takes the area's own entries, and from each child the
	// entries that child raises: those that the area's summary names, or
	// when it has none the most urgent ones.
	named := PointersIn(summaryPart(summary, partDecisions), b.src.Items)
	var notRaised, notSeen []string
	isUnseen := b.unseen(area)
	b.unshown = map[string]int{}
	var children []child
	open := shown(area)
	below := 0
	for _, kid := range Children(b.src.Items, b.src.RootOrder, parent) {
		if kid.Name == RootItem || kid.Status == "closed" {
			continue
		}
		c := b.childOf(kid)
		if summary != "" {
			raises, rest := b.raisedBy(kid, named)
			c.raises, c.more = raises, 0
			counts := map[string]int{}
			for _, r := range rest {
				b.unshown[sightKind(r.q)]++
				if isUnseen(r) {
					notSeen = append(notSeen, r.item.Name+" "+r.q.ID)
					continue
				}
				counts[sightKind(r.q)]++
			}
			var kinds []string
			for _, kind := range []string{"question", "trial", "major decision"} {
				if n := counts[kind]; n > 0 {
					kinds = append(kinds, count(n, kind))
				}
			}
			if len(kinds) > 0 {
				notRaised = append(notRaised, list(kinds)+" in "+kid.Name)
			}
		}
		children = append(children, c)
		open = append(open, c.raises...)
		below += c.normal
	}
	inOrder(open)
	sort.SliceStable(open, func(i, j int) bool { return rankIn(named, open[i]) < rankIn(named, open[j]) })
	major := only(open, Question.Major)
	normal := only(open, func(q Question) bool { return q.KindOf() == KindDecision && !q.Major() })
	b.decide(only(open, isKind(KindQuestion)))
	b.acknowledge(area, major, len(normal), below)
	b.try(only(open, isKind(KindTrial)))
	if len(notSeen)+len(notRaised) > 0 {
		b.heading("Not shown here")
		if len(notSeen) > 0 {
			b.text("question", "Opened since the summary was written: "+list(notSeen)+".")
		}
		if len(notRaised) > 0 {
			b.text("dim", "Not raised by this area's session: "+strings.Join(notRaised, "; ")+".")
		}
	}

	b.heading("From below")
	// The children that raise something come first, then the others. Each
	// group keeps the order of the tree.
	var stopped, quiet []child
	for _, c := range children {
		switch {
		case c.stopped:
			stopped = append(stopped, c)
		case len(c.raises) == 0 && len(c.waits) == 0:
			quiet = append(quiet, c)
		default:
			b.childLine(c)
		}
	}
	if len(children) == len(stopped)+len(quiet) {
		b.text("dim", "Nothing is raised from below.")
	}
	for _, c := range quiet {
		b.childLine(c)
	}
	if len(stopped) > 0 {
		b.heading("A session stopped, with nothing asked of you")
		for _, c := range stopped {
			b.childLine(c)
		}
	}

	b.review(area)
	b.canWait(only(open, Question.CanWait))
	b.later(normal)
	if cut {
		b.heading("State, whole")
		b.text("", state)
	}

	b.heading("In this area")
	b.text("", tally.Counts()+", counting every level. The list counts the levels it shows.")
	if purpose != "" {
		b.text("", "Purpose: "+purpose)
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

var sectionRe = regexp.MustCompile(`(?i)^## (summary|purpose|state|history|handoff)[\s\v\x1c-\x1f\x{85}\p{Z}]*$`)

// SectionOf returns the section of a record that the line begins, in small
// letters, or "" when it begins none. Docket reads a record by the same rule.
func SectionOf(line string) string {
	if m := sectionRe.FindStringSubmatch(line); m != nil {
		return strings.ToLower(m[1])
	}
	return ""
}

// recordSection returns the text under the "## title" heading of a record
// file, up to the next section. A missing file or section gives "".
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
		if section := SectionOf(line); section != "" {
			inside = section == strings.ToLower(title)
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
	confidenceRe   = regexp.MustCompile(`(?i)[,;]?\s*(?:with\s+)?\b(?:low|medium|high|medium-high)(?:\s+confidence)?\s*$`)
	markedOptionRe = regexp.MustCompile(`(?i)\(recommended\b`)
	// recommendLeadRe finds what may come between the start of a
	// sentence and a recommendation: "my" or "our" (group 1), "we" (group
	// 2), or an option's label (group 3), as in "(1) Recommended:".
	recommendLeadRe = regexp.MustCompile(`(?i)(?:\b(my|our)|\b(we)|(\((?:[a-z]|[1-9][0-9]?)\)))\s*$`)
	// optionLabelRe finds an option's label, such as "(b)".
	optionLabelRe = regexp.MustCompile(`\((?:[a-z]|[1-9][0-9]?)\)`)
	// leadLabelRe finds the label an answer begins with, in brackets as
	// in "(b) drop it" (group 1), or bare and followed by the end or a
	// stop as in "b", "b: drop it" or "b, but later" (group 2). "Option"
	// may come before it, and case does not matter, as in "Option B".
	leadLabelRe = regexp.MustCompile(`(?i)^\s*(?:option\s+)?(?:\(([a-z]|[1-9][0-9]?)\)|([a-z]|[1-9][0-9]?)(?:$|[:,;.)]))`)
	// nextLabelRe finds a bare label just after the one an answer begins
	// with, as in "a, b" or "a, and b.", where the end or a stop follows
	// it. A letter followed by a space, as in "b: a smaller change", is
	// a word, not a label.
	nextLabelRe = regexp.MustCompile(`(?i)^\s*(?:(?:and|or|plus|&|\+|/)\s*)?([a-z]|[1-9][0-9]?)(?:$|[:,;.)/])`)
)

// Recommendation returns the words of a question's recommendation, such as
// "(a)" from "Recommended: (a), medium confidence", or "" when it gives
// none. A recommendation begins a sentence, as a question's recommendation
// part does in QuestionParts; the word inside a sentence, as in "y accepts
// the recommendation" or "both can stand: recommend fixing it", is not
// one. Before it there may be "we recommend", or "my" or "our", or an
// option's label, followed by a colon, as in "My recommendation: (d)" or
// "(1) Recommended: infer it"; after a label, its words must not run into
// another label. One with nothing in front is taken before one with a word
// in front. A recommendation still pending is none. An option marked
// "(recommended)" gives "the option marked recommended".
func Recommendation(text string) string {
	found, led := "", "" // the words of the first with nothing in front, and of the first with a word in front
	for _, m := range recommendRe.FindAllStringSubmatchIndex(text, -1) {
		before := strings.TrimRight(text[:m[0]], " \t")
		word := strings.ToLower(strings.TrimSpace(text[m[0]:m[2]]))
		hasLead, ok := false, true
		for lead := recommendLeadRe.FindStringSubmatchIndex(before); lead != nil; lead = recommendLeadRe.FindStringSubmatchIndex(before) {
			hasLead = true
			switch {
			case lead[2] >= 0 && !strings.HasSuffix(word, ":"):
				ok = false // "my" or "our" without a colon
			case lead[4] >= 0 && word != "recommend":
				ok = false // "we" before anything but "recommend"
			case lead[6] >= 0 && (!strings.HasSuffix(word, ":") || optionLabelRe.MatchString(text[m[2]:m[3]])):
				ok = false // a label without a colon, or words that run into another label
			}
			before = strings.TrimRight(before[:lead[0]], " \t")
		}
		if !ok || before != "" && !strings.ContainsRune(".?!;\n", rune(before[len(before)-1])) {
			continue
		}
		if !hasLead {
			found = text[m[2]:m[3]]
			break
		}
		if led == "" {
			led = text[m[2]:m[3]]
		}
	}
	if found == "" {
		found = led
	}
	if words := recommendationWords(found); words != "" {
		return words
	}
	if markedOptionRe.MatchString(text) {
		return "the option marked recommended"
	}
	return ""
}

// NamedOption returns the option that text names, when it names exactly
// one of options. Text names an option when it begins with the option's
// label: "(b)" followed by anything, or "b" alone or followed by a colon,
// comma, semicolon, full stop or closing bracket, as in "b: drop it" or
// "b, but later". "Option" may come before the label, and case does not
// matter, as in "Option B". A bare label followed by a space is not one, since "a"
// begins many sentences. Text that begins with no label names none. Text
// that also names another option, by its label in brackets anywhere or by
// a bare label just after the first and followed by the end or a stop, as
// in "a, b" or "a or (b)", names more than one.
func NamedOption(text string, options []Option) (Option, bool) {
	m := leadLabelRe.FindStringSubmatchIndex(text)
	if m == nil {
		return Option{}, false
	}
	var label string
	if m[2] >= 0 {
		label = text[m[2]:m[3]]
	} else {
		label = text[m[4]:m[5]]
	}
	label = strings.ToLower(label)
	rest := strings.ToLower(text[m[1]:])
	named := []string{label}
	if n := nextLabelRe.FindStringSubmatch(rest); n != nil {
		named = append(named, n[1])
	}
	for _, l := range optionLabelRe.FindAllString(rest, -1) {
		named = append(named, strings.Trim(l, "()"))
	}
	var found Option
	ok := false
	for _, o := range options {
		if !slices.Contains(named, o.Label) {
			continue
		}
		if ok {
			return Option{}, false // more than one
		}
		found, ok = o, true
	}
	if !ok || found.Label != label {
		return Option{}, false
	}
	return found, true
}

// recommendationWords returns a recommendation's words without its
// confidence, or "" when the recommendation is still pending.
func recommendationWords(words string) string {
	words = strings.TrimSpace(words)
	lower := strings.ToLower(words)
	if strings.HasPrefix(lower, "pending") || strings.HasPrefix(lower, "once") {
		return ""
	}
	words = strings.TrimSpace(confidenceRe.ReplaceAllString(words, ""))
	return strings.TrimRight(words, ",;: ")
}

// review adds an area's Review section: whether the area holds more front
// goals than FrontLimit, how many ideas and paused items it holds, and the
// first MaxReviewed of those due for review, each with its recommendation.
// It adds nothing to an area with none of these, nor to the root.
func (b *pageBuilder) review(area Item) {
	if area.Name == RootItem {
		return
	}
	load := AreaLoads(b.src.Items, b.src.Facts, b.src.Now)[area.Name]
	if load.Ideas+load.Paused+load.Review == 0 && !load.Over() {
		return
	}
	b.heading("Review")
	if load.Over() {
		b.text("blocking", fmt.Sprintf("%d front goals, over the limit of %d. Pause one (> in the list), make one "+
			"an idea, or drop one.", load.Front, FrontLimit))
	}
	if waiting := WaitingToLand(b.src.Items, b.src.Facts, area.Name); len(waiting) > 0 {
		b.text("question", fmt.Sprintf("%s built and waiting for this area to review and merge: %s.",
			plural(len(waiting), "goal", "goals"), list(waiting)))
	}
	if load.Ideas+load.Paused == 0 {
		return
	}
	b.text("dim", fmt.Sprintf("%s and %s; %d due for review.", plural(load.Ideas, "idea", "ideas"),
		plural(load.Paused, "paused item", "paused items"), load.Due))
	due := DueForReview(b.src.Items, area.Name, b.src.Now)
	for _, it := range due[:min(len(due), MaxReviewed)] {
		parts := []string{it.Level}
		if ago := ""; it.Reviewed != nil {
			if ago = b.ago(*it.Reviewed); ago != "" {
				parts = append(parts, "reviewed "+ago)
			}
		} else if ago := b.ago(it.reviewedSince()); ago != "" {
			parts = append(parts, "not reviewed, "+it.Level+" since "+ago)
		}
		switch {
		case it.Kept == 1:
			parts = append(parts, "kept once")
		case it.Kept > 1:
			parts = append(parts, fmt.Sprintf("kept %d times", it.Kept))
		}
		b.page.Entries = append(b.page.Entries, PageEntry{Line: len(b.page.Lines), Item: it.Name, Kind: KindReview,
			ItemBays: it.BayRefs(), Advice: it.Advice})
		b.line("question", "  "+it.Name+"  "+strings.Join(parts, " · "))
		b.indented("", entryIndent, it.Title)
		purpose, _ := recordSection(filepath.Join(ItemDir(b.src.StateDir, it), "record.md"), "Purpose")
		if purpose = strings.TrimSpace(purpose); purpose != "" && purpose != it.Title {
			b.indented("", entryIndent, "Why: "+purpose)
		}
		if it.Advice != nil {
			by := ""
			if it.Advice.By == "docket" {
				by = " by docket"
			}
			b.indented("", entryIndent, "Recommended"+by+": "+it.Advice.Action+", "+it.Advice.Text)
		} else {
			b.indented("dim", entryIndent, "No recommendation yet; the area's session writes one.")
		}
		text := fmt.Sprintf("Keys: p promotes it to the front. l keeps it for %d days. x drops it: you type why.",
			ReviewDays)
		if len(it.BayRefs()) > 0 {
			text = fmt.Sprintf("Keys: p promotes it to the front. l keeps it for %d days. x closes it in the list, "+
				"which names its bays and what closing them loses.", ReviewDays)
		}
		if it.Advice != nil {
			text += " y does what is recommended."
		}
		b.indented("dim", entryIndent, text)
	}
	if more := len(due) - MaxReviewed; more > 0 {
		b.text("dim", fmt.Sprintf("%d more due; docket review %s lists them.", more, area.Name))
	}
	if len(due) == 0 {
		b.text("dim", "None is due for review.")
	}
}

// plural returns "1 one" when n is 1, and otherwise n and many.
func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
