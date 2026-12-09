package docket

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
)

var testNow = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

// closedTree is tree with closed items under tooling: "half", at the back
// level, which still has the bay bay/b5 and was closed yesterday; "lately",
// closed yesterday with nothing left; and "long", closed long ago.
func closedTree() map[string]Item {
	items := tree()
	q := []Question{{ID: "d1", Kind: KindDecision, Text: "chose"}}
	yesterday := testNow.Add(-24 * time.Hour).Format(time.RFC3339)
	items["half"] = Item{Name: "half", Title: "Half", Kind: "goal", Parent: ptr("tooling"), Status: "closed",
		Level: "back", Outcome: ptr("finished"), Cleanup: "wanted", ClosedAt: yesterday, Sites: []Site{{"bay", "bay/b5"}}}
	items["lately"] = Item{Name: "lately", Title: "Lately", Kind: "goal", Parent: ptr("tooling"), Status: "closed",
		Level: "shelved", Outcome: ptr("dropped"), Cleanup: "wanted", ClosedAt: yesterday, Questions: q}
	items["long"] = Item{Name: "long", Title: "Long ago", Kind: "goal", Parent: ptr("tooling"), Status: "closed",
		Level: "front", Outcome: ptr("finished"), ClosedAt: testNow.Add(-15 * 24 * time.Hour).Format(time.RFC3339)}
	return items
}

func closedList() *Sidebar {
	s := NewSidebar(closedTree())
	s.now = func() time.Time { return testNow }
	return s
}

func pressKeys(s *Sidebar, keys ...string) (a Action) {
	for _, k := range keys {
		a = s.Key(k)
	}
	return a
}

func goTo(t *testing.T, s *Sidebar, name string) {
	t.Helper()
	k := s.rowNamed(name)
	if k < 0 {
		t.Fatalf("%s is not listed: %s", name, names(s))
	}
	s.cursor = k
}

// screen draws the list at Mike's width.
func screen(t *testing.T, s *Sidebar, width, height int) string {
	t.Helper()
	lines, _ := s.Render(width, height)
	if len(lines) != height {
		t.Errorf("%d lines in a list %d high", len(lines), height)
	}
	for _, l := range lines {
		if TextWidth(l) > width {
			t.Errorf("%q is wider than %d", l, width)
		}
	}
	return strings.Join(lines, "\n")
}

func block(kind string) *manifest.CloseBlock {
	b := &manifest.CloseBlock{Kind: kind}
	switch kind {
	case manifest.BlockFiles:
		b.Files = 3
	case manifest.BlockCommits:
		b.Commits = 41
	}
	return b
}

func TestAHalfClosedItemStaysInItsPlaceWithTheReason(t *testing.T) {
	for _, c := range []struct {
		cleanup, kind, row string
		needs              bool
	}{
		{"wanted", manifest.BlockFiles, "  ▶ half  3 files", true},
		{"wanted", manifest.BlockCommits, "  ▶ half  41 commits", true},
		{"wanted", manifest.BlockPR, "  ⊡ half  PR open", false},
		{"wanted", manifest.BlockSession, "  ⊡ half  session working", false},
		{"wanted", manifest.BlockError, "  ⊡ half  check failed", false},
		{"wanted", "", "  ⊡ half  closing", false},
		{"kept", "", "  ⊡ half  kept by you", false},
		{"", "", "  ⊡ half  not cleaned up", false},
	} {
		s := closedList()
		items := closedTree()
		item := items["half"]
		item.Cleanup = c.cleanup
		items["half"] = item
		s.SetItems(items)
		if c.kind != "" {
			s.SetBlocks(map[string]*manifest.CloseBlock{"bay/b5": block(c.kind)})
		}
		// The list shows only the front level; half is at the back.
		k := s.rowNamed("half")
		if k < 0 {
			t.Fatalf("%+v: not listed: %s", c, names(s))
		}
		if got := (Line{Spans: rowSpans(s.rows[k])}).String(); got != c.row {
			t.Errorf("%+v: %q", c, got)
		}
		if needs := s.rows[k].Mark == MarkNeedsYou; needs != c.needs {
			t.Errorf("%+v: needs %v", c, needs)
		}
		goTo(t, s, "sidebar")
		pressKeys(s, "r", "r", "r")
		stops := false
		for range 6 {
			pressKeys(s, "r")
			stops = stops || s.Current().Name == "half"
		}
		if stops != c.needs {
			t.Errorf("%+v: r stops: %v", c, stops)
		}
	}
}

