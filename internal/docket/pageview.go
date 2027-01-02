package docket

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// PageView is the state of a status page on the screen: which entry is
// chosen, how far the page is scrolled, and the line being typed. It has
// no terminal or tmux dependency.
type PageView struct {
	name   string // the item or area the page is about
	page   Page
	record []Line // the item's whole record, while it is shown in place of the page
	chosen int    // the index of the chosen entry in page.Entries; -1 when there is none
	top    int    // first line drawn
	body   int    // lines the last Render had room for
	typing string // what the line being typed is for: "answer", "reverse", "change" or "clear"; else ""
	typed  string // the line typed so far
	// typingOn is the entry the line being typed is for. It is the entry
	// chosen when the typing began, whatever is chosen when it ends.
	typingOn PageEntry
	// choosing is an answer to a question that offers options, while the
	// view waits for the key of the option it chose; else "". The answer
	// is for typingOn.
	choosing string
	notice   string
	// held are notices that wait until no line is typed and no other notice
	// is shown.
	held []heldNotice
	// telling is true while a session is being told.
	telling bool
	request PageRequest
	// unfocused is true while the keyboard is in another pane.
	unfocused bool
	// pressed is where the left mouse button was last pressed, as
	// "line:column" on the screen, until it is released; else "".
	pressed string
	// quote is true after ' was typed, while the view waits for a second '.
	quote bool
}

// SetFocused says whether the keyboard is in the page's pane. While it is
// not, the bar names the key that brings it there in place of the page's
// keys.
func (v *PageView) SetFocused(focused bool) { v.unfocused = !focused }

// PageAction is what the caller must do after a key on a status page.
type PageAction int

const (
	// PageNone needs nothing beyond a redraw.
	PageNone PageAction = iota
	// PageRun asks the caller to run docket with Request().Args and to
	// build the page again. When Request().Tell is set and docket succeeds,
	// the caller also tells the session of Request().Entry's bay.
	PageRun
	// PageGo asks the caller to have the list go to the item
	// Request().Item and show its window.
	PageGo
	// PageWindow asks the caller to have the list show the row's window
	// in place of this page.
	PageWindow
	// PageRecord asks the caller to give the item's whole record to
	// ShowRecord.
	PageRecord
	// PageClose asks the caller to have the list go to the item
	// Request().Item and start closing it, as x does there: the list names
	// the item's bays and what closing them loses, and offers to keep them.
	PageClose
	// PageTree asks the caller to send the list the key !, which goes to
	// the status page for the whole tree, or back from it.
	PageTree
	// PageItem asks the caller to have the list go to the item
	// Request().Item and show its status page.
	PageItem
	// PageBack asks the caller to send the list the keys '', which go back
	// to the row the last jump left.
	PageBack
)

// PageRequest says what a PageAction is about.
type PageRequest struct {
	Args []string // for PageRun, docket's arguments
	Item string   // for PageGo, the item to go to
	// Tell is set for a PageRun that answers or reverses Entry, which the
	// session that opened it has to act on.
	Tell  bool
	Entry PageEntry
	// Done is, for a PageRun, the notice to show when docket succeeds, or
	// "".
	Done string
}

// NewPageView returns the view of the status page of the named item.
func NewPageView(name string) *PageView { return &PageView{name: name, chosen: -1} }

// Request returns what the last action is about.
func (v *PageView) Request() PageRequest { return v.request }

// SetNotice sets the line shown at the foot of the page until the next key.
func (v *PageView) SetNotice(text string) { v.notice = text }

// heldNotice is a notice not yet shown. needed is true when the person has
// to see it.
type heldNotice struct {
	text   string
	needed bool
}

// HoldNotice shows text as SetNotice does, but not before the person has
// finished the line being typed and pressed a key on the notice shown now.
// needed says that the person has to see it.
func (v *PageView) HoldNotice(text string, needed bool) {
	v.held = append(v.held, heldNotice{text, needed})
}

