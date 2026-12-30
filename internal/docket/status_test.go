package docket

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStandFollowsTheFirstRuleThatMatches(t *testing.T) {
	closed := "2026-11-27T10:00:00-08:00"
	bay := []Site{{"bay", "bay/b1"}}
	two := []Site{{"bay", "bay/b1"}, {"bay", "bay/b2"}}
	for _, c := range []struct {
		name  string
		item  Item
		facts Facts
		mark  Mark
		words string
	}{
		{"a question", Item{Work: "running", Sites: bay, Questions: []Question{{}, {Answered: &closed}}},
			Facts{States: map[string]string{"bay/b1": "building"}}, MarkNeedsYou, "needs you: a question"},
		{"a blocking question and a trial", Item{Sites: bay, Questions: []Question{{BlocksAll: true}, {}, {Kind: KindTrial}}},
			Facts{}, MarkNeedsYou, "needs you: 2 questions and a trial; all work is stopped until you answer"},
		{"a bay that waits for a judgement", Item{Work: "running", Sites: two},
			Facts{States: map[string]string{"bay/b2": "judging"}}, MarkNeedsYou,
			"needs you: the session in bay/b2 is 🐤 waiting for the person to judge the result"},
		{"a session that stopped", Item{Work: "running", Sites: bay},
			Facts{Waiting: map[string]bool{"bay/b1": true}}, MarkNeedsYou,
			"needs you: its session stopped and waits for input"},
		{"a decision does not change the mark", Item{Work: "running", Sites: bay, Questions: []Question{{Kind: KindDecision}, {Kind: KindDecision}}},
			Facts{}, MarkWorking, "an agent is working; 2 decisions made without you"},
		{"an alert is not a question", Item{Sites: bay, Questions: []Question{{Kind: KindAlert}}},
			Facts{}, MarkIdle, "idle: nothing is moving and nothing is asked"},
		{"a bay that is building", Item{Work: "ready", Sites: two},
			Facts{States: map[string]string{"bay/b2": "building"}}, MarkWorking, "an agent is working: 🧱 building"},
		{"a hold wins over a bay that is building", Item{Work: "held", Sites: bay, Holds: []Hold{{On: "a review"}}},
			Facts{States: map[string]string{"bay/b1": "building"}}, MarkOutside, "waits on something outside: a review"},
		{"a hold wins over a bay that last waited for the person", Item{Work: "held", Sites: two, Holds: []Hold{{On: "another item"}}},
			Facts{States: map[string]string{"bay/b1": "judging"}, Waiting: map[string]bool{"bay/b2": true}},
			MarkOutside, "waits on something outside: another item"},
		{"a question wins over a hold", Item{Work: "held", Sites: bay, Holds: []Hold{{On: "a review"}}, Questions: []Question{{}}},
			Facts{States: map[string]string{"bay/b1": "judging"}}, MarkNeedsYou,
			"needs you: a question and its session is 🐤 waiting for the person to judge the result"},
		{"running with no lifecycle state", Item{Work: "running", Sites: bay}, Facts{}, MarkWorking, "an agent is working"},
		{"a hold", Item{Work: "held", Sites: bay, Holds: []Hold{{On: "a review"}, {On: "CI"}}},
			Facts{States: map[string]string{"bay/b1": "pr"}}, MarkOutside, "waits on something outside: a review; CI"},
		{"stacked", Item{Work: "running", Sites: bay},
			Facts{States: map[string]string{"bay/b1": "stacked"}}, MarkOutside,
			"waits on something outside: 📚 stacked on unmerged work"},
		{"held by hand", Item{Work: "held"}, Facts{}, MarkOutside, "waits on something outside"},
		{"a busy agent in a bay that looks after a PR", Item{Work: "running", Sites: bay},
			Facts{States: map[string]string{"bay/b1": "pr"}, Busy: map[string]bool{"bay/b1": true}}, MarkWorking,
			"an agent is working: its agent is in the middle of a turn; the bay's state is 🦚 looking after an open PR"},
		{"a busy agent in a bay that watches CI", Item{Work: "ready", Sites: bay},
			Facts{States: map[string]string{"bay/b1": "ci"}, Busy: map[string]bool{"bay/b1": true}}, MarkWorking,
			"an agent is working: its agent is in the middle of a turn; the bay's state is 👀 watching CI"},
		{"a busy agent in a bay that has merged", Item{Work: "ready", Sites: bay},
			Facts{States: map[string]string{"bay/b1": "merged"}, Busy: map[string]bool{"bay/b1": true}}, MarkWorking,
			"an agent is working: its agent is in the middle of a turn; the bay's state is 🪻 merged and doing follow-ups"},
		{"a busy agent in a stacked bay", Item{Work: "ready", Sites: bay},
			Facts{States: map[string]string{"bay/b1": "stacked"}, Busy: map[string]bool{"bay/b1": true}}, MarkWorking,
			"an agent is working: its agent is in the middle of a turn; the bay's state is 📚 stacked on unmerged work"},
		{"a busy agent in a bay that waits for review", Item{Work: "ready", Sites: bay},
			Facts{States: map[string]string{"bay/b1": "review"}, Busy: map[string]bool{"bay/b1": true}}, MarkWorking,
			"an agent is working: its agent is in the middle of a turn; the bay's state is " + stateMeaning("review")},
		{"a busy agent in a bay with no state", Item{Work: "ready", Sites: bay},
			Facts{Busy: map[string]bool{"bay/b1": true}}, MarkWorking, "an agent is working: its agent is in the middle of a turn"},
		{"a busy agent in the second bay", Item{Work: "ready", Sites: two},
			Facts{States: map[string]string{"bay/b1": "pr"}, Busy: map[string]bool{"bay/b2": true}}, MarkWorking,
			"an agent is working: the agent in bay/b2 is in the middle of a turn"},
		{"a bay that is building names its state over a busy agent", Item{Work: "ready", Sites: two},
			Facts{States: map[string]string{"bay/b1": "pr", "bay/b2": "building"}, Busy: map[string]bool{"bay/b1": true}}, MarkWorking,
			"an agent is working: 🧱 building"},
		{"a question wins over a busy agent", Item{Work: "running", Sites: bay, Questions: []Question{{}}},
			Facts{States: map[string]string{"bay/b1": "pr"}, Busy: map[string]bool{"bay/b1": true}}, MarkNeedsYou, "needs you: a question"},
		{"a bay waiting for a judgement wins over a busy agent", Item{Work: "running", Sites: two},
			Facts{States: map[string]string{"bay/b2": "judging"}, Busy: map[string]bool{"bay/b1": true}}, MarkNeedsYou,
			"needs you: the session in bay/b2 is 🐤 waiting for the person to judge the result"},
		{"a hold wins over a busy agent", Item{Work: "held", Sites: bay, Holds: []Hold{{On: "a review"}}},
			Facts{States: map[string]string{"bay/b1": "pr"}, Busy: map[string]bool{"bay/b1": true}}, MarkOutside,
			"waits on something outside: a review"},
		{"a busy agent in a bay that is gone", Item{Work: "ready", Sites: bay},
			Facts{Missing: map[string]bool{"bay/b1": true}, Busy: map[string]bool{"bay/b1": true}}, MarkNoBay, "no bay: nobody is working on it"},
		{"a PR, though docket says running", Item{Work: "running", Sites: bay},
			Facts{States: map[string]string{"bay/b1": "pr"}}, MarkLanding, "done and landing: 🦚 looking after an open PR"},
		{"only the primary bay lands the item", Item{Work: "ready", Sites: two},
			Facts{States: map[string]string{"bay/b2": "merged"}}, MarkIdle, "idle: nothing is moving and nothing is asked"},
		{"a bay and nothing else", Item{Work: "ready", Sites: bay}, Facts{}, MarkIdle, "idle: nothing is moving and nothing is asked"},
		{"no bay", Item{Work: "ready"}, Facts{}, MarkNoBay, "no bay: nobody is working on it"},
		{"a bay that is gone", Item{Work: "ready", Sites: bay},
			Facts{Missing: map[string]bool{"bay/b1": true}, States: map[string]string{"bay/b1": "building"}},
			MarkNoBay, "no bay: nobody is working on it"},
	} {
		got := Stand(c.item, c.facts)
		if got.Mark != c.mark || got.Words() != c.words {
			t.Errorf("%s: mark %v, %q\nwant mark %v, %q", c.name, got.Mark, got.Words(), c.mark, c.words)
		}
	}
}

func TestATallyDrawsTheNumberThatNeedThePersonOrElseTheStrongestMark(t *testing.T) {
	var tally Tally
	if token, _ := tally.Token(); token != "" {
		t.Errorf("an empty tally draws %q", token)
	}
	tally.Add(Standing{Mark: MarkIdle})
	tally.Add(Standing{Mark: MarkNoBay})
	if token, _ := tally.Token(); token != "" {
		t.Errorf("idle items draw %q", token)
	}
	tally.Add(Standing{Mark: MarkLanding})
	if token, style := tally.Token(); token != "✓" || style != "dim" {
		t.Errorf("landing: %q %q", token, style)
	}
	tally.Add(Standing{Mark: MarkOutside})
	if token, _ := tally.Token(); token != "‖" {
		t.Errorf("outside is stronger than landing: %q", token)
	}
	tally.Add(Standing{Mark: MarkWorking})
	if token, _ := tally.Token(); token != "●" || tally.Words() != "an agent is working here; nothing needs you" {
		t.Errorf("working is stronger than outside: %q %q", token, tally.Words())
	}
	tally.Add(Standing{Mark: MarkNeedsYou})
	if token, _ := tally.Token(); token != "▶1" || tally.Words() != "an item here needs you" {
		t.Errorf("one needs the person: %q %q", token, tally.Words())
	}
	var other Tally
	other.Add(Standing{Mark: MarkNeedsYou, Blocking: true})
	tally.Merge(other)
	if token, style := tally.Token(); token != "▶2!" || style != "waiting" {
		t.Errorf("two need the person: %q %q", token, style)
	}
	if got := tally.Counts(); got != "7 items: 2 need you, 1 working, 1 waits outside, 1 landing, 2 idle or with no bay" {
		t.Errorf("counts = %q", got)
	}
}

// drawn returns the list's rows as text, by row name.
func drawn(s *Sidebar) map[string]string {
	out := map[string]string{}
	for _, r := range s.Rows() {
		out[r.Name] = Line{Spans: rowSpans(r)}.String()
	}
	return out
}

func TestARowDrawsOneMarkAndWhatNeedsThePersonAfterItsName(t *testing.T) {
	items := tree()
	restart := items["restart"]
	restart.Questions = []Question{{}, {}, {Kind: KindTrial, BlocksAll: true}, {Kind: KindDecision}}
	items["restart"] = restart
	sidebar := items["sidebar"]
	sidebar.Questions = []Question{{Kind: KindDecision}, {Kind: KindDecision}, {Kind: KindDecision}}
	items["sidebar"] = sidebar
	images := items["images"]
	images.Level, images.Sites = "front", []Site{{"bay", "loom/b3"}}
	items["images"] = images
	s := NewSidebar(items)
	s.SetStates(map[string]string{"loom/b3": "pr", "bay/b8": "building", "loom/b19": "trying"})
	got := drawn(s)
	for name, want := range map[string]string{
		"restart":          "  ▶ restart ?2 ✋! +1",
		"images":           "  ✓ images",
		"sidebar":          "  ▶ sidebar +3",
		"sidebar bay/b8":   "    ↳ ● bay/b8",
		"sidebar loom/b19": "    ↳ ▶ loom/b19",
		"people":           "⌄ people ▶1!",
		"tooling":          "⌄ tooling ▶1",
		DeskRow:            "◆ the desk ▶2!",
	} {
		if got[name] != want {
			t.Errorf("row %s drawn as %q, want %q", name, got[name], want)
		}
	}
	// With the trying bay back at work, nothing in tooling needs the
	// person, and the area shows the strongest mark in it.
	if !s.SetStates(map[string]string{"loom/b3": "pr", "bay/b8": "building"}) {
		t.Error("SetStates reported no change")
	}
	if got := drawn(s); got["sidebar"] != "  ● sidebar +3" || got["tooling"] != "⌄ tooling ●" {
		t.Errorf("sidebar %q, tooling %q", got["sidebar"], got["tooling"])
	}
}