func TestAHalfClosedItemLeavesWhenNothingOfItIsLeft(t *testing.T) {
	s := closedList()
	s.SetMissing(map[string]bool{"bay/b5": true})
	if s.rowNamed("half") >= 0 {
		t.Error("listed with no bay left")
	}
}

func TestOfSeveralBaysTheOneThatNeedsThePersonGivesTheReason(t *testing.T) {
	item := closedTree()["half"]
	item.Sites = append(item.Sites, Site{"bay", "bay/b6"})
	reason, needs, half := HalfClosed(item, Facts{Blocks: map[string]*manifest.CloseBlock{
		"bay/b5": block(manifest.BlockPR), "bay/b6": block(manifest.BlockFiles)}})
	if reason != "3 files" || !needs || !half {
		t.Error(reason, needs, half)
	}
}

func TestAnAreaWithOnlyAHalfClosedItemBeneathIsListed(t *testing.T) {
	items := closedTree()
	for _, name := range []string{"tooling"} {
		item := items[name]
		item.Level = "shelved"
		items[name] = item
	}
	delete(items, "sidebar")
	s := NewSidebar(items)
	s.now = func() time.Time { return testNow }
	if s.rowNamed("tooling") < 0 || s.rowNamed("half") < 0 {
		t.Error(names(s))
	}
	// A closed area with a half-closed item beneath it.
	item := items["tooling"]
	item.Status = "closed"
	items["tooling"] = item
	s.SetItems(items)
	if s.rowNamed("tooling") < 0 || s.rowNamed("half") < 0 {
		t.Error(names(s))
	}
}

func TestCListsTheItemsClosedLately(t *testing.T) {
	s := closedList()
	if s.rowNamed("lately") >= 0 {
		t.Fatal("listed without c")
	}
	pressKeys(s, "c")
	goTo(t, s, "lately")
	if got := (Line{Spans: rowSpans(s.Current())}).String(); got != "  ■ lately  11-28 dropped +1" {
		t.Errorf("%q", got)
	}
	if s.rowNamed("long") >= 0 || s.rowNamed("old") >= 0 {
		t.Error("an item closed long ago, or at an unknown time, is listed")
	}
	if s.rowNamed("images") >= 0 {
		t.Error("c changed the levels")
	}
	if !strings.Contains(screen(t, s, 36, 20), "(closed)") {
		t.Error("the foot does not say the mode")
	}
	// / and F find it.
	pressKeys(s, "g", "/", "l", "a", "t", "e", "l", "enter")
	if s.Current().Name != "lately" {
		t.Errorf("/ went to %s", s.Current().Name)
	}
	pressKeys(s, "esc", "F", "l", "a", "t", "e", "l", "enter")
	if names(s) != DeskRow+",tooling,lately" {
		t.Error(names(s))
	}
	pressKeys(s, "esc", "c")
	if s.rowNamed("lately") >= 0 {
		t.Error("c again leaves it listed")
	}
}

func TestReopen(t *testing.T) {
	s := closedList()
	goTo(t, s, "sidebar")
	if a := pressKeys(s, "R"); a != None || s.Notice() == "" {
		t.Errorf("R on an open item: %v", a)
	}
	goTo(t, s, "half")
	if a := pressKeys(s, "R"); a != Reopen {
		t.Fatalf("R: %v", a)
	}
	if item, level := s.ReopenRequest(); item != "half" || level != "back" {
		t.Error(item, level)
	}
}