// Unshown returns the notices that the person has to see and that were not
// shown.
func (v *PageView) Unshown() []string {
	var texts []string
	for _, h := range v.held {
		if h.needed {
			texts = append(texts, h.text)
		}
	}
	return texts
}

// SetTelling says whether a session is being told. While one is, the bar
// says so when it has nothing else to show than the keys.
func (v *PageView) SetTelling(telling bool) { v.telling = telling }

// SetPage replaces the page. The chosen entry stays chosen when the new
// page still has it; otherwise the entry at the same place is chosen.
func (v *PageView) SetPage(page Page) {
	was := PageEntry{}
	if v.chosen >= 0 && v.chosen < len(v.page.Entries) {
		was = v.page.Entries[v.chosen]
	}
	v.page = page
	// A line being typed is given up when its entry has left the page, as
	// when another session closed it.
	if (v.typing != "" || v.choosing != "") && !slices.ContainsFunc(page.Entries, func(e PageEntry) bool {
		return e.Item == v.typingOn.Item && e.ID == v.typingOn.ID
	}) {
		typed := v.typed
		if v.choosing != "" {
			typed = v.choosing
		}
		gone := v.typingOn.Item + " " + v.typingOn.ID + " was closed elsewhere"
		if v.typingOn.Kind == KindReview {
			gone = v.typingOn.Item + " left the review"
		}
		v.notice = gone + "; the line you typed was not used: " + typed
		v.typing, v.typed, v.choosing = "", "", ""
	}
	// An option is asked for by the words shown. When the question was
	// reworded and its options changed, the words shown are no longer its
	// options, and nothing is recorded.
	if v.choosing != "" {
		for _, e := range page.Entries {
			if e.Item == v.typingOn.Item && e.ID == v.typingOn.ID && !slices.Equal(e.Options, v.typingOn.Options) {
				v.notice = v.typingOn.Item + " " + v.typingOn.ID + " was reworded and its options changed; read it again. " +
					"Nothing was recorded; the answer was: " + v.choosing
				v.choosing = ""
			}
		}
	}
	if len(page.Entries) == 0 {
		v.chosen = -1
		return
	}
	for k, e := range page.Entries {
		if e.Item == was.Item && e.ID == was.ID {
			v.chosen = k
			return
		}
	}
	v.chosen = max(0, min(v.chosen, len(page.Entries)-1))
}

// ShowRecord shows the item's whole record in place of the page, until o,
// q or Esc.
func (v *PageView) ShowRecord(lines []Line) {
	v.record, v.top = lines, 0
	if len(lines) == 0 {
		v.record = []Line{{}}
	}
}

// entry returns the chosen entry, and false when there is none.
func (v *PageView) entry() (PageEntry, bool) {
	if v.record != nil || v.chosen < 0 || v.chosen >= len(v.page.Entries) {
		return PageEntry{}, false
	}
	return v.page.Entries[v.chosen], true
}

// lines returns what is drawn: the page, or the record.
func (v *PageView) lines() []Line {
	if v.record != nil {
		return v.record
	}
	return v.page.Lines
}

// choose moves the choice by delta entries and brings the chosen entry
// into sight. With no entry to move to, it scrolls one line.
func (v *PageView) choose(delta int) {
	k := v.chosen + delta
	if v.record != nil || k < 0 || k >= len(v.page.Entries) {
		v.top += delta
		return
	}
	v.show(k)
}

// show chooses entry k and brings it into sight.
func (v *PageView) show(k int) {
	v.chosen = k
	line := v.page.Entries[k].Line
	if line < v.top {
		v.top = line
	}
	// Keep the entry's first line and some of its text in sight.
	if room := max(1, v.body); line+2 >= v.top+room {
		v.top = line + 3 - room
	}
	if k == 0 && line < max(1, v.body) {
		v.top = 0
	}
}

// click chooses the entry drawn at the screen position at, given as
// "line:column". A click on a line that belongs to no entry, or on the
// bar, chooses nothing.
func (v *PageView) click(at string) {
	text, _, _ := strings.Cut(at, ":")
	line, err := strconv.Atoi(text)
	if err != nil || line < 0 || line >= v.body || v.record != nil {
		return
	}
	if k := v.entryAt(v.top + line); k >= 0 {
		v.chosen = k
	}
}

