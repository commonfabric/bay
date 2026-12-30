package docket

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/commonfabric/bay/internal/headless"
)

// RoundSource is what the page of a headless round is made from.
type RoundSource struct {
	Round  headless.Record
	Steps  []headless.Step
	Brief  string
	Result string
	Stderr string
	// Commits says what an implement round that has ended made, one fact
	// to a line.
	Commits string
	// WholeBrief shows all of the brief, not only its first lines.
	WholeBrief bool
	Now        time.Time
}

const (
	briefLines  = 4 // lines of the brief on the page before b is pressed
	outputLines = 5 // lines of a command's output, from its end
	stderrLines = 8
)

var escapeCodes = regexp.MustCompile(`\x1b(?:\[[0-9;:?<=>]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)?|.)`)

// plainText is text from a program without the codes that would move the
// terminal's cursor or change its colors.
func plainText(text string) string {
	text = strings.ReplaceAll(escapeCodes.ReplaceAllString(text, ""), "\t", "    ")
	return strings.Map(func(r rune) rune {
		if r != '\n' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, text)
}

// textLines wraps text and keeps the indentation of each of its lines.
func textLines(text, indent, style string, width int) []Line {
	var lines []Line
	for _, l := range strings.Split(strings.Trim(plainText(text), "\n"), "\n") {
		body := strings.TrimLeft(l, " ")
		in := indent + l[:len(l)-len(body)]
		for _, w := range Wrap(body, max(20, width-len(in))) {
			lines = append(lines, Line{Spans: []Span{{in + w, style}}})
		}
	}
	return lines
}

// lastLines draws the last n lines of a program's output, each on one line.
func lastLines(text, indent string, n int) []Line {
	all := strings.Split(strings.Trim(plainText(text), "\n"), "\n")
	if len(all) == 1 && strings.TrimSpace(all[0]) == "" {
		return nil
	}
	var lines []Line
	if skipped := len(all) - n; skipped > 0 {
		lines, all = append(lines, Line{Spans: []Span{{indent + "…", "dim"}}}), all[skipped:]
	}
	for _, l := range all {
		lines = append(lines, Line{Spans: []Span{{indent + l, "dim"}}})
	}
	return lines
}

// RoundPage draws the page of a headless round: what it is, its result once
// it has ended, its brief, and each thing its agent did.
func RoundPage(src RoundSource, width int) []Line {
	r := src.Round
	label, age := roundLabel(r, src.Now)
	lines := []Line{{Spans: []Span{{" " + label.Text, "heading"}, {age, "dim"}}}}
	about := []string{r.Dock + "/" + r.BayID, r.Program}
	if r.Model != "" {
		about = append(about, r.Model)
	}
	if r.Continues != "" {
		about = append(about, "continues "+r.Continues)
	}
	lines = append(lines, Line{Spans: []Span{{" " + strings.Join(about, " · "), "dim"}}})
	section := func(title string, body []Line) {
		if len(body) > 0 {
			lines = append(append(lines, Line{}, Line{Spans: []Span{{" " + title, "heading"}}}), body...)
		}
	}
	if r.Error != "" {
		section("Error", textLines(r.Error, "  ", "blocking", width))
	}
	if !r.Active() {
		if strings.TrimSpace(src.Result) == "" {
			section("Result", []Line{{Spans: []Span{{"  none", "dim"}}}})
		} else {
			section("Result", textLines(src.Result, "  ", "", width))
		}
		if src.Commits != "" {
			section("Commits", textLines(src.Commits, "  ", "", width))
		}
		if r.State != headless.Done {
			section("What the program printed as errors", lastLines(src.Stderr, "  ", stderrLines))
		}
	}
	brief := textLines(src.Brief, "  ", "", width)
	if more := len(brief) - briefLines; more > 1 && !src.WholeBrief {
		brief = append(brief[:briefLines:briefLines], Line{Spans: []Span{{fmt.Sprintf("  … %d more lines; b shows them", more), "dim"}}})
	}
	section("Brief", brief)
	var did []Line
	for _, s := range src.Steps {
		did = append(did, stepLines(s, r.Active(), width)...)
	}
	switch {
	case r.State == headless.Waiting:
		did = append(did, Line{Spans: []Span{{"  nothing yet: it waits to start", "dim"}}})
	case len(did) == 0:
		did = append(did, Line{Spans: []Span{{"  nothing yet", "dim"}}})
	}
	section("What it did", did)
	return lines
}

// stepLines draws a step. active says that the round runs; a step that had
// not ended when its round did is not drawn as running.
func stepLines(s headless.Step, active bool, width int) []Line {
	mark, style := "  ", ""
	switch s.Kind {
	case headless.StepMessage:
		return append(textLines(s.Text, "  ", "", width), Line{})
	case headless.StepCommand:
		mark = "$ "
	case headless.StepError:
		style = "blocking"
	case headless.StepThought, headless.StepTool:
		style = "dim"
	}
	lines := textLines(s.Text, "    ", style, width)
	first := &lines[0].Spans[0]
	first.Text = "  " + mark + strings.TrimPrefix(first.Text, "    ")
	switch {
	case s.Running && active:
		lines[len(lines)-1].Spans = append(lines[len(lines)-1].Spans, Span{"  running", "ready"})
	case s.Failed && s.Kind != headless.StepError:
		lines[len(lines)-1].Spans = append(lines[len(lines)-1].Spans, Span{"  failed", "blocking"})
	}
	return append(append(lines, lastLines(s.Output, "      ", outputLines)...), Line{})
}

// RoundAction is what the caller must do after a key on a round's page.
type RoundAction int

const (
	// RoundNone needs nothing beyond a redraw.
	RoundNone RoundAction = iota
	// RoundOpen asks the caller to open the round's conversation in a pane.
	RoundOpen
	// RoundBrief asks the caller to show all of the brief, or only its
	// first lines again.
	RoundBrief
)

// RoundView is the state of a round's page on the screen. While the round
// runs, the page stays at its end as the round goes on, until it is
// scrolled up. When the round ends there, the page goes to its start, where
// the result is.
type RoundView struct {
	lines     []Line
	top, body int
	atEnd     bool
	round     headless.Record
	notice    string
	unfocused bool
}

// SetFocused says whether the keyboard is in the page's pane.
func (v *RoundView) SetFocused(focused bool) { v.unfocused = !focused }

// SetNotice sets the line shown at the foot of the page until the next key.
func (v *RoundView) SetNotice(text string) { v.notice = text }

// SetPage replaces the page with the lines of the round r as it is now.
func (v *RoundView) SetPage(r headless.Record, lines []Line) {
	switch {
	case v.lines == nil:
		v.atEnd = r.Active()
	case v.round.Active() && !r.Active() && v.atEnd:
		v.atEnd, v.top = false, 0
	}
	v.round, v.lines = r, lines
}

// Key handles one key, named as ParseKeys names it.
func (v *RoundView) Key(key string) RoundAction {
	if strings.HasPrefix(key, "release:") {
		return RoundNone
	}
	v.notice = ""
	page := max(1, v.body-1)
	step, scrolls := map[string]int{"j": 1, "down": 1, "wheeldown": 1, "k": -1, "up": -1, "wheelup": -1,
		" ": page, "g": -len(v.lines), "G": len(v.lines)}[key]
	switch {
	case scrolls:
		end := max(0, len(v.lines)-v.body)
		v.top = max(0, min(v.top+step, end))
		v.atEnd = v.round.Active() && v.top == end
	case key == "b":
		v.atEnd, v.top = false, 0
		return RoundBrief
	case key == "o":
		if err := v.round.Continuable(); err != nil {
			v.notice = err.Error()
			return RoundNone
		}
		return RoundOpen
	case key == "s":
		v.notice = "a headless round has no window; this page is all there is to show"
	case key == "q" || key == "esc":
		v.notice = "Option-H goes back to the list"
	}
	return RoundNone
}

// Render draws the page as height lines of at most width columns, the last
// of them a bar.
func (v *RoundView) Render(width, height int) []Line {
	v.body = max(1, height-1)
	end := max(0, len(v.lines)-v.body)
	if v.atEnd {
		v.top = end
	}
	v.top = max(0, min(v.top, end))
	var out []Line
	for k := v.top; k < len(v.lines) && k < v.top+v.body; k++ {
		out = append(out, Line{Spans: clipSpans(v.lines[k].Spans, width)})
	}
	for len(out) < v.body {
		out = append(out, Line{})
	}
	var bar []Span
	switch {
	case v.notice != "":
		bar = []Span{{" " + v.notice, ""}}
	case v.unfocused:
		bar = []Span{{" " + PageFocusHint, "dim"}}
	default:
		hints := []string{"j k", "scroll", "b", "whole brief"}
		if v.round.Continuable() == nil {
			hints = append([]string{"o", "open its conversation"}, hints...)
		}
		bar = append([]Span{{" ", ""}}, keyHints(hints...)...)
	}
	return append(out, Line{Spans: clipSpans(bar, width), Bar: true})
}