func TestTheDeskRowCountsTheAlertsAboutTheWholeTree(t *testing.T) {
	items := tree()
	cleared := "2026-11-27T10:00:00-08:00"
	items[RootItem] = Item{Name: RootItem, Title: "The whole tree", Kind: "area", Status: "open", Level: "front",
		Order:     []string{"people", "tooling"},
		Questions: []Question{{ID: "a1", Kind: KindAlert, Text: "main fails"}, {ID: "a2", Kind: KindAlert, Answered: &cleared}}}
	s := NewSidebar(items)
	desk := s.Rows()[0]
	if got := (Line{Spans: rowSpans(desk)}).String(); got != "◆ the desk ▲1 ▶2!" {
		t.Errorf("desk row drawn as %q", got)
	}
}

func TestTheFootIsOneLineThatSaysTheModeOnlyWhenItIsNotTheDefault(t *testing.T) {
	s := NewSidebar(tree())
	foot := func() string {
		lines, _ := s.RenderLines(60, 12)
		for k, line := range lines {
			if line.Bar != (k >= 10) {
				t.Fatalf("line %d: bar %v", k, line.Bar)
			}
		}
		// The left of the line; its right end counts the items that
		// need the person.
		text := lines[11].String()
		if TextWidth(text) != 60 {
			t.Errorf("foot %q is %d columns, want 60", text, TextWidth(text))
		}
		left, count, _ := strings.Cut(text, "  ▶")
		if count == "" {
			t.Errorf("foot %q has no count at its right end", text)
		}
		return strings.TrimRight(left, " ")
	}
	if got := foot(); got != "« ? help" {
		t.Errorf("default foot = %q", got)
	}
	// Moving the cursor changes nothing at the foot: no line says the
	// cursor's mark in words.
	s.Key("j")
	s.Key("j")
	if got := foot(); got != "« ? help" {
		t.Errorf("foot on an item = %q", got)
	}
	s.Key("a")
	if got := foot(); got != "« ? help (fb)" {
		t.Errorf("foot with more levels = %q", got)
	}
	s.Key("a")
	s.Key("a")
	s.Key("u")
	if got := foot(); got != "« ? help · all unfolded" {
		t.Errorf("foot with every area unfolded = %q", got)
	}
	s.Key("u")
	for _, key := range []string{"F", "s", "i", "d"} {
		s.Key(key)
	}
	// While something is typed, the foot shows it.
	if got := foot(); got != "« filter: sid_" {
		t.Errorf("foot while a filter is typed = %q", got)
	}
	s.Key("enter")
	if got := foot(); got != "« ? help · filter: sid" {
		t.Errorf("foot with a filter = %q", got)
	}
	s.Key("esc")
	s.Key("m")
	if got := foot(); got != "« mark this row:  a-z marks  esc cancels" {
		t.Errorf("foot while a mark's letter is awaited = %q", got)
	}
	s.Key("esc")
	// A collapsed list is the bar with the mark that expands it.
	lines, _ := s.RenderLines(CollapsedBelow-1, 12)
	if got := lines[11].String(); got != "»" || !lines[11].Bar || lines[10].Bar {
		t.Errorf("collapsed foot = %q", got)
	}
}

func TestTheLegendBeginsWithTheSixMarks(t *testing.T) {
	legend := Legend()
	first := MarkLegend()
	if len(first) != 6 {
		t.Fatalf("%d marks", len(first))
	}
	for k, want := range []string{"▶ item", "● item", "‖ item", "✓ item", "○ item", "▷ item"} {
		if got := legend[k].String(); !strings.Contains(got, want) || got != first[k].String() {
			t.Errorf("legend line %d = %q, want %q", k, got, want)
		}
	}
	// Every line fits the popup at the list's first width and a half.
	for _, line := range legend {
		if w := TextWidth(line.String()); w > 62 {
			t.Errorf("legend line %q is %d columns", line.String(), w)
		}
	}
}

func TestTheFootRepeatsTheDesksCountsAtItsRightEnd(t *testing.T) {
	items := tree()
	items[RootItem] = Item{Name: RootItem, Title: "The whole tree", Kind: "area", Status: "open", Level: "front",
		Order: []string{"people", "tooling"}, Questions: []Question{{ID: "a1", Kind: KindAlert}}}
	s := NewSidebar(items)
	foot := func(width int) Line {
		lines, _ := s.RenderLines(width, 12)
		return lines[11]
	}
	// An alert: its count in a strong colour, and the number of items
	// that need the person beside it, at the right end of the line.
	line := foot(36)
	if got := line.String(); got != "« ? help"+strings.Repeat(" ", 36-8-6)+" ▲1 ▶2" {
		t.Errorf("foot = %q", got)
	}
	styles := map[string]string{}
	for _, span := range line.Spans {
		styles[strings.TrimSpace(span.Text)] = span.Style
	}
	if styles["▲1"] != "blocking" || styles["▶2"] != "" {
		t.Errorf("styles = %v", styles)
	}
	s.SetProblems(3)
	if got := strings.TrimSpace(strings.TrimPrefix(foot(36).String(), "« ? help")); got != "▲1 ✗3 ▶2" {
		t.Errorf("foot with problems = %q", got)
	}
	// With no alert and no problem the count of items that need the
	// person is still there, dim; with nothing that needs the person the
	// right end is empty.
	root := items[RootItem]
	root.Questions = nil
	items[RootItem] = root
	s = NewSidebar(items)
	if got := foot(36).String(); got != "« ? help"+strings.Repeat(" ", 36-8-3)+" ▶2" {
		t.Errorf("foot with no alert = %q", got)
	}
	for _, name := range []string{"restart", "sidebar"} {
		item := items[name]
		item.Questions = nil
		items[name] = item
	}
	s = NewSidebar(items)
	if got := foot(36).String(); got != "« ? help" {
		t.Errorf("foot with nothing on the desk = %q", got)
	}
}

func TestTheFootFitsTheListInEveryModeAndDropsTheLeastImportantFirst(t *testing.T) {
	items := tree()
	items[RootItem] = Item{Name: RootItem, Title: "The whole tree", Kind: "area", Status: "open", Level: "front",
		Order: []string{"people", "tooling"}, Questions: []Question{{ID: "a1", Kind: KindAlert}}}
	s := NewSidebar(items)
	s.SetProblems(12)
	foot := func(width int) string {
		lines, _ := s.RenderLines(width, 12)
		if w := TextWidth(lines[11].String()); w > width {
			t.Errorf("foot %q is %d columns in a list of %d", lines[11].String(), w, width)
		}
		return lines[11].String()
	}
	modes := map[string]func(){
		"default":    func() {},
		"all levels": func() { s.Key("a"); s.Key("a") },
		"a filter": func() {
			for _, k := range []string{"F", "s", "i", "d", "e", "b", "a", "r", "enter"} {
				s.Key(k)
			}
		},
		"a search": func() {
			for _, k := range []string{"/", "e", "enter"} {
				s.Key(k)
			}
		},
		"typing": func() {
			s.Key("F")
			for _, r := range strings.Repeat("long text ", 6) {
				s.Key(string(r))
			}
		},
		"closing": func() { s.Key("esc"); s.Key("esc"); s.Key("j"); s.Key("j"); s.Key("x") },
	}
	for _, name := range []string{"default", "all levels", "a filter", "a search", "typing", "closing"} {
		modes[name]()
		for _, width := range []int{CollapsedBelow, 20, 28, 36, 50, 120} {
			foot(width)
		}
	}
	// In a narrow list the reminder of ? goes before the levels and the
	// search, and the alert and the problems stay.
	s = NewSidebar(items)
	s.SetProblems(12)
	s.Key("a")
	for _, k := range []string{"/", "e", "enter"} {
		s.Key(k)
	}
	wide, narrow := foot(60), foot(26)
	if !strings.Contains(wide, "? help (fb) · /e 1 of") || !strings.HasSuffix(wide, " ▲1 ✗12 ▶2") {
		t.Errorf("wide foot = %q", wide)
	}
	if strings.Contains(narrow, "help") || strings.Contains(narrow, "▶") || !strings.Contains(narrow, "/e 1 of") || !strings.Contains(narrow, "▲1 ✗12") {
		t.Errorf("narrow foot = %q", narrow)
	}
}

func TestTheDeskRowCountsTheProblemsDocketDoctorFinds(t *testing.T) {
	s := NewSidebar(tree())
	if !s.SetProblems(3) || s.SetProblems(3) {
		t.Error("SetProblems reported a change wrongly")
	}
	if got := drawn(s)[DeskRow]; got != "◆ the desk ✗3 ▶2!" {
		t.Errorf("desk row drawn as %q", got)
	}
	s.SetProblems(0)
	if got := drawn(s)[DeskRow]; got != "◆ the desk ▶2!" {
		t.Errorf("desk row with no problems drawn as %q", got)
	}
}

func TestTheLegendExplainsEveryMark(t *testing.T) {
	var text []string
	for _, line := range Legend() {
		text = append(text, line.String())
	}
	all := strings.Join(text, "\n")
	for _, want := range []string{"▶ item", "● item", "‖ item", "✓ item", "○ item", "▷ item", "?2", TrialMark, "+3",
		"⌄ area ▶3", "⌄ area ●", AlertMark + "1", ProblemMark + "2", "(fb)"} {
		if !strings.Contains(all, want) {
			t.Errorf("the legend lacks %q", want)
		}
	}
}

func TestAStatusPageAsksTheListToGoToAnItemsWindow(t *testing.T) {
	s := NewSidebar(tree())
	// The page sends F12, @, the item's name and Enter. The letters are
	// not taken as the list's own keys.
	for _, key := range []string{"f12", "@", "s", "i", "d", "e", "b", "a", "r"} {
		if a := s.Key(key); a != None {
			t.Errorf("%s: %v", key, a)
		}
	}
	// sidebar has two bays, so its window is on the row of its first bay.
	if a := s.Key("enter"); a != Window || s.Current().Name != "sidebar bay/b8" {
		t.Errorf("enter: %v on %s", a, s.Current().Name)
	}
	for _, key := range []string{"f12", "@", "n", "o"} {
		s.Key(key)
	}
	if a := s.Key("enter"); a != None || s.Current().Name != "sidebar bay/b8" || s.Notice() == "" {
		t.Errorf("an unknown item: %v on %s, notice %q", a, s.Current().Name, s.Notice())
	}
	// s switches the right side between status pages and windows.
	if a := s.Key("s"); a != State {
		t.Errorf("s: %v", a)
	}
}

func TestAStatusPageAsksTheListToGoToAnItemsStatusPageAndBack(t *testing.T) {
	s := NewSidebar(tree())
	from := s.Current().Name
	// With # in place of @, the list shows the item's status page. The
	// cursor stays on the item's own row, though it has two bays.
	for _, key := range []string{"f12", "#", "s", "i", "d", "e", "b", "a", "r"} {
		if a := s.Key(key); a != None {
			t.Errorf("%s: %v", key, a)
		}
	}
	if a := s.Key("enter"); a != StatusOf || s.Current().Name != "sidebar" {
		t.Errorf("enter: %v on %s", a, s.Current().Name)
	}
	// The page sends F12 and two quotes to go back to the row it left.
	s.Key("f12")
	s.Key("'")
	if a := s.Key("'"); a != Show || s.Current().Name != from {
		t.Errorf("'': %v on %s, want %s", a, s.Current().Name, from)
	}
}