// entryAt returns the index of the entry that the page line belongs to,
// or -1 when it belongs to none. An entry's lines run from its first line
// to the line before the next blank line or the next entry.
func (v *PageView) entryAt(line int) int {
	if line >= len(v.page.Lines) {
		return -1
	}
	found := -1
	for k, e := range v.page.Entries {
		if e.Line <= line && (found < 0 || e.Line > v.page.Entries[found].Line) {
			found = k
		}
	}
	if found < 0 {
		return -1
	}
	for l := v.page.Entries[found].Line; l <= line; l++ {
		if strings.TrimSpace(v.page.Lines[l].String()) == "" {
			return -1
		}
	}
	return found
}

// Key handles one key, named as ParseKeys names it.
func (v *PageView) Key(key string) PageAction {
	v.notice = ""
	v.request = PageRequest{}
	if v.choosing != "" {
		return v.chooseOption(key)
	}
	if v.typing != "" {
		return v.typeLine(key)
	}
	// A click is a press and a release at the same place. A release
	// elsewhere ends a drag, which selects text and chooses nothing.
	if at, ok := strings.CutPrefix(key, "click:"); ok {
		v.pressed = at
		return PageNone
	}
	if at, ok := strings.CutPrefix(key, "release:"); ok {
		if at == v.pressed {
			v.click(at)
		}
		v.pressed = ""
		return PageNone
	}
	quote := v.quote
	v.quote = false
	if key == "'" {
		if quote {
			return PageBack
		}
		v.quote = true
		v.notice = "' again goes back to the row the last jump left"
		return PageNone
	}
	switch key {
	case "j", "down":
		v.choose(1)
		return PageNone
	case "k", "up":
		v.choose(-1)
		return PageNone
	case "wheeldown":
		v.top++
		return PageNone
	case "wheelup":
		v.top--
		return PageNone
	case " ":
		v.top += max(1, v.body-1)
		return PageNone
	case "g":
		v.top = 0
		return PageNone
	case "G":
		v.top = len(v.lines())
		return PageNone
	}
	if v.record != nil {
		if key == "o" || key == "q" || key == "esc" {
			v.record, v.top = nil, 0
		}
		return PageNone
	}
	entry, chosen := v.entry()
	if chosen && entry.Kind == KindReview {
		if action, ok := v.reviewKey(key, entry); ok {
			return action
		}
	}
	switch key {
	case "o":
		return PageRecord
	case "s":
		return PageWindow
	case "!":
		return PageTree
	case "q", "esc":
		v.notice = "s shows the row's window again; a row with no window keeps its page"
	case "enter":
		v.request.Item = v.name
		if chosen {
			v.request.Item = entry.Item
			if entry.Fix != "" {
				v.request.Item = entry.Fix
			}
		}
		// An entry of another item goes to that item's status page, where
		// all of its entries are. '' comes back.
		if chosen && entry.Fix == "" && entry.Item != v.name {
			return PageItem
		}
		return PageGo
	case "d":
		if !chosen || entry.Kind != KindDecision {
			v.notice = "d dismisses a decision made without you; choose one with j and k"
			break
		}
		v.request.Args = []string{"dismiss", entry.Item, entry.ID}
		return PageRun
	case "D":
		return v.dismissAll(entry, chosen)
	case "A":
		k := slices.IndexFunc(v.page.Entries, func(e PageEntry) bool { return e.Gathered })
		switch {
		case k >= 0:
			v.show(k)
		case v.name == RootItem:
			v.notice = "no decision waits in any item, apart from those under Acknowledge"
		default:
			v.notice = "A goes to the decisions of every item, on the page for the whole tree; ! shows that page"
		}
	case "y":
		switch {
		case chosen && entry.Kind == KindTrial:
			v.request.Args = []string{"answer", entry.Item, entry.ID, "accepted"}
		case chosen && entry.Kind == KindQuestion && entry.Recommended != "" && len(entry.Options) > 0:
			v.typingOn = entry
			return v.answerWithOption("Accepted the recommendation: "+entry.Recommended, entry.Recommended)
		case chosen && entry.Kind == KindQuestion && entry.Recommended != "":
			v.request.Args = []string{"answer", "--", entry.Item, entry.ID,
				"Accepted the recommendation: " + entry.Recommended}
		case chosen && entry.Kind == KindQuestion:
			v.notice = "this question gives no recommendation to accept; a types an answer"
			return PageNone
		default:
			v.notice = "y accepts a trial or a question's recommendation; choose one with j and k"
			return PageNone
		}
		v.request.Tell, v.request.Entry = true, entry
		return PageRun
	case "a":
		if !chosen || entry.Kind != KindQuestion {
			v.notice = "a answers a question; choose one with j and k"
			break
		}
		v.typing, v.typingOn = "answer", entry
	case "r":
		switch {
		case chosen && entry.Kind == KindDecision:
			v.typing, v.typingOn = "reverse", entry
		case chosen && entry.Kind == KindTrial:
			v.typing, v.typingOn = "change", entry
		default:
			v.notice = "r reverses a decision, or says what to change after a trial; choose one with j and k"
		}
	case "c":
		if !chosen || entry.Kind != KindAlert {
			v.notice = "c clears an alert; choose one with j and k"
			break
		}
		v.typing, v.typingOn = "clear", entry
	}
	return PageNone
}

