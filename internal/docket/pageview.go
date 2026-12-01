package docket

import (
	"slices"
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
	notice   string
	starting *startPrompt // what S asks; nil when it asks nothing
	checking bool         // S waits for the branch to be checked; another key gives it up
	request  PageRequest
}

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
	// PageTree asks the caller to send the list the key !, which goes to
	// the status page for the whole tree, or back from it.
	PageTree
	// PageStart asks the caller to have the list start a session for
	// Request().Start.
	PageStart
	// PageCheck asks the caller to find out whether the branch of StartAsk
	// holds work that is not merged, and to call BranchChecked.
	PageCheck
)

// PageRequest says what a PageAction is about.
type PageRequest struct {
	Args []string // for PageRun, docket's arguments
	Item string   // for PageGo, the item to go to
	// Tell is set for a PageRun that answers or reverses Entry, which the
	// session that opened it has to act on.
	Tell  bool
	Entry PageEntry
	Start StartRequest // for PageStart, the session to start
}

// NewPageView returns the view of the status page of the named item.
func NewPageView(name string) *PageView { return &PageView{name: name, chosen: -1} }

// Request returns what the last action is about.
func (v *PageView) Request() PageRequest { return v.request }

// SetNotice sets the line shown at the foot of the page until the next key.
func (v *PageView) SetNotice(text string) { v.notice = text }

// StartAsk returns what S is to ask.
func (v *PageView) StartAsk() StartAsk { return v.page.Start }

// BranchChecked opens the prompt of S for ask, with its branch when that
// holds work that is not merged, unless another key was pressed since.
func (v *PageView) BranchChecked(ask StartAsk, unmerged bool) {
	if !v.checking || v.page.NoStart != "" {
		return
	}
	v.checking = false
	if !unmerged {
		ask.Branch = ""
	}
	v.starting = newStartPrompt(ask)
}

// SetPage replaces the page. The chosen entry stays chosen when the new
// page still has it; otherwise the entry at the same place is chosen.
func (v *PageView) SetPage(page Page) {
	was := PageEntry{}
	if v.chosen >= 0 && v.chosen < len(v.page.Entries) {
		was = v.page.Entries[v.chosen]
	}
	v.page = page
	// A question whether to start a session is given up when one can no
	// longer be started.
	if v.starting != nil && page.NoStart != "" {
		v.starting, v.notice = nil, page.NoStart
	}
	// A line being typed is given up when its entry has left the page, as
	// when another session closed it.
	if v.typing != "" && !slices.ContainsFunc(page.Entries, func(e PageEntry) bool {
		return e.Item == v.typingOn.Item && e.ID == v.typingOn.ID
	}) {
		v.notice = v.typingOn.Item + " " + v.typingOn.ID + " was closed elsewhere; the line you typed was not used: " + v.typed
		v.typing, v.typed = "", ""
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

// Key handles one key, named as ParseKeys names it.
func (v *PageView) Key(key string) PageAction {
	v.notice, v.checking = "", false
	v.request = PageRequest{}
	if v.typing != "" {
		return v.typeLine(key)
	}
	if p := v.starting; p != nil && key != "wheelup" && key != "wheeldown" {
		open, start, req := p.key(key)
		if open {
			return PageNone
		}
		v.starting = nil
		if start {
			v.request.Start = req
			return PageStart
		}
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
	switch key {
	case "o":
		return PageRecord
	case "S":
		if v.page.NoStart != "" {
			v.notice = v.page.NoStart
		} else if v.page.Start.Branch != "" {
			v.checking = true
			return PageCheck
		} else if len(v.page.Start.Docks) > 0 {
			v.starting = newStartPrompt(v.page.Start)
		}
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
		return PageGo
	case "d":
		if !chosen || entry.Kind != KindDecision {
			v.notice = "d dismisses a decision made without you; choose one with j and k"
			break
		}
		v.request.Args = []string{"dismiss", entry.Item, entry.ID}
		return PageRun
	case "y":
		switch {
		case chosen && entry.Kind == KindTrial:
			v.request.Args = []string{"answer", entry.Item, entry.ID, "accepted"}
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
			v.request.Args = []string{"answer", "--", entry.Item, entry.ID, text}
		case "reverse":
			v.request.Args = []string{"reverse", "--", entry.Item, entry.ID, text}
		case "change":
			v.request.Args = []string{"answer", "--", entry.Item, entry.ID, text}
		case "clear":
			v.request.Args = []string{"clear", "--", entry.ID, text}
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

// typingLabels says what each line being typed is for.
var typingLabels = map[string]string{
	"answer":  "your answer: ",
	"reverse": "what to do instead: ",
	"change":  "what to change: ",
	"clear":   "what fixed it: ",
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
	var bar []Span
	switch {
	case v.typing != "":
		label := " " + typingLabels[v.typing]
		bar = []Span{{label + tailText(v.typed, width-TextWidth(label)-1) + "_", ""}}
	case v.starting != nil:
		question := v.starting.question()
		keys := keyHints(question.keys...)
		// The keys are always shown; the question gives way to them.
		bar = []Span{{" ", ""}}
		if room := width - 3 - TextWidth(Line{Spans: keys}.String()); TextWidth(question.full) <= room {
			bar = []Span{{" " + question.full + "  ", ""}}
		}
		bar = append(bar, keys...)
	case v.notice != "":
		bar = []Span{{" " + v.notice, ""}}
	case v.record != nil:
		bar = append([]Span{{" ", ""}}, keyHints("j k", "scroll", "o", "back to the status page")...)
	default:
		hints := []string{"j k", "choose"}
		switch {
		case chosen && entry.Kind == KindDecision:
			hints = append(hints, "d", "dismiss", "r", "reverse", "enter", "its item")
		case chosen && entry.Kind == KindTrial:
			hints = append(hints, "y", "accept", "r", "say what to change", "enter", "its item")
		case chosen && entry.Kind == KindAlert:
			hints = append(hints, "c", "clear", "enter", "the item that owns the fix")
		case chosen && entry.Recommended != "":
			hints = append(hints, "a", "answer", "y", "accept: "+short(entry.Recommended, 30), "enter", "its item")
		case chosen:
			hints = append(hints, "a", "answer", "enter", "its item")
		default:
			hints = []string{"j k", "scroll", "enter", "the window"}
		}
		if len(v.page.Start.Docks) > 0 {
			hints = append(hints, "S", "start a session")
		}
		hints = append(hints, "o", "record", "s", "window")
		bar = append([]Span{{" ", ""}}, keyHints(hints...)...)
	}
	return append(lines, Line{Spans: clipSpans(bar, width), Bar: true}), cursor
}