func TestEnterOnAnotherItemsEntryGoesToThatItemsPageAndTwoQuotesComeBack(t *testing.T) {
	src := statusState(t)
	page, err := StatusPage(src, "people", 200)
	if err != nil {
		t.Fatal(err)
	}
	v := NewPageView("people")
	v.SetPage(page)
	// The first entry on the area's page is restart's question.
	if a := v.Key("enter"); a != PageItem || v.Request().Item != "restart" {
		t.Errorf("enter on a child's entry: %v %+v", a, v.Request())
	}
	// One ' waits for the second; another key gives it up.
	if a := v.Key("'"); a != PageNone {
		t.Errorf("': %v", a)
	}
	v.Key("j")
	if a := v.Key("'"); a != PageNone {
		t.Errorf("' after j: %v", a)
	}
	if a := v.Key("'"); a != PageBack {
		t.Errorf("'': %v", a)
	}
}

// statusState writes docket's files for the status page tests and returns
// what a page is built from.
func statusState(t *testing.T) PageSource {
	t.Helper()
	dir := t.TempDir()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	answered, old := "2026-11-27T09:00:00Z", "2026-11-01T09:00:00Z"
	left := "the docs"
	finished := "finished"
	items := tree()
	restart := items["restart"]
	restart.Remaining = &left
	restart.Holds = []Hold{{On: "a review"}}
	restart.Questions = []Question{
		{ID: "q1", Text: "Merge it?", BlocksAll: true, Added: "2026-11-28T09:00:00Z", Bay: "loom/b7"},
		{ID: "t2", Kind: KindTrial, Text: "Restart the app and open the list.", Added: "2026-11-26T09:00:00Z"},
		{ID: "d3", Kind: KindDecision, Text: "Kept the old name", Because: "two scripts read it", Added: "2026-11-28T11:30:00Z"},
		{ID: "q4", Text: "Which port?", Answered: &answered, Answer: "8080"},
		{ID: "d5", Kind: KindDecision, Text: "Used a file lock", Answered: &answered, Dismissed: true},
		{ID: "q6", Text: "An old question", Answered: &old, Answer: "no"},
	}
	items["restart"] = restart
	old2 := items["old"]
	old2.Outcome, old2.Note = &finished, "merged as abc"
	items["old"] = old2
	items[RootItem] = Item{Name: RootItem, Title: "The whole tree", Kind: "area", Status: "open", Level: "front",
		Order: []string{"people", "tooling"}, Questions: []Question{
			{ID: "a1", Kind: KindAlert, Text: "main fails in loom at abc123", Item: "sidebar", Added: "2026-11-28T10:00:00Z", Bay: "loom/b2"},
			{ID: "a2", Kind: KindAlert, Text: "the fleet was down", Answered: &answered, Answer: "restarted", Cleared: true},
		}}
	record := "# Restart\n\n## Purpose\n\nWhy.\n\n## State\n\nPR open.\nWaiting for review.\n\n## History\n\n" +
		"- 2026-11-01: started\n- 2026-11-27: PR opened\n"
	path := filepath.Join(dir, "items", "restart")
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "record.md"), []byte(record), 0o644); err != nil {
		t.Fatal(err)
	}
	// The State has no date, so the page gives the day the file was written.
	written := time.Date(2026, 11, 27, 15, 0, 0, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(path, "record.md"), written, written); err != nil {
		t.Fatal(err)
	}
	log := `{"at":"2026-11-02T09:00:00Z","event":"closed","name":"ancient","outcome":"finished"}
{"at":"2026-11-27T09:00:00Z","event":"closed","name":"old","outcome":"finished"}
{"at":"2026-11-27T10:00:00Z","event":"moved","name":"restart"}
`
	if err := os.WriteFile(filepath.Join(dir, "log.jsonl"), []byte(log), 0o644); err != nil {
		t.Fatal(err)
	}
	return PageSource{StateDir: dir, Items: items, Now: now,
		Facts: Facts{States: map[string]string{"loom/b7": "pr", "bay/b8": "building"}, Waiting: map[string]bool{"loom/b19": true}}}
}

// pageText returns a page's lines as one text.
func pageText(page Page) string {
	var out []string
	for _, line := range page.Lines {
		out = append(out, strings.TrimRight(line.String(), " "))
	}
	return strings.Join(out, "\n")
}

// entryNames lists a page's entries as "item id", in the order the keys
// step through them.
func entryNames(page Page) string {
	var out []string
	for _, e := range page.Entries {
		out = append(out, e.Item+" "+e.ID)
	}
	return strings.Join(out, ",")
}

// keysWithoutEntry returns the lines of a page that say which keys act on
// an entry, when no entry of the page is the one above them.
func keysWithoutEntry(page Page) []string {
	var out []string
	next := 0
	for k, line := range page.Lines {
		for next < len(page.Entries) && page.Entries[next].Line <= k {
			next++
		}
		if !strings.Contains(line.String(), "Keys: ") {
			continue
		}
		if next == 0 || next > len(page.Entries) {
			out = append(out, line.String())
			continue
		}
		// The entry above this line must not already have its keys.
		last := page.Entries[next-1].Line
		for _, between := range page.Lines[last+1 : k] {
			if strings.Contains(between.String(), "Keys: ") {
				out = append(out, line.String())
				break
			}
		}
	}
	return out
}

func TestAnItemsStatusPageBeginsWithWhereItStandsAndWhatToDecide(t *testing.T) {
	src := statusState(t)
	page, err := StatusPage(src, "restart", 200)
	if err != nil {
		t.Fatal(err)
	}
	want := ` restart: List survives a restart
 goal, front, under people
 ▶ needs you: a question and a trial; all work is stopped until you answer; a decision made without you

 Where this stands (record last written 2026-11-27)
   PR open.
   Waiting for review.

 Decide
   restart q1  question · 3h ago · stops all work
       Merge it?
       This question does not give context, options, a recommendation and a confidence. It is shown as it was asked.
       Keys: a types an answer. Enter goes to its item.

 Acknowledge
   a decision not yet acknowledged, none major. Each is further down under "Decided without you".

 Try
   restart t2  trial · 2d ago
       Restart the app and open the list.
       Keys: y accepts it. r says what to change.

 Decided without you
   restart d3  decided without you · just now
       What: Kept the old name
       Why: two scripts read it
       Keys: d acknowledges it and lets it stand. r reverses it: you type what to do instead.

 In progress
   loom/b7: 🦚 pr, looking after an open PR
   Waits on: a review

 Left
   the docs

 Finished recently
   answered q4 (2026-11-27): Which port? -> 8080
   dismissed d5 (2026-11-27): Used a file lock
   2026-11-27: PR opened`
	if got := pageText(page); got != want {
		t.Errorf("page:\n%s\nwant:\n%s", got, want)
	}
	// Each entry's line is the one that begins with its id.
	var ids []string
	for _, e := range page.Entries {
		ids = append(ids, e.ID+" "+e.Kind+" "+strings.Join(strings.Fields(page.Lines[e.Line].String())[:2], " "))
	}
	if got := strings.Join(ids, ","); got != "q1 question restart q1,t2 trial restart t2,d3 decision restart d3" {
		t.Errorf("entries = %s", got)
	}
	if _, err := StatusPage(src, "nothing", 80); err == nil {
		t.Error("an unknown item gave no error")
	}
	// An item with nothing recorded says so in each section.
	page, err = StatusPage(src, "images", 200)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"▷ no bay: nobody is working on it", "The record has no State section.",
		"No question waits for you.", "Nothing decided without you waits here.", "Nothing waits for you to try.",
		"No bay works on this item.", "docket set images --remaining", "Nothing in the last 7 days."} {
		if !strings.Contains(pageText(page), want) {
			t.Errorf("the page of an empty item lacks %q:\n%s", want, pageText(page))
		}
	}
}

func TestAStatusPageSaysWhenABaysAgentIsInTheMiddleOfATurn(t *testing.T) {
	src := statusState(t)
	restart := src.Items["restart"]
	restart.Questions, restart.Holds = nil, nil
	src.Items["restart"] = restart
	src.Facts.Busy = map[string]bool{"loom/b7": true}
	page, err := StatusPage(src, "restart", 200)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"● an agent is working: its agent is in the middle of a turn; the bay's state is 🦚 looking after an open PR",
		"loom/b7: 🦚 pr, looking after an open PR; its agent is in the middle of a turn",
	} {
		if !strings.Contains(pageText(page), want) {
			t.Errorf("the page lacks %q:\n%s", want, pageText(page))
		}
	}
}

func TestEveryQuestionIsShownWholeInItsPartsUnderDecide(t *testing.T) {
	src := statusState(t)
	restart := src.Items["restart"]
	long := strings.Repeat("The list is rebuilt from the log on each start. ", 12)
	restart.Questions = []Question{
		{ID: "q1", Text: "Which port?", Added: "2026-11-28T09:00:00Z"},
		{ID: "q2", Added: "2026-11-27T09:00:00Z", Text: "Keep the cache across a restart? Context: " + long +
			"Options: (a) keep it: faster, but stale after a crash. (b) drop it: slower, always right. " +
			"Recommendation: (b). Confidence: high, because a stale list is the bug this item fixes."},
		{ID: "q3", Text: "Merge it?", BlocksAll: true, Added: "2026-11-28T11:00:00Z"},
		{ID: "q4", Text: "Rename the file?\nContext: two scripts read it.", Added: "2026-11-28T10:00:00Z"},
		{ID: "d5", Kind: KindDecision, Weight: "major", Text: "Wrote during a read", Because: "the rule cannot hold here"},
		{ID: "d6", Kind: KindDecision, Text: "EXCEPTION TO A STATED RULE, for you to acknowledge: no lock"},
		{ID: "d7", Kind: KindDecision, Weight: "minor", Text: "Named the helper"},
		{ID: "d8", Kind: KindDecision, Text: "Kept the name"},
	}
	src.Items["restart"] = restart
	page, err := StatusPage(src, "restart", 100)
	if err != nil {
		t.Fatal(err)
	}
	text := pageText(page)
	// The question that stops all work is first, then the oldest first.
	// Every question is whole under "Decide", the fourth as well.
	if got := entryNames(page); got != "restart q3,restart q2,restart q1,restart q4,restart d5,restart d6,restart d8" {
		t.Errorf("entries = %s", got)
	}
	for _, want := range []string{
		"   restart q2  question · 1d ago\n       Keep the cache across a restart?\n       Context: The list is rebuilt",
		"       Options:\n         (a) keep it: faster, but stale after a crash.\n         (b) drop it: slower, always right.\n" +
			"       Recommendation: (b). Confidence: high, because a stale list is the bug this item fixes.\n" +
			"       Keys: a types an answer. y accepts the recommendation: (b). Enter goes to its item.",
		"       Which port?\n       This question does not give context, options, a recommendation and a confidence. It is shown\n" +
			"       as it was asked.\n       Keys: a types an answer. Enter goes to its item.",
		"   restart q4  question · 2h ago\n       Rename the file?\n       Context: two scripts read it.\n" +
			"       This question does not give options, a recommendation and a confidence. It is shown as it\n" +
			"       was asked.\n       Keys: a types an answer. Enter goes to its item.\n\n Acknowledge",
		"   restart d5  decided without you, major\n       What: Wrote during a read\n       Why: the rule cannot hold here\n" +
			"       Keys: d acknowledges it and lets it stand. r reverses it: you type what to do instead.",
		"   restart d6  decided without you, major\n",
		"   3 decisions not yet acknowledged: 2 major, shown above; 1 further down under \"Decided without\n   you\".",
		"   1 minor, recorded and not shown here: docket show restart\n",
		" Decided without you\n   restart d8  decided without you\n       What: Kept the name\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the page lacks %q:\n%s", want, text)
		}
	}
	// No part of a question is cut, and a minor decision is not shown.
	if strings.Count(strings.Join(strings.Fields(text), " "), "The list is rebuilt from the log on each start.") != 12 || strings.Contains(text, "…") ||
		strings.Contains(text, "Named the helper") {
		t.Errorf("the page cuts a question or shows a minor decision:\n%s", text)
	}
	if lost := keysWithoutEntry(page); len(lost) > 0 {
		t.Errorf("keys shown on entries the keys cannot act on: %q", lost)
	}
	// Each question under "Decide" takes the keys: y on q2, and a on q4.
	v := NewPageView("restart")
	v.SetPage(page)
	v.Key("j")
	if a := v.Key("y"); a != PageRun || strings.Join(v.Request().Args, "|") != "answer|--|restart|q2|Accepted the recommendation: (b)" {
		t.Errorf("y on q2: %v %+v", a, v.Request())
	}
	v.Key("j")
	v.Key("j")
	v.Key("a")
	v.Key("x")
	if a := v.Key("enter"); a != PageRun || strings.Join(v.Request().Args, "|") != "answer|--|restart|q4|x" {
		t.Errorf("an answer to q4: %v %+v", a, v.Request())
	}
}