func TestFollowUp(t *testing.T) {
	s := closedList()
	goTo(t, s, "sidebar")
	if a := pressKeys(s, "N"); a != None || s.following != "" {
		t.Errorf("N on an open item: %v", a)
	}
	pressKeys(s, "c")
	goTo(t, s, "lately")
	pressKeys(s, "N")
	if a := pressKeys(s, "enter"); a != None || s.Notice() == "" {
		t.Errorf("an empty line: %v", a)
	}
	if a := pressKeys(s, "x", " ", "c", "z", "backspace", "enter"); a != FollowUp {
		t.Fatalf("%v", a)
	}
	if of, parent, text := s.FollowUpRequest(); of != "lately" || parent != "tooling" || text != "x c" {
		t.Error(of, parent, text)
	}
	pressKeys(s, "N", "a", "esc")
	if s.following != "" {
		t.Error("Esc does not give up")
	}
}

func TestXSaysWhatGoesAndWhichKeysFollow(t *testing.T) {
	s := closedList()
	goTo(t, s, "sidebar")
	pressKeys(s, "x")
	for _, width := range []int{36, 48, 80} {
		out := strings.Join(strings.Fields(screen(t, s, width, 24)), " ")
		for _, want := range []string{"bay/b8", "loom/b19", "worktree", "f finished", "d dropped", "esc cancels", "F finished", "D dropped"} {
			if !strings.Contains(out, want) {
				t.Errorf("at %d columns: no %q in\n%s", width, want, out)
			}
		}
	}
	pressKeys(s, "esc")
	if strings.Contains(screen(t, s, 36, 24), "worktree") {
		t.Error("the lines stay after Esc")
	}
	// An item with no bay has nothing to end or keep.
	pressKeys(s, "a")
	goTo(t, s, "images")
	pressKeys(s, "x")
	if out := screen(t, s, 36, 24); strings.Contains(out, "keep") || strings.Contains(out, "worktree") {
		t.Error(out)
	}
}

func TestFAndDKeepTheBays(t *testing.T) {
	for keys, want := range map[string]string{"f": "finished false", "F": "finished true", "d": "dropped false", "D": "dropped true"} {
		items := closedTree()
		item := items["sidebar"]
		item.Questions = nil
		items["sidebar"] = item
		s := NewSidebar(items)
		goTo(t, s, "sidebar")
		a := pressKeys(s, "x", keys)
		if keys == "d" || keys == "D" {
			a = pressKeys(s, "n", "enter")
		}
		if a != CloseItem {
			t.Fatalf("%s: %v", keys, a)
		}
		keep, ignored := s.CloseOptions()
		_, outcome, _ := s.CloseRequest()
		got := outcome + map[bool]string{true: " true", false: " false"}[keep]
		if got != want || len(ignored) > 0 {
			t.Errorf("%s: %s, ignored %v", keys, got, ignored)
		}
	}
}

func TestXIsRefusedForAnOpenItemAtAnyDepth(t *testing.T) {
	items := closedTree()
	items["mid"] = Item{Name: "mid", Title: "M", Kind: "goal", Parent: ptr("tooling"), Status: "closed", Level: "front"}
	items["deep"] = Item{Name: "deep", Title: "D", Kind: "goal", Parent: ptr("mid"), Status: "open", Level: "front"}
	delete(items, "sidebar")
	s := NewSidebar(items)
	goTo(t, s, "tooling")
	if pressKeys(s, "x"); s.Notice() != "tooling has open items under it: deep" || s.pending != "" {
		t.Errorf("%q", s.Notice())
	}
	if s.Current().Empty {
		t.Error("an area with an open item at depth is marked empty")
	}
}