// typeLine handles a key while a line is typed.
func (v *PageView) typeLine(key string) PageAction {
	switch key {
	case "esc":
		v.typing, v.typed = "", ""
	case "backspace":
		if r := []rune(v.typed); len(r) > 0 {
			v.typed = string(r[:len(r)-1])
		}
	case "enter":
		text := strings.TrimSpace(v.typed)
		if text == "" {
			return PageNone
		}
		// "--" ends docket's options, so that a line that begins with a
		// dash is taken as text.
		entry := v.typingOn
		v.request.Tell, v.request.Entry = v.typing != "clear", entry
		switch v.typing {
		case "answer":
			if len(entry.Options) > 0 {
				v.typing, v.typed = "", ""
				v.request = PageRequest{}
				return v.answerWithOption(text, text)
			}
			v.request.Args = []string{"answer", "--", entry.Item, entry.ID, text}
		case "reverse":
			v.request.Args = []string{"reverse", "--", entry.Item, entry.ID, text}
		case "change":
			v.request.Args = []string{"answer", "--", entry.Item, entry.ID, text}
		case "clear":
			v.request.Args = []string{"clear", "--", entry.ID, text}
		case "drop":
			v.request = reviewRequest("drop", entry, text)
		}
		v.typing, v.typed = "", ""
		return PageRun
	default:
		if len([]rune(key)) == 1 {
			v.typed += key
		}
	}
	return PageNone
}

// dismissAll asks the caller to dismiss every decision of entry's item that
// the page shows, apart from the major ones. It names them, so that one
// recorded since the page was built is not dismissed.
func (v *PageView) dismissAll(entry PageEntry, chosen bool) PageAction {
	if !chosen || entry.Kind != KindDecision {
		v.notice = "D dismisses every decision of an item; choose one of them with j and k"
		return PageNone
	}
	var ids []string
	first, major := -1, 0
	for k, e := range v.page.Entries {
		switch {
		case e.Item != entry.Item || e.Kind != KindDecision:
		case e.Major:
			major++
		default:
			if first < 0 {
				first = k
			}
			ids = append(ids, e.ID)
		}
	}
	if len(ids) == 0 {
		v.notice = "only major decisions of " + entry.Item + " are shown here; d dismisses one"
		return PageNone
	}
	// What follows the item's decisions takes the place of the first.
	v.show(first)
	v.request.Args = append([]string{"dismiss", entry.Item}, ids...)
	v.request.Done = fmt.Sprintf("dismissed %s of %s", count(len(ids), "decision"), entry.Item)
	if major > 0 {
		v.request.Done += fmt.Sprintf("; %d major left, d on each", major)
	}
	v.request.Done += ": " + strings.Join(ids, ", ")
	return PageRun
}