func TestQuestionsAreOrderedAndMarkedByWeightAndMinorOnesCanWait(t *testing.T) {
	src := statusState(t)
	restart := src.Items["restart"]
	restart.Questions = []Question{
		{ID: "q1", Text: "Which port?", Added: "2026-11-26T09:00:00Z"},
		{ID: "q2", Text: "Rewrite the store?", Weight: "major", Added: "2026-11-28T09:00:00Z"},
		{ID: "q3", Text: "Name the helper load?", Weight: "minor", Added: "2026-11-25T09:00:00Z"},
		{ID: "q4", Text: "Drop the old index?", Weight: "major", Added: "2026-11-27T09:00:00Z"},
		{ID: "q5", Text: "Merge it?", Weight: "minor", BlocksAll: true, Added: "2026-11-28T10:00:00Z"},
		{ID: "q6", Text: "Keep the flag?", Weight: "enormous", Added: "2026-11-27T10:00:00Z"},
		{ID: "d7", Kind: KindDecision, Text: "Kept the name"},
	}
	src.Items["restart"] = restart
	page, err := StatusPage(src, "restart", 100)
	if err != nil {
		t.Fatal(err)
	}
	text := pageText(page)
	// The question that stops all work stays first under "Decide", even
	// when it is minor.
	// Then the major questions, then the normal ones, each oldest first. A
	// weight docket does not know is normal. The minor question is under
	// "Can wait", after the trials and before the decisions further down.
	if got := entryNames(page); got != "restart q5,restart q4,restart q2,restart q1,restart q6,restart q3,restart d7" {
		t.Errorf("entries = %s", got)
	}
	for _, want := range []string{
		"   restart q5  question, minor · 2h ago · stops all work\n",
		"   restart q4  question, major · 1d ago\n",
		"   restart q1  question · 2d ago\n",
		"   Further down, under \"Can wait\": a minor question.\n\n Acknowledge",
		" Can wait\n   restart q3  question, minor · 3d ago\n       Name the helper load?\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the page lacks %q:\n%s", want, text)
		}
	}
	if strings.Index(text, " Can wait") > strings.Index(text, " Decided without you") {
		t.Errorf("\"Can wait\" is not above \"Decided without you\":\n%s", text)
	}

	// With only minor questions open, "Decide" says that none waits.
	restart.Questions = []Question{{ID: "q1", Text: "Name it load?", Weight: "minor"}}
	src.Items["restart"] = restart
	page, err = StatusPage(src, "restart", 100)
	if err != nil {
		t.Fatal(err)
	}
	if want := " Decide\n   No question waits for you. Further down, under \"Can wait\": a minor question.\n"; !strings.Contains(pageText(page), want) {
		t.Errorf("the page lacks %q:\n%s", want, pageText(page))
	}
}

func TestAnAreasPageOrdersTheQuestionsOfAllItsChildrenByWeight(t *testing.T) {
	src := statusState(t)
	goal := func(name string, questions ...Question) {
		src.Items[name] = Item{Name: name, Title: "Title of " + name, Kind: "goal", Parent: ptr("people"),
			Status: "open", Level: "front", Questions: questions}
	}
	goal("first", Question{ID: "q1", Text: "Old and normal?", Added: "2026-11-20T09:00:00Z"},
		Question{ID: "q2", Text: "Old and minor?", Weight: "minor", Added: "2026-11-19T09:00:00Z"})
	goal("second", Question{ID: "q1", Text: "New and major?", Weight: "major", Added: "2026-11-28T09:00:00Z"})
	people := src.Items["people"]
	people.Order = []string{"first", "second"}
	src.Items["people"] = people
	page, err := StatusPage(src, "people", 100)
	if err != nil {
		t.Fatal(err)
	}
	// After the question of restart that stops all work, the major question
	// of the second child comes before the questions of the first. The
	// trial of restart follows, and the minor question is under "Can wait".
	if got := entryNames(page); got != "restart q1,second q1,first q1,restart t2,first q2" {
		t.Errorf("entries = %s", got)
	}
	if !strings.Contains(pageText(page), " Can wait\n   first q2  question, minor") {
		t.Errorf("the minor question is not under \"Can wait\":\n%s", pageText(page))
	}
}

func TestQuestionPartsDividesAQuestionAndSaysWhatItLacks(t *testing.T) {
	p := QuestionParts("Which store? Context: two exist. Options: (a) the old one, as (b) reads it; (b) the new one. " +
		"I recommend (b), with medium confidence.")
	if p.Ask != "Which store?" || p.Context != "two exist." || p.Recommendation != "(b), with medium confidence." ||
		strings.Join(p.Options, "|") != "(a) the old one, as|(b) reads it;|(b) the new one." || len(p.Lacks) != 0 {
		t.Errorf("parts = %+v", p)
	}
	// A text that names no part is all question. The word in the middle of
	// a sentence does not begin a part.
	p = QuestionParts("Is the context: line needed (recommended) here?")
	if p.Ask != "Is the context: line needed (recommended) here?" || p.Context != "" ||
		strings.Join(p.Lacks, ",") != "options,a confidence" {
		t.Errorf("parts = %+v", p)
	}
	if p = QuestionParts("Context: none.\nOptions: yes or no."); p.Ask != "" || strings.Join(p.Options, "|") != "yes or no." {
		t.Errorf("parts = %+v", p)
	}
}

func TestAnAreasStatusPageTakesFromEachChildWhatItRaises(t *testing.T) {
	src := statusState(t)
	left := "the trial"
	goal := func(name, parent string, item Item) {
		item.Name, item.Title, item.Kind, item.Parent = name, "Title of "+name, "goal", ptr(parent)
		item.Status, item.Level = "open", "front"
		src.Items[name] = item
	}
	goal("decided", "people", Item{Questions: []Question{
		{ID: "d1", Kind: KindDecision, Text: "Kept the flag", Because: "a script reads it"},
		{ID: "d2", Kind: KindDecision, Weight: "major", Text: "Dropped the cache", Because: "it was stale"}}})
	goal("stopped", "people", Item{Sites: []Site{{"bay", "loom/b19"}}, Remaining: &left, Questions: []Question{
		{ID: "d1", Kind: KindDecision, Text: "Chose a name"}}})
	goal("judged", "people", Item{Sites: []Site{{"bay", "loom/b20"}}})
	var many []Question
	for k := range 7 {
		many = append(many, Question{ID: fmt.Sprintf("q%d", k+1), Text: fmt.Sprintf("Question %d?", k+1),
			Added: fmt.Sprintf("2026-11-2%dT09:00:00Z", k+1)})
	}
	goal("asked", "people", Item{Questions: many})
	// An item beneath a child: the child raises its entries.
	goal("deep", "asked", Item{Questions: []Question{{ID: "t1", Kind: KindTrial, Text: "Open the list.", Added: "2026-11-28T08:00:00Z"}}})
	src.Facts.States["loom/b20"] = "judging"
	people := src.Items["people"]
	people.Order = []string{"decided", "stopped", "judged", "asked", "restart", "images"}
	people.Questions = []Question{{ID: "d1", Kind: KindDecision, Text: "Moved an item"}}
	src.Items["people"] = people
	write := func(name, record string) {
		path := filepath.Join(src.StateDir, "items", name)
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "record.md"), []byte(record), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("people", "# People\n\n## Purpose\n\nThe people list is correct.\n\n## State\n\n2026-11-27. Two goals open.\n")
	write("judged", "# Judged\n\n## State\n\nThe report is written.\nMore.\n")
	page, err := StatusPage(src, "people", 200)
	if err != nil {
		t.Fatal(err)
	}
	text := pageText(page)
	want := ` people: People
 area, front
 ▶ 5 items in this area need you; all work is stopped on one

 Where this stands
   2026-11-27. Two goals open.

 Decide
   restart q1  question · 3h ago · stops all work
       Merge it?
       This question does not give context, options, a recommendation and a confidence. It is shown as it was asked.
       Keys: a types an answer. Enter goes to its item.
   asked q1  question · 7d ago
       Question 1?
       This question does not give context, options, a recommendation and a confidence. It is shown as it was asked.
       Keys: a types an answer. Enter goes to its item.
   asked q2  question · 6d ago
       Question 2?
       This question does not give context, options, a recommendation and a confidence. It is shown as it was asked.
       Keys: a types an answer. Enter goes to its item.
   asked q3  question · 5d ago
       Question 3?
       This question does not give context, options, a recommendation and a confidence. It is shown as it was asked.
       Keys: a types an answer. Enter goes to its item.
   asked q4  question · 4d ago
       Question 4?
       This question does not give context, options, a recommendation and a confidence. It is shown as it was asked.
       Keys: a types an answer. Enter goes to its item.

 Acknowledge
   decided d2  decided without you, major
       What: Dropped the cache
       Why: it was stale
       Keys: d acknowledges it and lets it stand. r reverses it: you type what to do instead.
   2 decisions not yet acknowledged: 1 major, shown above; 1 further down under "Decided without you".
   Not counted here: 3 not yet acknowledged and not major, on the pages of items beneath this area. "From below" says which items.

 Try
   restart t2  trial · 2d ago
       Restart the app and open the list.
       Keys: y accepts it. r says what to change.
   deep t1  trial · 4h ago
       Open the list.
       Keys: y accepts it. r says what to change.

 From below
   ▷ decided: raises a major decision; a decision to acknowledge on its page. Title of decided
   ▶ judged: its session is waiting for the person to judge the result. The report is written.
   ▶ asked: raises 4 questions and a trial; 3 more in asked. Title of asked
   ▶ restart: raises a question and a trial; a decision to acknowledge on its page. PR open.
   ▷ images (back): Person images

 A session stopped, with nothing asked of you
   ▶ stopped: a decision to acknowledge on its page. Left: the trial
`
	if !strings.HasPrefix(text, want) {
		t.Errorf("page:\n%s\nwant it to begin:\n%s", text, want)
	}
	// The keys act on the item an entry is on. The page takes at most
	// five entries from one child: the trial beneath asked and its four
	// oldest questions.
	if got := entryNames(page); got != "restart q1,asked q1,asked q2,asked q3,asked q4,decided d2,restart t2,deep t1,people d1" {
		t.Errorf("entries = %s", got)
	}
	v := NewPageView("people")
	v.SetPage(page)
	v.Key("j")
	v.Key("a")
	v.Key("x")
	if a := v.Key("enter"); a != PageRun || strings.Join(v.Request().Args, "|") != "answer|--|asked|q1|x" {
		t.Errorf("an answer on the area's page: %v %+v", a, v.Request())
	}
	if lost := keysWithoutEntry(page); len(lost) > 0 {
		t.Errorf("keys shown on entries the keys cannot act on: %q", lost)
	}
	// The last question under "Decide" takes the keys as the first does.
	v.Key("j")
	v.Key("j")
	v.Key("j")
	if a := v.Key("enter"); a != PageItem || v.Request().Item != "asked" {
		t.Errorf("Enter on asked q4: %v %+v", a, v.Request())
	}
	v.Key("a")
	v.Key("x")
	if a := v.Key("enter"); a != PageRun || strings.Join(v.Request().Args, "|") != "answer|--|asked|q4|x" {
		t.Errorf("an answer to asked q4: %v %+v", a, v.Request())
	}
	for _, want := range []string{" In this area\n", "   Purpose: The people list is correct.",
		" Decided without you\n   people d1  decided without you\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("the page lacks %q:\n%s", want, text)
		}
	}
	// The first lines name no bay of an item that has one bay.
	if first, _, _ := strings.Cut(text, " In progress"); strings.Contains(first, "loom/") {
		t.Errorf("the page names a bay:\n%s", first)
	}
	// A child's line is cut to the width of the page.
	page, _ = StatusPage(src, "people", 60)
	for _, line := range page.Lines {
		if s := strings.TrimRight(line.String(), " "); strings.Contains(s, "▶ asked:") && (TextWidth(s) > 60 || !strings.HasSuffix(s, "…")) {
			t.Errorf("at 60 columns the line is %q", s)
		}
	}
	// An item with several bays names the bay that waits.
	src.Facts.States["bay/b8"] = "trying"
	sidebar := src.Items["sidebar"]
	sidebar.Questions = nil
	src.Items["sidebar"] = sidebar
	page, _ = StatusPage(src, "tooling", 200)
	if text := pageText(page); !strings.Contains(text, "The record has no State section.") ||
		!strings.Contains(text, "▶ sidebar: its session is waiting for the person to try something by hand in bay/b8") ||
		!strings.Contains(text, "old closed as finished (2026-11-27): Finished work -> merged as abc") ||
		strings.Contains(text, "ancient") || strings.Contains(text, "Alerts") {
		t.Errorf("the page of tooling:\n%s", text)
	}
	// An area in which nothing waits says so.
	for _, name := range []string{"restart", "decided", "stopped", "judged", "asked", "deep"} {
		delete(src.Items, name)
	}
	people.Questions = nil
	src.Items["people"] = people
	page, _ = StatusPage(src, "people", 200)
	for _, want := range []string{"No question waits for you.", "Nothing decided without you waits here.",
		"Nothing waits for you to try.", "Nothing is raised from below.\n   ▷ images (back): Person images"} {
		if !strings.Contains(pageText(page), want) {
			t.Errorf("the page of an area in which nothing waits lacks %q:\n%s", want, pageText(page))
		}
	}
}