func TestOpenQuestionsAreShownAndAskedAbout(t *testing.T) {
	items := closedTree()
	item := items["sidebar"]
	item.Questions = []Question{{ID: "q1", Text: "Which?"}, {ID: "t2", Kind: KindTrial, Text: "Try it"},
		{ID: "d3", Kind: KindDecision, Text: "Chose"}}
	items["sidebar"] = item
	s := NewSidebar(items)
	goTo(t, s, "sidebar")
	if a := pressKeys(s, "x", "f"); a != ShowOpenEntries || s.Asked() != "sidebar" {
		t.Fatalf("%v %s", a, s.Asked())
	}
	if out := screen(t, s, 36, 24); !strings.Contains(out, "q1, t2") || !strings.Contains(out, "y ignore") || !strings.Contains(out, "esc cancels") {
		t.Error(out)
	}
	// Esc, and any key but y, gives up and shows the row again.
	if a := pressKeys(s, "f"); a != Show || s.closing != "" {
		t.Errorf("a key other than y: %v", a)
	}
	// A question asked since the page was shown is not among the ignored.
	if a := pressKeys(s, "x", "d", "n", "enter"); a != ShowOpenEntries {
		t.Fatalf("after a reason: %v", a)
	}
	item.Questions = append(item.Questions, Question{ID: "q4", Text: "New"})
	items["sidebar"] = item
	s.SetItems(items)
	if a := pressKeys(s, "y"); a != CloseItem {
		t.Fatalf("y: %v", a)
	}
	keep, ignored := s.CloseOptions()
	name, outcome, reason := s.CloseRequest()
	if keep || !slices.Equal(ignored, []string{"q1", "t2"}) || name != "sidebar" || outcome != "dropped" || reason != "n" {
		t.Error(keep, ignored, name, outcome, reason)
	}
	page, err := ClosingPage(PageSource{Items: items, Now: testNow}, "sidebar", 60)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, l := range page.Lines {
		b.WriteString(l.String() + "\n")
	}
	for _, want := range []string{"Which?", "Try it", "Chose", "y closes the item, Esc gives up"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("no %q in\n%s", want, b.String())
		}
	}
}