// answerWithOption records answer to v.typingOn, a question that offers
// options, with the option that names picks out. When names picks out no
// option, or more than one, the view asks which option the answer chose.
func (v *PageView) answerWithOption(answer, names string) PageAction {
	if o, ok := NamedOption(names, v.typingOn.Options); ok {
		v.recordOption(answer, o)
		return PageRun
	}
	v.choosing = answer
	return PageNone
}

// recordOption asks the caller to record answer to v.typingOn with the
// option o. The view sends the label with the words it showed, so that
// docket refuses the answer when the question's options are no longer
// those words, as when another session reworded it.
func (v *PageView) recordOption(answer string, o Option) {
	entry := v.typingOn
	option := o.Label
	if o.Words != "" {
		option += ": " + o.Words
	}
	v.request = PageRequest{Args: []string{"answer", "--option", option, "--",
		entry.Item, entry.ID, answer}, Tell: true, Entry: entry}
}

// chooseOption handles a key while the view waits for the option an
// answer chose: the option's label, n when it chose none, or Esc, which
// records nothing.
func (v *PageView) chooseOption(key string) PageAction {
	entry, answer := v.typingOn, v.choosing
	if key == "esc" {
		v.choosing = ""
		v.notice = "nothing was recorded; the answer was: " + answer
		return PageNone
	}
	for _, o := range entry.Options {
		if key == o.Label {
			v.choosing = ""
			v.recordOption(answer, o)
			return PageRun
		}
	}
	if key == "n" {
		v.choosing = ""
		v.request = PageRequest{Args: []string{"answer", "--no-option", "--", entry.Item, entry.ID, answer},
			Tell: true, Entry: entry}
		return PageRun
	}
	return PageNone
}

// optionKeys returns the bar while the view waits for an option's key:
// the keys first, so that a narrow bar still shows them, then each
// option's words.
func optionKeys(options []Option) []Span {
	labels := make([]string, len(options))
	words := make([]string, len(options))
	for k, o := range options {
		labels[k] = o.Label
		words[k] = o.Label + ": " + o.Words
	}
	spans := append([]Span{{" which option?  ", ""}},
		keyHints(strings.Join(labels, " "), "chosen", "n", "none", "esc", "cancel")...)
	return append(spans, Span{"  ·  " + strings.Join(words, "  ·  "), "dim"})
}

// typingLabels says what each line being typed is for.
var typingLabels = map[string]string{
	"answer":  "your answer: ",
	"reverse": "what to do instead: ",
	"change":  "what to change: ",
	"clear":   "what fixed it: ",
	"drop":    "why drop it: ",
}

// reviewKey handles a key on an item offered for review: p promotes it, l
// keeps it, x types why it is dropped, and y does what its recommendation
// says. To drop an item that has bays, x and y go to the list's close,
// which names the bays and what closing them loses. ok is false for any
// other key, which is handled as on any entry.
func (v *PageView) reviewKey(key string, entry PageEntry) (PageAction, bool) {
	switch key {
	case "p":
		v.request = reviewRequest("promote", entry, "")
	case "l":
		v.request = reviewRequest("keep", entry, "")
	case "x":
		if len(entry.ItemBays) > 0 {
			v.request.Item = entry.Item
			return PageClose, true
		}
		v.typing, v.typingOn = "drop", entry
		return PageNone, true
	case "y":
		if entry.Advice == nil {
			v.notice = "nothing is recommended for " + entry.Item + " yet; p promotes, l keeps, x drops"
			return PageNone, true
		}
		if entry.Advice.Action == "drop" && len(entry.ItemBays) > 0 {
			v.request.Item = entry.Item
			return PageClose, true
		}
		v.request = reviewRequest(entry.Advice.Action, entry, entry.Advice.Text)
		if v.request.Args == nil {
			v.notice = "the recommendation for " + entry.Item + " is " + entry.Advice.Action + ", which the view cannot do"
			return PageNone, true
		}
	default:
		return PageNone, false
	}
	return PageRun, true
}