func TestTheRootsStatusPageBeginsWithTheAlerts(t *testing.T) {
	src := statusState(t)
	src.Problems = []DoctorFinding{{Subject: "restart", Problem: "its parent is missing", Repair: "set a parent"}}
	page, err := StatusPage(src, RootItem, 200)
	if err != nil {
		t.Fatal(err)
	}
	text := pageText(page)
	alerts, decide := strings.Index(text, " Alerts"), strings.Index(text, " Decide")
	if alerts < 0 || alerts > decide || strings.Contains(text, "Where this stands") {
		t.Fatalf("the alerts do not come first:\n%s", text)
	}
	for _, want := range []string{
		" the whole tree: The whole tree",
		" ▶ 2 items in the whole tree need you; all work is stopped on one",
		"a1  alert · 2h ago · fix: sidebar ▶ needs you\n       main fails in loom at abc123\n       Keys: c clears it",
		"alert a2 cleared (2026-11-27): the fleet was down -> restarted",
		" Problems in docket's files\n   restart: its parent is missing (repair: set a parent)",
		"   restart q1  question · 3h ago · stops all work\n       Merge it?",
		"   ▶ people: raises a question and a trial; a decision to acknowledge on its page. People",
		"   ▶ tooling: raises a question. Tooling",
		"old closed as finished",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the root's page lacks %q:\n%s", want, text)
		}
	}
	if page.Entries[0].Kind != KindAlert || page.Entries[0].Fix != "sidebar" {
		t.Errorf("first entry = %+v", page.Entries[0])
	}
}

func TestAStatusPagesKeysActOnTheChosenEntry(t *testing.T) {
	src := statusState(t)
	page, err := StatusPage(src, "restart", 200)
	if err != nil {
		t.Fatal(err)
	}
	v := NewPageView("restart")
	v.SetPage(page)
	bar := func() string {
		lines, _ := v.Render(200, 40)
		return strings.TrimSpace(lines[len(lines)-1].String())
	}
	args := func() string { return strings.Join(v.Request().Args, "|") }
	// The question is chosen first. Its line is drawn as the cursor's.
	if _, cursor := v.Render(200, 40); cursor != page.Entries[0].Line {
		t.Errorf("cursor at line %d, want %d", cursor, page.Entries[0].Line)
	}
	if !strings.Contains(bar(), "a answer") || strings.Contains(bar(), "accept") {
		t.Errorf("bar on a question with no recommendation: %q", bar())
	}
	if a := v.Key("y"); a != PageNone || !strings.Contains(bar(), "gives no recommendation") {
		t.Errorf("y on a question with no recommendation: %v %q", a, bar())
	}
	// a types an answer under the question, and the session that asked it
	// is to be told.
	v.Key("a")
	for _, key := range []string{"y", "e", "s"} {
		v.Key(key)
	}
	if !strings.Contains(bar(), "your answer: yes_") {
		t.Errorf("bar while answering: %q", bar())
	}
	if a := v.Key("enter"); a != PageRun || args() != "answer|--|restart|q1|yes" || !v.Request().Tell ||
		v.Request().Entry.Bay != "loom/b7" {
		t.Errorf("a on a question: %v %+v", a, v.Request())
	}
	if a := v.Key("d"); a != PageNone || !strings.Contains(bar(), "d dismisses a decision") {
		t.Errorf("d on a question: %v %q", a, bar())
	}
	if a := v.Key("enter"); a != PageGo || v.Request().Item != "restart" {
		t.Errorf("enter: %v %+v", a, v.Request())
	}
	// The trial: y accepts it, r says what to change.
	v.Key("j")
	if a := v.Key("y"); a != PageRun || args() != "answer|restart|t2|accepted" || !v.Request().Tell {
		t.Errorf("y on a trial: %v %s", a, args())
	}
	v.Key("r")
	for _, key := range []string{"t", "o", "o", "x", "backspace", " ", "s", "l", "o", "w"} {
		if a := v.Key(key); a != PageNone {
			t.Errorf("typing %q: %v", key, a)
		}
	}
	if !strings.Contains(bar(), "what to change: too slow_") {
		t.Errorf("bar while typing: %q", bar())
	}
	if a := v.Key("enter"); a != PageRun || args() != "answer|--|restart|t2|too slow" {
		t.Errorf("r on a trial: %v %s", a, args())
	}
	// The decision: d dismisses it, r reverses it, and Esc gives up a line.
	v.Key("j")
	if a := v.Key("d"); a != PageRun || args() != "dismiss|restart|d3" || v.Request().Tell {
		t.Errorf("d on a decision: %v %s", a, args())
	}
	v.Key("r")
	v.Key("x")
	if a := v.Key("esc"); a != PageNone || strings.Contains(bar(), "what to do instead") {
		t.Errorf("esc while typing: %v %q", a, bar())
	}
	v.Key("r")
	// Enter on an empty line runs nothing, and the line can still be typed.
	if a := v.Key("enter"); a != PageNone || !strings.Contains(bar(), "what to do instead: _") {
		t.Errorf("an empty line: %v %q", a, bar())
	}
	v.Key("n")
	v.Key("o")
	if a := v.Key("enter"); a != PageRun || args() != "reverse|--|restart|d3|no" {
		t.Errorf("r on a decision: %v %s", a, args())
	}
	// The chosen entry stays chosen when the page is built again without
	// the entries before it.
	page.Entries = page.Entries[2:]
	v.SetPage(page)
	if a := v.Key("d"); a != PageRun || args() != "dismiss|restart|d3" {
		t.Errorf("after a rebuild: %v %s", a, args())
	}
	if a := v.Key("s"); a != PageWindow {
		t.Errorf("s: %v", a)
	}
	// o shows the record in place of the page, and o again returns.
	if a := v.Key("o"); a != PageRecord {
		t.Errorf("o: %v", a)
	}
	v.ShowRecord([]Line{{Spans: []Span{{"the record", ""}}}})
	if lines, cursor := v.Render(200, 40); lines[0].String() != "the record" || cursor != -1 {
		t.Errorf("the record is not shown: %q, cursor %d", lines[0].String(), cursor)
	}
	if a := v.Key("d"); a != PageNone || args() != "" {
		t.Errorf("d on the record: %v %s", a, args())
	}
	v.Key("o")
	if lines, _ := v.Render(200, 40); !strings.Contains(lines[0].String(), "restart") {
		t.Errorf("the page did not come back: %q", lines[0].String())
	}
}

func TestYAcceptsAQuestionsRecommendation(t *testing.T) {
	v := NewPageView("restart")
	v.SetPage(Page{Lines: make([]Line, 4), Entries: []PageEntry{{Line: 1, Item: "restart", ID: "q2",
		Kind: KindQuestion, Bay: "loom/b7", Recommended: Recommendation("Merge now? Recommended: (a), medium confidence.")}}})
	lines, _ := v.Render(200, 6)
	if bar := lines[len(lines)-1].String(); !strings.Contains(bar, "y accept: (a)") {
		t.Errorf("bar: %q", bar)
	}
	if a := v.Key("y"); a != PageRun || strings.Join(v.Request().Args, "|") != "answer|--|restart|q2|Accepted the recommendation: (a)" ||
		!v.Request().Tell {
		t.Errorf("y: %v %+v", a, v.Request())
	}
}