func TestXOnAHalfClosedItemNamesWhatIsLost(t *testing.T) {
	s := closedList()
	goTo(t, s, "half")
	screen(t, s, 36, 24)
	if a := pressKeys(s, "x"); a != InspectFinish {
		t.Fatalf("x: %v", a)
	}
	ask := Finish{Item: "half", Bays: []FinishBay{{Ref: "bay/b5", Found: &manifest.CloseBlock{
		Kind: manifest.BlockFiles, Files: 3, Commits: 41, Branch: "work"}}}}
	s.AskFinish(ask)
	out := strings.Join(strings.Fields(screen(t, s, 36, 24)), " ")
	for _, want := range []string{"bay/b5", "3 uncommitted files", "41 unmerged commits", "work", "y closes it", "esc cancels"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if a := pressKeys(s, "esc"); a != None || s.FinishRequest().Item != "" {
		t.Error("Esc does not give up")
	}
	s.AskFinish(ask)
	screen(t, s, 36, 24)
	if a := pressKeys(s, "y"); a != FinishClose || s.FinishRequest().Item != "half" {
		t.Errorf("y: %v", a)
	}
	// A list with no room for what would be lost does not close anything.
	s.AskFinish(ask)
	screen(t, s, 36, 4)
	if a := pressKeys(s, "y"); a == FinishClose {
		t.Error("closed without showing what is lost")
	}
	s.Render(2, 24)
	if s.AskFinish(ask); s.pending != "" || s.Notice() == "" {
		t.Error("asked in a collapsed list")
	}
	// A closed item with nothing left has nothing to finish.
	screen(t, s, 36, 24)
	pressKeys(s, "c")
	goTo(t, s, "lately")
	if a := pressKeys(s, "x"); a != None || s.Notice() == "" {
		t.Errorf("x on a closed item: %v", a)
	}
}

func TestAClosedItemHasNoLevelToChange(t *testing.T) {
	s := closedList()
	goTo(t, s, "half")
	if item, _, ok := s.LevelChange(Deeper); item != "" || ok {
		t.Error(item, ok)
	}
}

func TestAnOpenItemSaysItsBayCouldNotBeClosed(t *testing.T) {
	s := closedList()
	s.SetBlocks(map[string]*manifest.CloseBlock{"loom/b7": block(manifest.BlockFiles)})
	k := s.rowNamed("restart")
	if got := (Line{Spans: rowSpans(s.rows[k])}).String(); !strings.Contains(got, "(not closed: 3 files)") {
		t.Errorf("%q", got)
	}
}

func TestPageOfAHalfClosedItem(t *testing.T) {
	items := closedTree()
	src := PageSource{StateDir: t.TempDir(), Items: items, Now: testNow,
		Facts: Facts{Blocks: map[string]*manifest.CloseBlock{"bay/b5": block(manifest.BlockPR)}},
		Found: map[string]*manifest.CloseBlock{"bay/b5": {Kind: manifest.BlockFiles, Files: 3, Commits: 2, Branch: "work", PR: "7"}}}
	text := func(name string) string {
		page, err := StatusPage(src, name, 200)
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for _, l := range page.Lines {
			b.WriteString(l.String() + "\n")
		}
		return b.String()
	}
	for _, want := range []string{"closed as finished 2026-11-28", "Half-closed: PR open", "3 uncommitted files",
		"2 commits not merged", "branch work", "PR 7", "Enter opens the bay", "R reopens"} {
		if got := text("half"); !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	if got := text("tooling"); !strings.Contains(got, "⊡ half: PR open") {
		t.Error(got)
	}
	if got := text("lately"); !strings.Contains(got, "Nothing of it is left") {
		t.Error(got)
	}
}

func TestTheTimeOfAnOlderClosingComesFromTheLog(t *testing.T) {
	dir := t.TempDir()
	log := `{"at":"2026-11-20T10:00:00Z","event":"closed","name":"was"}
{"at":"2026-11-21T10:00:00Z","event":"closed","name":"b"}
`
	if err := os.WriteFile(filepath.Join(dir, "log.jsonl"), []byte(log), 0o644); err != nil {
		t.Fatal(err)
	}
	items := map[string]Item{
		"a": {Name: "a", Status: "closed", Aliases: []string{"was"}},
		"b": {Name: "b", Status: "closed", ClosedAt: "2026-11-22T10:00:00Z"},
		"c": {Name: "c", Status: "open"},
	}
	fillClosedAt(dir, items)
	if items["a"].ClosedAt != "2026-11-20T10:00:00Z" || items["b"].ClosedAt != "2026-11-22T10:00:00Z" || items["c"].ClosedAt != "" {
		t.Error(items)
	}
}

func TestLoss(t *testing.T) {
	for _, c := range []struct {
		b     *manifest.CloseBlock
		want  string
		force bool
	}{
		{nil, "bay/b5: no uncommitted or ignored files, and no unmerged commits", false},
		// What could not be checked cannot be named, so it is not forced.
		{&manifest.CloseBlock{Kind: manifest.BlockError, Detail: "offline", Files: 2}, "bay/b5: not checked (offline), so it is left", false},
		{&manifest.CloseBlock{Kind: manifest.BlockFiles, Files: 2}, "bay/b5: loses 2 uncommitted files", true},
		{&manifest.CloseBlock{Kind: manifest.BlockIgnored, Ignored: 3, IgnoredNames: ".env\nout/ (2)"},
			"bay/b5: loses 3 ignored files (.env, out/ (2))", false},
	} {
		if text, force := Loss("bay/b5", c.b); text != c.want || force != c.force {
			t.Errorf("%q %v, want %q %v", text, force, c.want, c.force)
		}
	}
}

func TestXOnAHalfClosedItemSaysWhatItEnds(t *testing.T) {
	s := closedList()
	goTo(t, s, "half")
	screen(t, s, 36, 24)
	s.AskFinish(Finish{Item: "half", Bays: []FinishBay{{Ref: "bay/b5", Session: "session working"}}})
	if out := strings.Join(strings.Fields(screen(t, s, 36, 24)), " "); !strings.Contains(out, "session working") {
		t.Error(out)
	}
}

func TestIgnoredFilesAreNamedAndNeedThePerson(t *testing.T) {
	b := &manifest.CloseBlock{Kind: manifest.BlockIgnored, Ignored: 3, IgnoredNames: ".env\nout/ (2)"}
	item := Item{Name: "half", Status: "closed", Cleanup: "wanted", Sites: []Site{{Kind: "bay", Ref: "bay/b5"}}}
	reason, needs, half := HalfClosed(item, Facts{Blocks: map[string]*manifest.CloseBlock{"bay/b5": b}})
	if reason != "3 ignored files" || !needs || !half {
		t.Error(reason, needs, half)
	}
	if got := bayLeft("bay/b5", b); !strings.Contains(got, "3 ignored files") {
		t.Error(got)
	}
	s := closedList()
	goTo(t, s, "half")
	screen(t, s, 36, 24)
	s.AskFinish(Finish{Item: "half", Bays: []FinishBay{{Ref: "bay/b5", Found: b}}})
	if out := strings.Join(strings.Fields(screen(t, s, 36, 24)), " "); !strings.Contains(out, ".env") || !strings.Contains(out, "out/ (2)") {
		t.Error(out)
	}
}

func TestLossNamesUncommittedFiles(t *testing.T) {
	b := &manifest.CloseBlock{Kind: manifest.BlockFiles, Files: 2, FileNames: "a\nb"}
	if text, force := Loss("bay/b5", b); !force || !strings.Contains(text, "2 uncommitted files (a, b)") {
		t.Error(text, force)
	}
	if text := bayLeft("bay/b5", b); !strings.Contains(text, "2 uncommitted files") {
		t.Error(text)
	}
}

func TestLossNamesWhatWasLeftBehind(t *testing.T) {
	b := &manifest.CloseBlock{Kind: manifest.BlockLeft, Left: 2, LeftNames: "abc\nbranch x"}
	if text, force := Loss("bay/b5", b); force || text != "bay/b5: loses 2 old commits (abc, branch x)" {
		t.Error(text, force)
	}
	if text := bayLeft("bay/b5", b); !strings.Contains(text, "2 old commits") {
		t.Error(text)
	}
}

func TestAPromptsLinesFitAboveTheBarsAtAnyHeight(t *testing.T) {
	for height := 1; height < 12; height++ {
		s := closedList()
		s.pending = "x"
		s.details = []string{"one", "two", "three"}
		lines, _ := s.RenderLines(60, height)
		if s.footAt != len(lines)-1 || len(lines) > max(height, 2) {
			t.Errorf("height %d: %d lines, foot at %d", height, len(lines), s.footAt)
		}
		if s.cut != (height < s.bars+1+3) {
			t.Errorf("height %d: cut %v", height, s.cut)
		}
	}
}

func TestAClosedOrHalfClosedAreaIsDrawnByName(t *testing.T) {
	for _, r := range []Row{
		{Name: "area-name", Title: "The title", Area: true, Closed: true},
		{Name: "area-name", Title: "The title", Area: true, Half: true},
	} {
		text := Line{Spans: baseSpans(r)}.String()
		if !strings.Contains(text, "area-name") || strings.Contains(text, "The title") {
			t.Error(text)
		}
	}
}

// A half-closed row's name starts in the column where the same row's name
// starts when it is open, whether or not the item needs the person.
func TestAHalfClosedRowsNameLinesUpWithItsNeighbours(t *testing.T) {
	for _, c := range []struct {
		row  Row
		want string
	}{
		{Row{Depth: 1, Mark: MarkNeedsYou}, "  ▶ half  3 files"},
		{Row{Depth: 1}, "  ⊡ half  3 files"},
		{Row{Mark: MarkNeedsYou}, "▶ half  3 files"},
		{Row{}, "⊡ half  3 files"},
		{Row{HotRow: true, Hot: 2, Mark: MarkNeedsYou}, "2 ▶ half  3 files"},
		{Row{Area: true, Mark: MarkNeedsYou}, "▾ half ▶  3 files"},
		{Row{Area: true, Depth: 1}, "  ▾ half  3 files"},
	} {
		half, open := c.row, c.row
		half.Name, half.Half, half.Note = "half", true, "3 files"
		open.Name, open.Mark = "half", MarkWorking
		got := Line{Spans: rowSpans(half)}.String()
		if got != c.want {
			t.Errorf("%+v: %q, want %q", c.row, got, c.want)
		}
		neighbour := Line{Spans: rowSpans(open)}.String()
		at := func(text string) int { return TextWidth(text[:strings.Index(text, "half")]) }
		if at(got) != at(neighbour) {
			t.Errorf("%q: name at %d, its neighbour %q at %d", got, at(got), neighbour, at(neighbour))
		}
	}
}

func TestClosingABayAloneSaysWhatIsLost(t *testing.T) {
	for _, force := range []bool{false, true} {
		s := closedList()
		s.rows = append(s.rows, Row{Name: "half bay/b5", Bay: "bay/b5"})
		s.cursor = len(s.rows) - 1
		for want, b := range map[string]*manifest.CloseBlock{
			"old commit (abc1234)":      {Kind: manifest.BlockLeft, Left: 1, LeftNames: "abc1234"},
			"ignored file (.env)":       {Kind: manifest.BlockIgnored, Ignored: 1, IgnoredNames: ".env"},
			"could not be checked (no)": {Kind: manifest.BlockError, Detail: "no"},
		} {
			s.pending, s.bayClose, s.details, s.notice = "", BayClose{}, nil, ""
			if a := s.startClose(force); a != InspectBay || s.pending != "" {
				t.Fatal(a, s.pending)
			}
			s.AskBayClose(s.BayAsked(), FinishBay{Found: b, Snapshot: "x"})
			// What could not be checked is not asked about, with x or X; the
			// notice names the command that asks at a terminal.
			failed := b.Kind == manifest.BlockError
			if asks := !s.Idle(); asks == failed {
				t.Errorf("force %v, %s: asks %v", force, want, asks)
			}
			if text := strings.Join(s.details, " ") + s.notice; !strings.Contains(text, want) {
				t.Errorf("force %v: %q", force, text)
			}
			if failed && !strings.Contains(s.notice, "in a terminal, run: bay close b5 --dock bay") {
				t.Errorf("force %v: %q", force, s.notice)
			}
			if got := s.BayCloseRequest(); !s.Idle() && (got.Force != force || got.Snapshot != "x") {
				t.Errorf("%+v", got)
			}
		}
		s.pending = ""
		s.rows[s.cursor].Gone = true
		if a := s.startClose(force); a != None || s.pending != "x" || len(s.details) != 0 {
			t.Errorf("a bay that is gone: %v %q", a, s.details)
		}
	}
}

func TestIdle(t *testing.T) {
	for name, do := range map[string]func(s *Sidebar){
		"a prompt": func(s *Sidebar) { s.pending = "x" }, "a reason": func(s *Sidebar) { s.dropping = true },
		"a follow-up": func(s *Sidebar) { s.following = "a" }, "a filter": func(s *Sidebar) { s.typing = true },
		"a search": func(s *Sidebar) { s.searching = true }, "a command": func(s *Sidebar) { s.command = true },
		"a second session": func(s *Sidebar) { s.second = &secondPrompt{} },
	} {
		s := closedList()
		if !s.Idle() {
			t.Fatal("not idle at first")
		}
		do(s)
		if s.Idle() {
			t.Error(name)
		}
	}
}

func TestAHalfClosedAreaWithItemsListsItsBays(t *testing.T) {
	for _, bays := range []int{1, 2} {
		items := closedTree()
		area := items["tooling"]
		area.Status, area.Sites = "closed", nil
		outcome := "finished"
		area.Outcome = &outcome
		for k := range bays {
			area.Sites = append(area.Sites, Site{Kind: "bay", Ref: fmt.Sprintf("bay/b7%d", k)})
		}
		items["tooling"] = area
		s := NewSidebar(items)
		n := 0
		for _, r := range s.rows {
			if strings.HasPrefix(r.Bay, "bay/b7") {
				n++
			}
		}
		if want := map[int]int{1: 0, 2: 2}[bays]; n != want {
			t.Errorf("%d bays: %d rows", bays, n)
		}
	}
}

func TestAMissingLogIsSaid(t *testing.T) {
	b := &manifest.CloseBlock{Kind: manifest.BlockLeft, NoLog: true}
	if text, force := Loss("bay/b5", b); text != "bay/b5: loses any commit dropped there before, which git has no full log of" || force {
		t.Error(text, force)
	}
	if text := bayLeft("bay/b5", b); !strings.Contains(text, "no full log") || strings.Contains(text, "old commit") {
		t.Error(text)
	}
}

func TestThePageListsWhatStopsTheClose(t *testing.T) {
	all := &manifest.CloseBlock{Kind: manifest.BlockFiles, Files: 2, FileNames: "a/b.go\nwith  two spaces",
		Ignored: 1, IgnoredNames: ".env", Left: 1, LeftNames: "abc1234"}
	failed := &manifest.CloseBlock{Kind: manifest.BlockError, Detail: "offline"}
	for name, c := range map[string]struct {
		item            string
		recorded, found *manifest.CloseBlock
		checked, listed bool
		windows, label  bool
	}{
		"recorded":                     {"half", all, nil, false, true, false, true},
		"found now":                    {"half", block(manifest.BlockFiles), all, true, true, false, false},
		"found now, none recorded":     {"half", nil, all, true, true, false, false},
		"nothing now":                  {"half", all, nil, true, false, false, false},
		"what is now cannot be told":   {"half", all, failed, true, true, false, true},
		"on an open item":              {"restart", all, nil, false, true, false, true},
		"on an open item, found now":   {"restart", block(manifest.BlockFiles), all, true, true, false, false},
		"on an open item, nothing now": {"restart", all, nil, true, false, false, false},
		"on an open item, untold":      {"restart", all, failed, true, true, false, true},
		"the bay has a window again":   {"restart", all, nil, false, false, true, false},
	} {
		items := closedTree()
		ref := items[c.item].BayRefs()[0]
		src := PageSource{StateDir: t.TempDir(), Items: items, Now: testNow, Facts: Facts{Blocks: map[string]*manifest.CloseBlock{}}}
		if c.recorded != nil {
			src.Facts.Blocks[ref] = c.recorded
		}
		if c.checked {
			src.Found = map[string]*manifest.CloseBlock{ref: c.found}
		}
		src.Facts.Windows = map[string]bool{ref: c.windows}
		page, err := StatusPage(src, c.item, 100)
		if err != nil {
			t.Fatal(err)
		}
		lines := map[string]int{}
		for _, l := range page.Lines {
			lines[strings.TrimSpace(l.String())]++
		}
		if n := lines["As cleanup last recorded, up to 15 minutes ago:"] + lines["As last recorded, up to 15 minutes ago:"]; (n == 1) != c.label {
			t.Errorf("%s: labelled %d", name, n)
		}
		for _, want := range []string{"a/b.go", "with  two spaces", ".env", "abc1234"} {
			n := 0
			if c.listed {
				n = 1
			}
			if lines[want] != n {
				t.Errorf("%s: %q on %d lines of its own, want %d", name, want, lines[want], n)
			}
		}
	}
}

// y closes a bay only when all that it loses is on the screen.
func TestClosingABayAloneNeedsRoomForWhatIsLost(t *testing.T) {
	lost := &manifest.CloseBlock{Kind: manifest.BlockFiles, Files: 3, FileNames: "one.txt\ntwo.txt\nthree.txt", Commits: 2, Unheld: true, Branch: "work", Ignored: 1, IgnoredNames: ".env"}
	for _, force := range []bool{false, true} {
		for what, c := range map[string]struct {
			width, height int
			hidden        bool
			found         *manifest.CloseBlock
			closes        bool
		}{
			"room":               {36, 24, false, lost, true},
			"short":              {36, 4, false, lost, false},
			"collapsed":          {2, 24, false, lost, false},
			"hidden":             {36, 24, true, lost, false},
			"collapsed, nothing": {2, 24, false, nil, true},
		} {
			s := closedList()
			s.rows = append(s.rows, Row{Name: "half bay/b5", Bay: "bay/b5"})
			s.cursor = len(s.rows) - 1
			s.Render(36, 24)
			if a := s.startClose(force); a != InspectBay {
				t.Fatal(a)
			}
			s.AskBayClose(s.BayAsked(), FinishBay{Found: c.found, Snapshot: "x"})
			s.Render(c.width, c.height)
			s.PromptMessage(c.hidden)
			if a := pressKeys(s, "y"); (a == CloseBay) != c.closes {
				t.Errorf("%s, force %v: %v", what, force, a)
			}
		}
	}
}