// reviewRequest returns the request that reviews an item: promote, keep,
// or drop with why. Args is nil for any other action.
func reviewRequest(action string, entry PageEntry, why string) PageRequest {
	switch action {
	case "promote":
		return PageRequest{Args: []string{"promote", "--", entry.Item}, Done: entry.Item + " is now at the front"}
	case "keep":
		return PageRequest{Args: []string{"keep", "--", entry.Item},
			Done: fmt.Sprintf("%s is kept; it is due again in %d days", entry.Item, ReviewDays)}
	case "drop":
		return PageRequest{Args: []string{"drop", "--in-list", "--", entry.Item, why}, Done: entry.Item + " is dropped"}
	}
	return PageRequest{}
}

// Render draws the page as height lines of at most width columns. The
// last line is a bar: the line being typed, a notice, or a reminder of
// the keys for the chosen entry. The second result is the index of the
// chosen entry's line, or -1 when it is out of sight or there is none.
func (v *PageView) Render(width, height int) ([]Line, int) {
	v.body = max(1, height-1)
	all := v.lines()
	v.top = max(0, min(v.top, len(all)-v.body))
	var lines []Line
	for k := v.top; k < len(all) && k < v.top+v.body; k++ {
		lines = append(lines, Line{Spans: clipSpans(all[k].Spans, width)})
	}
	for len(lines) < v.body {
		lines = append(lines, Line{})
	}
	cursor := -1
	entry, chosen := v.entry()
	if chosen && entry.Line >= v.top && entry.Line < v.top+v.body {
		cursor = entry.Line - v.top
	}
	if v.choosing == "" && v.typing == "" && v.notice == "" && len(v.held) > 0 {
		v.notice, v.held = v.held[0].text, v.held[1:]
	}
	var bar []Span
	switch {
	case v.choosing != "":
		bar = optionKeys(v.typingOn.Options)
	case v.typing != "":
		label := " " + typingLabels[v.typing]
		bar = []Span{{label + tailText(v.typed, width-TextWidth(label)-1) + "_", ""}}
	case v.notice != "":
		bar = []Span{{" " + v.notice, ""}}
	case v.telling:
		bar = []Span{{" telling the session …", "dim"}}
	case v.unfocused:
		bar = []Span{{" " + PageFocusHint, "dim"}}
	case v.record != nil:
		bar = append([]Span{{" ", ""}}, keyHints("j k", "scroll", "o", "back to the status page")...)
	default:
		hints := []string{"j k", "choose"}
		switch {
		case chosen && entry.Kind == KindDecision:
			hints = append(hints, "d", "dismiss", "D", "all of its item", "r", "reverse", "enter", "its item")
		case chosen && entry.Kind == KindTrial:
			hints = append(hints, "y", "accept", "r", "say what to change", "enter", "its item")
		case chosen && entry.Kind == KindAlert:
			hints = append(hints, "c", "clear", "enter", "the item that owns the fix")
		case chosen && entry.Kind == KindReview && entry.Advice != nil:
			hints = append(hints, "y", entry.Advice.Action, "p", "promote", "l", "keep", "x", "drop", "enter", "its item")
		case chosen && entry.Kind == KindReview:
			hints = append(hints, "p", "promote", "l", "keep", "x", "drop", "enter", "its item")
		case chosen && entry.Recommended != "":
			hints = append(hints, "a", "answer", "y", "accept: "+short(entry.Recommended, 30), "enter", "its item")
		case chosen:
			hints = append(hints, "a", "answer", "enter", "its item")
		default:
			hints = []string{"j k", "scroll", "enter", "the window"}
		}
		hints = append(hints, "o", "record", "s", "window")
		bar = append([]Span{{" ", ""}}, keyHints(hints...)...)
	}
	return append(lines, Line{Spans: clipSpans(bar, width), Bar: true}), cursor
}