func TestRecommendationFindsTheWordsOfAQuestionsRecommendation(t *testing.T) {
	cases := map[string]string{
		"Context: x. Options: (a) one. (b) two. Recommended: (a), medium confidence.": "(a)",
		"Which? Recommendation: Option B. T1 changes no stored shape.":                "Option B",
		"Merge it? Recommendation: merge.":                                            "merge",
		"Close it? I recommend closing it; later work gets its own item.":             "closing it; later work gets its own item",
		"Fix it (recommended), or leave it?":                                          "the option marked recommended",
		"Which? Recommendation pending b21's answers.":                                "",
		"Which port?": "",
		"Go on?\n\nRecommendation: B.\nConfidence: high.": "B",
		// A word that ends in a confidence's letters keeps them.
		"Which? Recommendation: keep it slow.": "keep it slow",
		"Which? Recommendation: (a), high.":    "(a)",
		// The word inside a sentence is not the recommendation.
		"How? Context: y accepts the recommendation, or a takes a typed answer. Options: (a) ask; (b) skip. " +
			"I recommend (a), with medium confidence. In either case it lands first.": "(a)",
		"Keep it? The recommended way is unclear.": "",
		// "My", "our" or "we", or an option's label, may come first.
		"Which? Not yet measured. My recommendation: (d), built as its own PR.":           "(d), built as its own PR",
		"Which? Our recommendation: (b).":                                                 "(b)",
		"Which? We recommend (a), low confidence.":                                        "(a)",
		"Where? The folder is wrong for most items. (1) Recommended: infer it from bays.": "infer it from bays",
		// "My" or "our" needs a colon after the word.
		"Which? It is stricter; my recommendation (A, accept) is firmer for it.": "",
		// After a label, a colon is needed, and the words must not run into
		// another label. One with nothing in front is taken first.
		"Which? (b) Recommended by b35, but slow. I recommend (a).": "(a)",
		"Which? (a) recommended: drop it; (b) keep.":                "",
		// "We" is followed by "recommend" itself.
		"Which? We recommended this last week, and you declined.": "",
		// One after a colon inside a sentence is not.
		"Settle each. (a) both can stand: recommend fixing the writer. (b) keep it.": "",
	}
	for text, want := range cases {
		if got := Recommendation(text); got != want {
			t.Errorf("Recommendation(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestAnAlertIsClearedFromTheRootsPageAndEnterGoesToTheItemThatOwnsTheFix(t *testing.T) {
	src := statusState(t)
	page, err := StatusPage(src, RootItem, 200)
	if err != nil {
		t.Fatal(err)
	}
	v := NewPageView(RootItem)
	v.SetPage(page)
	if a := v.Key("enter"); a != PageGo || v.Request().Item != "sidebar" {
		t.Errorf("enter on an alert: %v %+v", a, v.Request())
	}
	v.Key("c")
	v.Key("o")
	v.Key("k")
	if a := v.Key("enter"); a != PageRun || strings.Join(v.Request().Args, "|") != "clear|--|a1|ok" {
		t.Errorf("c on an alert: %v %v", a, v.Request().Args)
	}
	// A page with no entry scrolls with j and k, and Enter goes to the
	// page's own item.
	empty := NewPageView("images")
	page, _ = StatusPage(src, "images", 200)
	empty.SetPage(page)
	empty.Render(200, 5)
	empty.Key("j")
	if lines, cursor := empty.Render(200, 5); cursor != -1 || strings.Contains(lines[0].String(), "images") {
		t.Errorf("j did not scroll: %q cursor %d", lines[0].String(), cursor)
	}
	if a := empty.Key("enter"); a != PageGo || empty.Request().Item != "images" {
		t.Errorf("enter with no entry: %v %+v", a, empty.Request())
	}
}

func TestATypedLineGoesToTheEntryItWasStartedOnOrIsGivenUp(t *testing.T) {
	entries := []PageEntry{
		{Line: 1, Item: "one", ID: "t1", Kind: KindTrial},
		{Line: 3, Item: "two", ID: "d7", Kind: KindDecision},
		{Line: 5, Item: "two", ID: "t8", Kind: KindTrial},
	}
	bar := func(v *PageView) string {
		lines, _ := v.Render(200, 12)
		return strings.TrimSpace(lines[len(lines)-1].String())
	}
	// Another session answers t1 while a line for it is typed. The page is
	// built again without t1, and the entry at its place is another one.
	// The line is given up and nothing runs.
	v := NewPageView("area")
	v.SetPage(Page{Lines: make([]Line, 10), Entries: entries})
	v.Key("r")
	v.Key("n")
	v.Key("o")
	v.SetPage(Page{Lines: make([]Line, 10), Entries: entries[1:]})
	if got := bar(v); !strings.Contains(got, "one t1 was closed elsewhere") || !strings.Contains(got, "not used: no") {
		t.Errorf("bar after the entry left: %q", got)
	}
	if a := v.Key("enter"); a != PageItem || len(v.Request().Args) != 0 {
		t.Errorf("enter after the line was given up: %v %v", a, v.Request().Args)
	}
	// An entry added above the one being typed for moves it down the page.
	// The line still goes to the entry it was started on.
	v = NewPageView("area")
	v.SetPage(Page{Lines: make([]Line, 10), Entries: entries[1:]})
	v.Key("j")
	v.Key("r")
	v.Key("x")
	v.SetPage(Page{Lines: make([]Line, 10), Entries: entries})
	if a := v.Key("enter"); a != PageRun || strings.Join(v.Request().Args, "|") != "answer|--|two|t8|x" {
		t.Errorf("enter after the page changed: %v %v", a, v.Request().Args)
	}
	// The same holds for clearing an alert.
	alerts := []PageEntry{{Line: 1, Item: RootItem, ID: "a1", Kind: KindAlert}, {Line: 3, Item: RootItem, ID: "a2", Kind: KindAlert}}
	v = NewPageView(RootItem)
	v.SetPage(Page{Lines: make([]Line, 10), Entries: alerts})
	v.Key("c")
	v.Key("-")
	v.SetPage(Page{Lines: make([]Line, 10), Entries: alerts[1:]})
	if a := v.Key("enter"); a == PageRun {
		t.Errorf("a line typed for a1 cleared another alert: %v", v.Request().Args)
	}
	// A line that begins with a dash is passed after "--".
	v.Key("c")
	v.Key("-")
	v.Key("x")
	if a := v.Key("enter"); a != PageRun || strings.Join(v.Request().Args, "|") != "clear|--|a2|-x" {
		t.Errorf("a line that begins with a dash: %v %v", a, v.Request().Args)
	}
}

func TestRStopsOnAnAreaAndTheDeskThatNeedThePersonThemselves(t *testing.T) {
	items := tree()
	for _, name := range []string{"restart", "sidebar"} {
		item := items[name]
		item.Questions = nil
		items[name] = item
	}
	people := items["people"]
	people.Questions = []Question{{}, {Kind: KindDecision}}
	items["people"] = people
	items[RootItem] = Item{Name: RootItem, Title: "The whole tree", Kind: "area", Status: "open", Level: "front",
		Order: []string{"people", "tooling"}, Questions: []Question{{Kind: KindTrial}}}
	s := NewSidebar(items)
	got := drawn(s)
	// An area and the desk show their own entries after the token.
	if got["people"] != "⌄ people ▶1 ?1 +1" || got[DeskRow] != "◆ the desk ▶2 ✋" || got["tooling"] != "⌄ tooling ●" {
		t.Errorf("people %q, desk %q, tooling %q", got["people"], got[DeskRow], got["tooling"])
	}
	if a := s.Key("r"); a != Show || s.Current().Name != "people" {
		t.Errorf("r from the desk: %v on %q", a, s.Current().Name)
	}
	if a := s.Key("r"); a != Show || !s.Current().Desk {
		t.Errorf("r from people: %v on %q", a, s.Current().Name)
	}
}

func TestBangGoesToTheWholeTreesPageAndBackToTheRowItLeft(t *testing.T) {
	s := NewSidebar(tree())
	for s.Current().Name != "sidebar" {
		s.Key("j")
	}
	if s.AtWholeTree() {
		t.Error("at the whole tree before !")
	}
	// ! moves the cursor to the desk's row, which then shows the page for
	// the whole tree.
	if a := s.Key("!"); a != Show || !s.Current().Desk || !s.AtWholeTree() {
		t.Errorf("!: %v on %s, at the whole tree %v", a, s.Current().Name, s.AtWholeTree())
	}
	// ! again returns to the row it left.
	if a := s.Key("!"); a != Show || s.Current().Name != "sidebar" || s.AtWholeTree() {
		t.Errorf("! again: %v on %s", a, s.Current().Name)
	}
	// '' returns too, and the desk's row no longer shows the page then.
	s.Key("!")
	s.Key("'")
	if a := s.Key("'"); a != Show || s.Current().Name != "sidebar" || s.AtWholeTree() {
		t.Errorf("'': %v on %s, at the whole tree %v", a, s.Current().Name, s.AtWholeTree())
	}
	// Moving away by hand ends it: back on the desk's row, the row shows
	// what it showed before, and ! starts again from there.
	s.Key("!")
	s.Key("j")
	s.Key("k")
	if !s.Current().Desk || s.AtWholeTree() {
		t.Errorf("after moving away and back: on %s, at the whole tree %v", s.Current().Name, s.AtWholeTree())
	}
	if a := s.Key("!"); a != Show || !s.AtWholeTree() {
		t.Errorf("! on the desk's row: %v, at the whole tree %v", a, s.AtWholeTree())
	}
	if a := s.Key("!"); a != Show || !s.Current().Desk || s.AtWholeTree() {
		t.Errorf("! again on the desk's row: %v on %s", a, s.Current().Name)
	}
	// Option-! sends F12 and !, which acts the same while a filter is typed.
	s.Key("j")
	s.Key("F")
	s.Key("x")
	s.Key("f12")
	if a := s.Key("!"); a != Show || !s.AtWholeTree() {
		t.Errorf("F12 ! while a filter is typed: %v, at the whole tree %v", a, s.AtWholeTree())
	}
	// On a status page, ! asks for the same.
	v := NewPageView("restart")
	if a := v.Key("!"); a != PageTree {
		t.Errorf("! on a status page: %v", a)
	}
}

func TestMinusGoesToTheRowsParentAndTwoQuotesGoBack(t *testing.T) {
	items := tree()
	items["deep"] = Item{Name: "deep", Title: "Deep", Kind: "goal", Parent: ptr("restart"), Status: "open", Level: "front"}
	items["top"] = Item{Name: "top", Title: "Top", Kind: "goal", Status: "open", Level: "front"}
	s := NewSidebar(items)
	to := func(name string) {
		t.Helper()
		s.Key("g")
		for k := 0; s.Current().Name != name; k++ {
			if s.Key("j"); k > len(s.Rows()) {
				t.Fatalf("no row named %s", name)
			}
		}
	}
	// From a bay's row to its item, to its area, to the desk.
	to("sidebar loom/b19")
	for _, want := range []string{"sidebar", "tooling", DeskRow} {
		if a := s.Key("-"); a != Show || s.Current().Name != want {
			t.Errorf("-: %v on %s, want %s", a, s.Current().Name, want)
		}
	}
	// '' goes back to the row the last - left.
	s.Key("'")
	if a := s.Key("'"); a != Show || s.Current().Name != "tooling" {
		t.Errorf("'': %v on %s", a, s.Current().Name)
	}
	// On the desk there is nowhere to go, and a notice says so.
	s.Key("g")
	if a := s.Key("-"); a != None || !s.Current().Desk || s.Notice() == "" {
		t.Errorf("- on the desk: %v on %s, notice %q", a, s.Current().Name, s.Notice())
	}
	// An item under an item goes to that item; an item at the top of the
	// tree goes to the desk.
	to("deep")
	if s.Key("-"); s.Current().Name != "restart" {
		t.Errorf("- under an item: on %s", s.Current().Name)
	}
	to("top")
	if s.Key("-"); !s.Current().Desk {
		t.Errorf("- at the top of the tree: on %s", s.Current().Name)
	}
	// A row of the hotlist goes to its item's parent in the tree, also
	// when the parent is in the hotlist itself.
	to("people")
	s.Key("*")
	to("restart")
	s.Key("*")
	s.Key("2")
	if cur := s.Current(); cur.Name != "restart" || !cur.HotRow {
		t.Fatalf("on %+v, want restart in the hotlist", cur)
	}
	if s.Key("-"); s.Current().Name != "people" || s.Current().HotRow {
		t.Errorf("- from the hotlist: on %+v", s.Current())
	}
	// A parent that a filter hides is brought in. Option-- sends F12 and
	// -, which acts while a filter is typed.
	to("restart")
	for _, k := range []string{"F", "r", "e", "s", "t"} {
		s.Key(k)
	}
	s.Key("f12")
	if a := s.Key("-"); a != Show || s.Current().Name != "people" {
		t.Errorf("F12 - under a filter: %v on %s", a, s.Current().Name)
	}
}

func TestARestartedListReturnsToARowWhoseLevelIsNotShownAtTheStart(t *testing.T) {
	// The list starts with the front level only, and the levels shown are
	// not kept between starts. The row the right side showed is at the
	// back level, so it is not in the list as it starts.
	s := NewSidebar(tree())
	if s.rowNamed("images") >= 0 {
		t.Fatal("images is listed at the start; the test needs a row that is not")
	}
	if !s.ReturnTo("images") || s.Current().Name != "images" {
		t.Errorf("after the restart the cursor is on %q, want images", s.Current().Name)
	}
	// Bringing the row in is not a jump: '' has no row to go back to.
	s.Key("'")
	if a := s.Key("'"); a != None || s.Current().Name != "images" {
		t.Errorf("'' after the restart: %v on %s", a, s.Current().Name)
	}
	// A saved row whose item is closed or gone leaves the cursor at the top.
	s = NewSidebar(tree())
	for _, key := range []string{"old", "nothing", ""} {
		if s.ReturnTo(key) || !s.Current().Desk {
			t.Errorf("ReturnTo(%q): on %s", key, s.Current().Name)
		}
	}
	// The list's startup calls after ReturnTo leave the cursor where it is.
	s = NewSidebar(tree())
	s.ReturnTo("tooling")
	s.SetProblems(2)
	s.SetWaiting(map[string]bool{"loom/b7": true})
	s.SetStates(map[string]string{"bay/b8": "building"})
	s.SetItems(tree())
	if s.Current().Name != "tooling" {
		t.Errorf("after the startup calls the cursor is on %q, want tooling", s.Current().Name)
	}
}

func TestCtrlOAndTabWalkBackAndForwardThroughTheJumps(t *testing.T) {
	items := tree()
	items["top"] = Item{Name: "top", Title: "Top", Kind: "goal", Status: "open", Level: "front"}
	s := NewSidebar(items)
	at := func() string { return s.Current().Name }
	walk := func(key, want string) {
		t.Helper()
		if a := s.Key(key); a != Show || at() != want {
			t.Errorf("%s: %v on %s, want %s", key, a, at(), want)
		}
	}
	if a := s.Key(","); a != None || s.Notice() != "no earlier jump" {
		t.Errorf("comma with no jump: %v %q", a, s.Notice())
	}
	for at() != "sidebar loom/b19" {
		s.Key("j")
	}
	// Three jumps: to the item, to its area, to the desk.
	s.Key("-")
	s.Key("-")
	s.Key("-")
	if !s.Current().Desk {
		t.Fatalf("on %s", at())
	}
	walk(",", "tooling")
	walk(",", "sidebar")
	walk(",", "sidebar loom/b19")
	if a := s.Key(","); a != None || s.Notice() != "no earlier jump" || at() != "sidebar loom/b19" {
		t.Errorf("comma at the oldest: %v %q on %s", a, s.Notice(), at())
	}
	walk(".", "sidebar")
	walk(".", "tooling")
	walk(".", DeskRow)
	if a := s.Key("."); a != None || s.Notice() != "no later jump" {
		t.Errorf("full stop at the newest: %v %q", a, s.Notice())
	}
	// '' still switches between the last two rows, also after a walk.
	walk(",", "tooling")
	s.Key("'")
	walk("'", DeskRow)
	s.Key("'")
	walk("'", "tooling")
	// A jump made in the middle of a walk joins the end of the list, and
	// the walk back then starts from it.
	s.Key("!")
	walk(",", "tooling")
	// r, a search and a hotlist row are jumps too.
	s = NewSidebar(items)
	s.Key("r")
	first := at()
	for _, k := range []string{"/", "t", "o", "p", "enter"} {
		s.Key(k)
	}
	if at() != "top" {
		t.Fatalf("the search went to %s", at())
	}
	s.Key("*")
	s.Key("g")
	s.Key("1")
	// Each row is in the list once, at the place of the last jump that
	// left it: the desk was left twice, by r and by the hotlist's digit.
	walk(",", DeskRow)
	walk(",", first)
	if a := s.Key(","); a != None || at() != first {
		t.Errorf("comma at the oldest: %v on %s", a, at())
	}
	// A row that has left the tree is passed over.
	s = NewSidebar(items)
	for at() != "top" {
		s.Key("j")
	}
	s.Key("-")
	for at() != "restart" {
		s.Key("j")
	}
	s.Key("-")
	closed := tree()
	s.SetItems(closed)
	walk(",", "restart")
	if a := s.Key(","); a != None || at() != "restart" {
		t.Errorf("comma past a row that is gone: %v on %s", a, at())
	}
	// Option-, and Option-. send F12 and the key, which act while a filter
	// is typed. Ctrl-o and Tab are not keys of the list.
	if keys, _ := ParseKeys("\x0f\t"); len(keys) != 1 || keys[0] != "tab" {
		t.Errorf("ParseKeys = %v", keys)
	}
	was := s.cursor
	if a := s.Key("tab"); a != None || s.cursor != was {
		t.Errorf("Tab in the list: %v, cursor %d from %d", a, s.cursor, was)
	}
	s.Key("F")
	s.Key("f12")
	if a := s.Key("."); a != Show || at() != "people" {
		t.Errorf("F12 full stop while a filter is typed: %v on %s", a, at())
	}
}

func TestAPromptThatWaitsForAKeyAlwaysShowsTheKeysItAccepts(t *testing.T) {
	items := tree()
	items["a-goal-with-a-rather-long-name"] = Item{Name: "a-goal-with-a-rather-long-name", Kind: "goal",
		Parent: ptr("people"), Status: "open", Level: "front", Sites: []Site{{"bay", "loom/b77"}, {"bay", "loom/b78"}}}
	to := func(s *Sidebar, name string) {
		t.Helper()
		s.Key("g")
		for k := 0; s.Current().Name != name; k++ {
			if s.Key("j"); k > len(s.Rows()) {
				t.Fatalf("no row named %s", name)
			}
		}
	}
	prompts := []struct {
		name  string
		start func(s *Sidebar)
		keys  string
	}{
		{"m", func(s *Sidebar) { to(s, "restart"); s.Key("m") }, "a-z marks  esc cancels"},
		{"'", func(s *Sidebar) { s.Key("'") }, "a-z goes  ' back  esc cancels"},
		{"x on an item", func(s *Sidebar) { to(s, "restart"); s.Key("x") }, "f finished  d dropped  esc cancels"},
		{"x on a bay", func(s *Sidebar) {
			to(s, "a-goal-with-a-rather-long-name loom/b77")
			s.Key("x")
			s.AskBayClose(s.BayAsked(), FinishBay{})
		}, "y closes it  esc cancels"},
		{"X on a bay", func(s *Sidebar) {
			to(s, "a-goal-with-a-rather-long-name loom/b77")
			s.Key("X")
			s.AskBayClose(s.BayAsked(), FinishBay{})
		}, "y loses changes  esc cancels"},
		{"x on a bay that is gone", func(s *Sidebar) {
			s.SetMissing(map[string]bool{"loom/b77": true})
			to(s, "a-goal-with-a-rather-long-name loom/b77")
			s.Key("x")
		}, "y takes it off  esc cancels"},
	}
	for _, p := range prompts {
		for _, width := range []int{CollapsedBelow, 36, 48} {
			s := NewSidebar(items)
			s.RenderLines(width, 16)
			p.start(s)
			lines, _ := s.RenderLines(width, 16)
			foot := lines[15].String()
			if w := TextWidth(foot); w > width {
				t.Errorf("%s at %d: foot %q is %d columns", p.name, width, foot, w)
			}
			message := s.PromptMessage(false)
			switch {
			case 2+TextWidth(p.keys) <= width:
				// The keys fit: the foot shows them all, and no message
				// is needed.
				if !strings.Contains(foot, p.keys) || message != "" {
					t.Errorf("%s at %d: foot %q lacks %q (message %q)", p.name, width, foot, p.keys, message)
				}
			default:
				// The keys do not fit: the whole prompt is a message.
				if !strings.Contains(message, "  "+p.keys) || !strings.Contains(message, "?") && !strings.Contains(message, ":") {
					t.Errorf("%s at %d: message %q, want the question and %q", p.name, width, message, p.keys)
				}
			}
			// A hidden list always gets the message.
			if hidden := s.PromptMessage(true); !strings.Contains(hidden, "  "+p.keys) {
				t.Errorf("%s at %d: message for a hidden list %q", p.name, width, hidden)
			}
		}
	}
	// The question gives way before the keys: in full at 60 columns, short
	// at 48, absent at 36.
	s := NewSidebar(items)
	to(s, "restart")
	s.Key("x")
	wide, _ := s.RenderLines(60, 16)
	middle, _ := s.RenderLines(48, 16)
	narrow, _ := s.RenderLines(36, 16)
	if got := wide[15].String(); !strings.HasPrefix(got, "« close restart?  f finished  d dropped  esc cancels") {
		t.Errorf("60 columns: %q", got)
	}
	if got := middle[15].String(); !strings.HasPrefix(got, "« close?  f finished  d dropped  esc cancels") {
		t.Errorf("48 columns: %q", got)
	}
	if got := strings.TrimRight(narrow[15].String(), " "); got != "« f finished  d dropped  esc cancels" {
		t.Errorf("36 columns: %q", got)
	}
	// With no prompt there is no message.
	s.Key("esc")
	if got := s.PromptMessage(true); got != "" {
		t.Errorf("message with no prompt: %q", got)
	}
}

func TestAQuestionAskedWithOptionsShowsTheStoredOptions(t *testing.T) {
	src := statusState(t)
	restart := src.Items["restart"]
	restart.Questions = []Question{
		{ID: "q1", Added: "2026-11-28T09:00:00Z", Text: "Keep the cache? Context: the list is slow. " +
			"Options: (a) keep, as (b) said; (b) drop. Recommendation: (b), high confidence.",
			Options: []Option{{"a", "keep the cache"}, {"b", "drop the cache"}}, OptionsChanged: "2026-11-28T10:00:00Z"},
		{ID: "q2", Added: "2026-11-28T08:00:00Z", Text: "Merge it? Options: (a) now; (b) later."},
	}
	src.Items["restart"] = restart
	page, err := StatusPage(src, "restart", 100)
	if err != nil {
		t.Fatal(err)
	}
	text := pageText(page)
	for _, want := range []string{
		"       Options:\n         (a) keep the cache\n         (b) drop the cache\n       Its options were changed 2h ago.\n",
		"       Keys: a types an answer. y accepts the recommendation: (b). An answer that begins with one\n       option's label, such as \"b: ...\", records that option; otherwise a key names it.",
		// A question asked without options shows the options of its text
		// and has no option step.
		"       Options:\n         (a) now;\n         (b) later.\n       This question does not give context",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the page lacks %q:\n%s", want, text)
		}
	}
	for _, e := range page.Entries {
		if want := map[string]int{"q1": 2, "q2": 0}[e.ID]; len(e.Options) != want {
			t.Errorf("%s has %d options, want %d", e.ID, len(e.Options), want)
		}
	}
}

func optionsView() *PageView {
	v := NewPageView("restart")
	text := "Where? Options: (a) no placement; (b) place in Personal. Recommended: (a), medium confidence."
	v.SetPage(Page{Lines: make([]Line, 4), Entries: []PageEntry{{Line: 1, Item: "restart", ID: "q2",
		Kind: KindQuestion, Bay: "loom/b7", Recommended: Recommendation(text),
		Options: []Option{{"a", "no placement"}, {"b", "place in Personal"}}}}})
	return v
}

func TestAnAnswerToAQuestionWithOptionsAsksWhichOptionItChose(t *testing.T) {
	v := optionsView()
	bar := func(width int) string {
		lines, _ := v.Render(width, 6)
		return lines[len(lines)-1].String()
	}
	args := func() string { return strings.Join(v.Request().Args, "|") }
	v.Key("a")
	for _, key := range []string{"1", " ", "n", "o"} {
		v.Key(key)
	}
	if a := v.Key("enter"); a != PageNone || args() != "" {
		t.Fatalf("enter ran docket before the option was chosen: %v %s", a, args())
	}
	if got := bar(200); !strings.Contains(got, "which option?  a b chosen  n none  esc cancel") ||
		!strings.Contains(got, "a: no placement  ·  b: place in Personal") {
		t.Errorf("bar: %q", got)
	}
	// A narrow bar keeps the keys and cuts the words.
	if got := bar(48); !strings.Contains(got, "esc cancel") {
		t.Errorf("narrow bar: %q", got)
	}
	// A key that is no option's does nothing.
	if a := v.Key("x"); a != PageNone || !strings.Contains(bar(200), "which option") {
		t.Errorf("x: %v %q", a, bar(200))
	}
	if a := v.Key("a"); a != PageRun || args() != "answer|--option|a: no placement|--|restart|q2|1 no" ||
		!v.Request().Tell || v.Request().Entry.ID != "q2" {
		t.Errorf("a: %v %+v", a, v.Request())
	}
	if strings.Contains(bar(200), "which option") {
		t.Errorf("the prompt stayed after the option was chosen: %q", bar(200))
	}
	// n records that the answer chose none.
	v.Key("a")
	v.Key("x")
	v.Key("enter")
	if a := v.Key("n"); a != PageRun || args() != "answer|--no-option|--|restart|q2|x" {
		t.Errorf("n: %v %s", a, args())
	}
	// Esc records nothing, and says what the answer was.
	v.Key("a")
	v.Key("x")
	v.Key("enter")
	if a := v.Key("esc"); a != PageNone || args() != "" || !strings.Contains(bar(200), "nothing was recorded; the answer was: x") {
		t.Errorf("esc: %v %s %q", a, args(), bar(200))
	}
}

func TestYOnAQuestionWithOptionsRecordsTheOptionTheRecommendationNames(t *testing.T) {
	v := optionsView()
	if a := v.Key("y"); a != PageRun ||
		strings.Join(v.Request().Args, "|") != "answer|--option|a: no placement|--|restart|q2|Accepted the recommendation: (a)" ||
		!v.Request().Tell || v.Request().Entry.ID != "q2" {
		t.Errorf("y: %v %+v", a, v.Request())
	}
	// A recommendation that names no option asks which option it is.
	v = optionsView()
	v.page.Entries[0].Recommended = "keep it as it is"
	if a := v.Key("y"); a != PageNone || len(v.Request().Args) != 0 {
		t.Fatalf("y ran docket before the option was chosen: %v %+v", a, v.Request())
	}
	if a := v.Key("b"); a != PageRun ||
		strings.Join(v.Request().Args, "|") != "answer|--option|b: place in Personal|--|restart|q2|Accepted the recommendation: keep it as it is" {
		t.Errorf("y then b: %v %+v", a, v.Request())
	}
}

func TestATypedAnswerThatBeginsWithAnOptionsLabelRecordsThatOption(t *testing.T) {
	for answer, want := range map[string]string{
		"b":                   "b: place in Personal",
		"(b)":                 "b: place in Personal",
		"b: in Personal":      "b: place in Personal",
		"b, but only for me":  "b: place in Personal",
		"(a) for now":         "a: no placement",
		"a; nowhere":          "a: no placement",
		"b: a smaller change": "b: place in Personal",
		"b, a better name":    "b: place in Personal",
		// No label, or more than one: the view asks.
		"a better place":   "",
		"nowhere":          "",
		"a, b":             "",
		"(a) or (b)":       "",
		"b: as (a) said":   "",
		"c: somewhere new": "",
	} {
		v := optionsView()
		v.Key("a")
		for _, r := range answer {
			v.Key(string(r))
		}
		a := v.Key("enter")
		got := strings.Join(v.Request().Args, "|")
		lines, _ := v.Render(200, 6)
		asks := strings.Contains(lines[len(lines)-1].String(), "which option?")
		switch {
		case want == "" && (a != PageNone || got != "" || !asks):
			t.Errorf("%q: want the view to ask which option, got %v %q", answer, a, got)
		case want != "" && (a != PageRun || got != "answer|--option|"+want+"|--|restart|q2|"+answer || asks ||
			!v.Request().Tell || v.Request().Entry.ID != "q2"):
			t.Errorf("%q: got %v %q, want option %q", answer, a, got, want)
		}
	}
}

func TestNamedOptionFindsTheOneOptionAnAnswerNames(t *testing.T) {
	options := []Option{{"a", "keep"}, {"b", "drop"}, {"1", "now"}}
	for text, want := range map[string]string{
		"a":                             "a",
		"(a)":                           "a",
		"  (b) drop it":                 "b",
		"b.":                            "b",
		"b)":                            "b",
		"B":                             "b",
		"Option B":                      "b",
		"option (a), surely":            "a",
		"1":                             "1",
		"1: today":                      "1",
		"(b), as (b) says":              "b",
		"b, but later":                  "b",
		"a, (c) too":                    "a", // (c) is no option of the question
		"b: a smaller change":           "b",
		"b, a better name":              "b",
		"1. a later step":               "1",
		"a, or b":                       "",
		"a/b.":                          "",
		"a better one":                  "",
		"ab":                            "",
		"a/b":                           "",
		"a and b":                       "",
		"a, b":                          "",
		"a, and (b)":                    "",
		"(a) or (b)":                    "",
		"c":                             "",
		"keep":                          "",
		"":                              "",
		"the option marked recommended": "",
	} {
		o, ok := NamedOption(text, options)
		if got := map[bool]string{true: o.Label}[ok]; got != want {
			t.Errorf("NamedOption(%q) = %q, want %q", text, got, want)
		}
	}
}

// askOption types an answer that names no option, so that the view asks
// which option it chose.
func askOption(v *PageView) {
	for _, key := range []string{"a", "x", "enter"} {
		v.Key(key)
	}
}

func TestAQuestionRewordedWhileItsOptionIsAskedRecordsNothing(t *testing.T) {
	v := optionsView()
	askOption(v)
	text := "Where? Options: (a) place in Personal; (b) no placement. Recommended: (b), medium confidence."
	v.SetPage(Page{Lines: make([]Line, 4), Entries: []PageEntry{{Line: 1, Item: "restart", ID: "q2",
		Kind: KindQuestion, Recommended: Recommendation(text),
		Options: []Option{{"a", "place in Personal"}, {"b", "no placement"}}}}})
	lines, _ := v.Render(200, 6)
	if bar := lines[len(lines)-1].String(); !strings.Contains(bar,
		"restart q2 was reworded and its options changed; read it again. Nothing was recorded; the answer was: x") {
		t.Errorf("bar: %q", bar)
	}
	if a := v.Key("a"); a == PageRun {
		t.Errorf("a ran docket for a reworded question: %+v", v.Request())
	}
	// A page built again with the same options keeps the prompt.
	v = optionsView()
	askOption(v)
	v.SetPage(optionsView().page)
	if a := v.Key("a"); a != PageRun {
		t.Errorf("a after a rebuild with the same options: %v", a)
	}
}

func TestAQuestionClosedElsewhereWhileItsOptionIsAskedRecordsNothing(t *testing.T) {
	v := optionsView()
	askOption(v)
	v.SetPage(Page{Lines: make([]Line, 4)})
	lines, _ := v.Render(200, 6)
	if bar := lines[len(lines)-1].String(); !strings.Contains(bar,
		"restart q2 was closed elsewhere; the line you typed was not used: x") {
		t.Errorf("bar: %q", bar)
	}
	if a := v.Key("a"); a == PageRun {
		t.Errorf("a ran docket for a closed question: %+v", v.Request())
	}
}

func TestAStatusPageShowsTheLinesAboutItsSessionUnderTheMark(t *testing.T) {
	src := statusState(t)
	src.Session = []string{"area session: idle 4m", "3 reports"}
	for _, name := range []string{"people", "restart"} {
		page, err := StatusPage(src, name, 200)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(pageText(page), "\n")
		if !strings.Contains(lines[2], "need") || lines[3] != " area session: idle 4m" || lines[4] != " 3 reports" {
			t.Errorf("the page of %s begins:\n%s", name, strings.Join(lines[:6], "\n"))
		}
	}
}

func TestAClickOnAStatusPageChoosesTheEntryUnderItAndADragChoosesNothing(t *testing.T) {
	page, err := StatusPage(statusState(t), "restart", 200)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Entries) < 3 {
		t.Fatalf("the page has %d entries, want at least 3", len(page.Entries))
	}
	v := NewPageView("restart")
	v.SetPage(page)
	cursor := func() int {
		_, c := v.Render(200, 40)
		return c
	}
	click := func(line, column int) {
		at := fmt.Sprintf("%d:%d", line, column)
		if a := v.Key("click:" + at); a != PageNone {
			t.Errorf("press at %s: %v", at, a)
		}
		if a := v.Key("release:" + at); a != PageNone {
			t.Errorf("release at %s: %v", at, a)
		}
	}
	cursor()
	second, third := page.Entries[1].Line, page.Entries[2].Line
	click(second, 3)
	if got := cursor(); got != second {
		t.Errorf("a click on the second entry's first line put the cursor at %d, want %d", got, second)
	}
	// A line of an entry's text below its first line chooses the entry.
	if strings.TrimSpace(page.Lines[third+1].String()) == "" {
		t.Fatalf("the third entry has one line: %q", page.Lines[third].String())
	}
	click(third+1, 10)
	if got := cursor(); got != third {
		t.Errorf("a click on the third entry's text put the cursor at %d, want %d", got, third)
	}
	// A drag, a release where there was no press, a blank line, a section
	// heading and the bar choose nothing.
	v.Key(fmt.Sprintf("click:%d:3", second))
	v.Key(fmt.Sprintf("release:%d:9", second))
	v.Key(fmt.Sprintf("release:%d:3", second))
	blank := -1
	for k := range page.Lines {
		if strings.TrimSpace(page.Lines[k].String()) == "" {
			blank = k
			break
		}
	}
	click(blank, 0)
	click(0, 2)
	click(39, 2)
	if got := cursor(); got != third {
		t.Errorf("after a drag and clicks on no entry the cursor is at %d, want %d", got, third)
	}
	// A click counts from the first line drawn.
	for range second - 2 {
		v.Key("wheeldown")
	}
	v.Render(200, 10)
	click(2, 3)
	if _, got := v.Render(200, 10); got != 2 {
		t.Errorf("a click on the third line drawn of a scrolled page put the cursor at %d, want 2", got)
	}
}

func TestStatusPageReadsTheRecordInTheItemsFolder(t *testing.T) {
	dir := t.TempDir()
	writeItemFile(t, dir, "goal000000000000", `{"id":"goal000000000000","name":"goal","kind":"goal","status":"open","level":"front"}`)
	record := "# Goal\n\n## Purpose\n\nWhy.\n\n## State\n\n2026-12-01: kept in the id's folder.\n"
	if err := os.WriteFile(filepath.Join(dir, "items", "goal000000000000", "record.md"), []byte(record), 0o644); err != nil {
		t.Fatal(err)
	}
	items, err := LoadItems(dir)
	if err != nil {
		t.Fatal(err)
	}
	page, err := StatusPage(PageSource{StateDir: dir, Items: items, Now: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)}, "goal", 80)
	if err != nil {
		t.Fatal(err)
	}
	if text := pageText(page); !strings.Contains(text, "kept in the id's folder") {
		t.Errorf("the page does not show the State:\n%s", text)
	}
}

func TestOnlyTheRecordsOwnHeadingsEndASection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "record.md")
	text := "# T\n\n## Purpose\n\nFind\n## Detail\nitems\n\\## State\nfast\n\n## State \n\nDone.\n"
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	for title, want := range map[string]string{"Purpose": "Find\n## Detail\nitems\n\\## State\nfast", "State": "Done.", "History": ""} {
		if got, err := recordSection(path, title); err != nil || got != want {
			t.Errorf("%s = %q, %v; want %q", title, got, err, want)
		}
	}
}
