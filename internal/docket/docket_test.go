package docket

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/tmux"
)

func ptr(s string) *string { return &s }

// tree is a small work list: two areas, one with a front and a back goal,
// the other with one front goal that has two bays.
func tree() map[string]Item {
	answered := "2026-01-02"
	return map[string]Item{
		"people": {Name: "people", Title: "People", Kind: "area", Status: "open", Level: "front",
			Order: []string{"restart", "images"}},
		"restart": {Name: "restart", Title: "List survives a restart", Kind: "goal", Parent: ptr("people"),
			Status: "open", Level: "front", Work: "held", Sites: []Site{{"bay", "loom/b7"}},
			Questions: []Question{{BlocksAll: true}, {Answered: &answered}}},
		"images": {Name: "images", Title: "Person images", Kind: "goal", Parent: ptr("people"),
			Status: "open", Level: "back", Work: "ready"},
		"tooling": {Name: "tooling", Title: "Tooling", Kind: "area", Status: "open", Level: "front"},
		"sidebar": {Name: "sidebar", Title: "The sidebar", Kind: "goal", Parent: ptr("tooling"),
			Status: "open", Level: "front", Work: "running",
			Sites: []Site{{"bay", "bay/b8"}, {"bay", "loom/b19"}}, Questions: []Question{{}}},
		"old": {Name: "old", Title: "Finished work", Kind: "goal", Parent: ptr("tooling"),
			Status: "closed", Level: "front"},
	}
}

func names(s *Sidebar) string {
	var out []string
	for _, r := range s.Rows() {
		out = append(out, r.Name)
	}
	return strings.Join(out, ",")
}

func TestLoadItemsReadsEveryItemAndAnEmptyStateHasNone(t *testing.T) {
	dir := t.TempDir()
	items, err := LoadItems(dir)
	if err != nil || len(items) != 0 {
		t.Fatalf("empty state: %v %v", items, err)
	}
	path := filepath.Join(dir, "items", "restart")
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"name":"restart","title":"T","kind":"goal","parent":"people","status":"open","level":"front",
	  "work":"held","questions":[{"answered":null,"blocks_all":true}],"sites":[{"kind":"bay","ref":"loom/b7"}],
	  "a_field_added_later":1}`
	if err := os.WriteFile(filepath.Join(path, "item.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	// A folder without item.json is not an item, as in docket.
	if err := os.MkdirAll(filepath.Join(dir, "items", "stray"), 0o755); err != nil {
		t.Fatal(err)
	}
	items, err = LoadItems(dir)
	if err != nil || len(items) != 1 {
		t.Fatalf("items = %v, %v", items, err)
	}
	item := items["restart"]
	if n, blocking := item.OpenQuestions(); n != 1 || !blocking {
		t.Errorf("questions = %d %v", n, blocking)
	}
	if got := item.BayRefs(); len(got) != 1 || got[0] != "loom/b7" {
		t.Errorf("bays = %v", got)
	}
	if err := os.WriteFile(filepath.Join(path, "item.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadItems(dir); err == nil {
		t.Error("a damaged item file was read without an error")
	}
}

func TestRowsShowFrontItemsUnderTheirAreasAndHideBackAndClosedOnes(t *testing.T) {
	s := NewSidebar(tree())
	want := DeskRow + ",people,restart,tooling,sidebar,sidebar bay/b8,sidebar loom/b19"
	if got := names(s); got != want {
		t.Errorf("rows = %s\nwant   %s", got, want)
	}
	people := s.Rows()[1]
	if !people.Area || people.Open != 0 || people.Tally.Need != 1 || !people.Tally.Blocking {
		t.Errorf("area roll-up = %+v", people)
	}
	s.Key("a")
	if got := names(s); !strings.Contains(got, "images") || strings.Contains(got, "old") {
		t.Errorf("all levels = %s", got)
	}
}

func TestAnAreaWithNoBayShowsItsOwnRowFoldedOrNot(t *testing.T) {
	s := NewSidebar(tree())
	// Rows: the desk, people, restart, tooling, sidebar and its bays.
	if got := s.Shown(); !got.Desk {
		t.Errorf("on the desk: shown %+v", got)
	}
	s.Key("j")
	if cur, got := s.Current(), s.Shown(); cur.Name != "people" || got.Name != "people" || !got.Area {
		t.Errorf("on %s: shown %s", cur.Name, got.Name)
	}
	s.Key(" ")
	if cur, got := s.Current(), s.Shown(); !cur.Folded || got.Name != "people" {
		t.Errorf("folded %v: shown %s", cur.Folded, got.Name)
	}
	s.Key("j")
	s.Key("j")
	if cur, got := s.Current(), s.Shown(); got.Name != cur.Name || cur.Area {
		t.Errorf("on %s: shown %s", cur.Name, got.Name)
	}
}

func TestAFilterListsEveryItemOfAnAreaItMatches(t *testing.T) {
	s := NewSidebar(tree())
	for _, key := range []string{"F", "t", "o", "o", "l"} {
		s.Key(key)
	}
	// "tool" is in the name of the area tooling and of none of its items.
	got := names(s)
	if !strings.Contains(got, "tooling") || !strings.Contains(got, "sidebar") || strings.Contains(got, "restart") {
		t.Errorf("rows = %s", got)
	}
}

func TestAFilterLeavesTheRightSideAloneUntilItIsKeptOrLeft(t *testing.T) {
	s := NewSidebar(tree())
	// Rows: the desk, people, restart, tooling, sidebar and its bays.
	toRow(s, "restart")
	if s.Current().Name != "restart" {
		t.Fatalf("on %s", s.Current().Name)
	}
	// Typing a filter that drops restart moves the cursor to the first
	// item listed and asks for nothing to be shown.
	for _, key := range []string{"F", "s", "i", "d"} {
		if a := s.Key(key); a != None {
			t.Errorf("%s: %v", key, a)
		}
	}
	if cur := s.Current(); cur.Area || cur.Desk || !strings.HasPrefix(cur.Name, "sidebar") {
		t.Errorf("typing: on %s", cur.Name)
	}
	// Esc returns the cursor to the row the right side shows.
	if a := s.Key("esc"); a != None || s.Current().Name != "restart" {
		t.Errorf("esc: %v on %s", a, s.Current().Name)
	}
	// Enter keeps the filter and shows the cursor's row.
	for _, key := range []string{"F", "s", "i", "d"} {
		s.Key(key)
	}
	if a := s.Key("enter"); a != Show || !strings.HasPrefix(s.Current().Name, "sidebar") {
		t.Errorf("enter: %v on %s", a, s.Current().Name)
	}
}

func TestEnterOnAFilterThatMatchesNothingShowsNothing(t *testing.T) {
	s := NewSidebar(tree())
	for _, key := range []string{"F", "z", "z", "z"} {
		s.Key(key)
	}
	if a := s.Key("enter"); a != None {
		t.Errorf("enter: %v on %s", a, s.Current().Name)
	}
	if n := s.Notice(); n != "nothing matches zzz" {
		t.Errorf("notice = %q", n)
	}
}

func TestTheCursorReturnsToTheShownRowWhenItsOwnRowLeavesTheList(t *testing.T) {
	s := NewSidebar(tree())
	toRow(s, "restart") // under people
	s.Key("k")          // people, while the right side still shows restart
	s.Key("j")          // restart again
	items := tree()
	gone := items["restart"]
	gone.Status, gone.Sites = "closed", nil
	items["restart"] = gone
	s.SetItems(items)
	if s.Current().Name == "restart" {
		t.Fatalf("restart is still listed")
	}
	s.SetItems(tree())
	if s.Current().Name != "restart" {
		t.Errorf("after restart came back: on %s", s.Current().Name)
	}
}

func TestLevelKeysNameTheItemAndItsNewLevel(t *testing.T) {
	s := NewSidebar(tree())
	// Rows: the desk, people, restart, tooling, sidebar and its bays.
	if a := s.Key(">"); a != Deeper {
		t.Fatalf(">: %v", a)
	}
	if item, _, ok := s.LevelChange(Deeper); item != "" || ok {
		t.Errorf("on the desk: %q %v", item, ok)
	}
	s.Key("j")
	if item, _, ok := s.LevelChange(Deeper); item != "" || ok {
		t.Errorf("on an area: %q %v", item, ok)
	}
	s.Key("j")
	if item, level, ok := s.LevelChange(Deeper); item != "restart" || level != LevelPaused || !ok {
		t.Errorf("deeper from front: %s %s %v", item, level, ok)
	}
	if a := s.Key("<"); a != Nearer {
		t.Fatalf("<: %v", a)
	}
	if item, _, ok := s.LevelChange(Nearer); item != "restart" || ok {
		t.Errorf("nearer from front: %s %v", item, ok)
	}
	// A bay's row stands for its item.
	s.Key("G")
	if item, level, ok := s.LevelChange(Deeper); item != "sidebar" || level != LevelPaused || !ok {
		t.Errorf("on a bay row: %s %s %v", item, level, ok)
	}
}

func TestTheCursorKeepsItsPlaceWhenItsRowLeavesTheList(t *testing.T) {
	s := NewSidebar(tree())
	toRow(s, "restart") // the third row
	items := tree()
	gone := items["restart"]
	gone.Level = "back"
	items["restart"] = gone
	s.SetItems(items)
	// people has no other front item, so its row leaves too, and the
	// row now in third place is the next one.
	if cur := s.Current(); cur.Desk || cur.Name == "restart" {
		t.Errorf("after restart left: on %s", cur.Name)
	}
}

func TestMarksAreSetDrawnAndTakenOff(t *testing.T) {
	s := NewSidebar(tree())
	// Rows: the desk, people, restart, tooling, sidebar and its bays.
	toRow(s, "restart")
	if a := s.Key("m"); a != None {
		t.Fatalf("m: %v", a)
	}
	if a := s.Key("a"); a != MarksChanged || s.Marks()["a"] != "restart" {
		t.Fatalf("m a: %v, marks %v", a, s.Marks())
	}
	// The key after m names a mark and does nothing else: a, alone,
	// would change the levels.
	if got := names(s); strings.Contains(got, "images") {
		t.Errorf("m a changed the levels: %s", got)
	}
	s.Key("m")
	s.Key("g")
	lines, _ := s.RenderLines(14, 12)
	if got := lines[2].String(); !strings.HasSuffix(got, " 'a'g") || len([]rune(got)) > 14 {
		t.Errorf("marked row = %q", got)
	}
	if last := lines[2].Spans[len(lines[2].Spans)-1]; last.Style != "key" {
		t.Errorf("mark style = %q", last.Style)
	}
	s.Key("m")
	if a := s.Key("esc"); a != None || len(s.Marks()) != 2 {
		t.Errorf("m esc: %v, marks %v", a, s.Marks())
	}
	s.Key("m")
	if a := s.Key("a"); a != MarksChanged || len(s.Marks()) != 1 {
		t.Errorf("m a on its own row: %v, marks %v", a, s.Marks())
	}
}

func TestAMarkBringsItsRowIntoTheListAndTwoQuotesGoBack(t *testing.T) {
	s := NewSidebar(tree())
	s.SetMarks(map[string]string{"i": "images", "r": "restart", "b": "sidebar loom/b19", "x": "nothing"})
	// images is not at the front level, so the levels widen to show it.
	s.Key("'")
	if a := s.Key("i"); a != Show || s.Current().Name != "images" || s.Notice() == "" {
		t.Fatalf("'i: %v on %s, notice %q", a, s.Current().Name, s.Notice())
	}
	// A filter that hides restart is cleared.
	for _, key := range []string{"F", "i", "m", "a", "g", "enter"} {
		s.Key(key)
	}
	s.Key("'")
	if a := s.Key("r"); a != Show || s.Current().Name != "restart" || s.Notice() != "filter cleared" {
		t.Fatalf("'r: %v on %s, notice %q", a, s.Current().Name, s.Notice())
	}
	// A folded area above the row is unfolded.
	s.Key("k")
	s.Key(" ")
	if !s.Current().Folded {
		t.Fatalf("people is not folded")
	}
	s.Key("'")
	if a := s.Key("r"); a != Show || s.Current().Name != "restart" {
		t.Fatalf("'r under a fold: %v on %s", a, s.Current().Name)
	}
	s.Key("'")
	if a := s.Key("b"); a != Show || s.Current().Name != "sidebar loom/b19" {
		t.Fatalf("'b: %v on %s", a, s.Current().Name)
	}
	s.Key("'")
	if a := s.Key("'"); a != Show || s.Current().Name != "restart" {
		t.Fatalf("'': %v on %s", a, s.Current().Name)
	}
	// A mark that is not set, and one whose item is gone, move nothing.
	for _, key := range []string{"z", "x"} {
		s.Key("'")
		if a := s.Key(key); a != None || s.Current().Name != "restart" || s.Notice() == "" {
			t.Errorf("'%s: %v on %s, notice %q", key, a, s.Current().Name, s.Notice())
		}
	}
}

func TestMarksOfClosedOrMissingItemsAreForgottenAndTheRestAreListed(t *testing.T) {
	items := tree()
	s := NewSidebar(items)
	s.SetMarks(map[string]string{"d": DeskRow, "r": "restart", "b": "sidebar loom/b19", "x": "nothing", "o": "old"})
	lines := MarkLines(s.Marks(), items)
	var text []string
	for _, line := range lines {
		text = append(text, line.String())
	}
	if got := strings.Join(text, "|"); !strings.Contains(got, "'r  restart  ") || !strings.Contains(got, "'x  nothing  closed or gone") ||
		!strings.HasPrefix(got, "  'b  sidebar loom/b19") {
		t.Errorf("mark lines = %s", got)
	}
	// old is closed and nothing does not exist.
	if !s.ForgetMarks() {
		t.Fatal("no mark was forgotten")
	}
	if got := s.Marks(); len(got) != 3 || got["d"] != DeskRow || got["r"] != "restart" || got["b"] != "sidebar loom/b19" {
		t.Errorf("marks kept = %v", got)
	}
	if s.ForgetMarks() {
		t.Error("a second pass forgot a mark")
	}
	if got := MarkLines(nil, items); len(got) != 1 || !strings.Contains(got[0].String(), "none") {
		t.Errorf("no marks = %v", got)
	}
}

func TestARowSaysWhenItsBayIsGone(t *testing.T) {
	s := NewSidebar(tree())
	s.SetMissing(map[string]bool{"loom/b7": true, "loom/b19": true})
	lines, _ := s.RenderLines(60, 12)
	var text []string
	for _, line := range lines {
		text = append(text, line.String())
	}
	all := strings.Join(text, "\n")
	// restart has the one bay loom/b7; sidebar has bay/b8 and loom/b19.
	for _, want := range []string{"▶ restart ?1! (bay gone)", "↳ loom/b19 (gone)", "↳ ● bay/b8"} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in:\n%s", want, all)
		}
	}
	if strings.Contains(all, "↳ bay/b8 (gone)") || strings.Count(all, "(bay gone)") != 1 {
		t.Errorf("marked a bay that exists:\n%s", all)
	}
}

func TestTheShownRowIsMarkedWhenTheCursorIsOnAnotherRow(t *testing.T) {
	s := NewSidebar(tree())
	// Lines: the desk, people, restart, tooling, sidebar and its bays.
	marked := func() string {
		lines, _ := s.RenderLines(40, 12)
		var out []string
		for k, line := range lines {
			if line.Shown {
				out = append(out, fmt.Sprint(k))
			}
		}
		return strings.Join(out, ",")
	}
	for _, c := range []struct{ key, want string }{
		{"", ""},  // the desk shows itself
		{"j", ""}, // people shows its own status page
		{"j", ""}, // restart shows itself
		{"j", ""}, // tooling shows its own status page
		{"j", ""}, // sidebar has two bays and shows its own status page
		{"j", ""}, // the first bay shows itself
	} {
		if c.key != "" {
			s.Key(c.key)
		}
		if got := marked(); got != c.want {
			t.Errorf("after %q on %s: marked lines %q, want %q", c.key, s.Current().Name, got, c.want)
		}
	}
}

func TestMovingTheCursorAsksForTheRowToBeShownAndSpaceFoldsAnArea(t *testing.T) {
	s := NewSidebar(tree())
	// Rows: the desk, people, restart, tooling, sidebar and its bays.
	if a := s.Key("?"); a != Help {
		t.Errorf("?: %v", a)
	}
	// j and k show the row they land on, and report nothing at an end.
	if a := s.Key("k"); a != None {
		t.Errorf("k at the top: %v", a)
	}
	if a := s.Key("j"); a != Show || !s.Current().Area {
		t.Errorf("j onto an area: %v on %s", a, s.Current().Name)
	}
	if a := s.Key("G"); a != Show {
		t.Errorf("G: %v", a)
	}
	if a := s.Key("G"); a != None {
		t.Errorf("G when already last: %v", a)
	}
	if a := s.Key("j"); a != None {
		t.Errorf("j at the bottom: %v", a)
	}
	s.Key("g")
	s.Key("j")
	// Enter on an area shows its status page and moves to the right side.
	if a := s.Key("enter"); a != ShowAndFocus || s.Rows()[1].Folded || !s.Rows()[1].Area || !s.Shown().Area {
		t.Errorf("enter on an area: %v, folded %v, shows %s", a, s.Rows()[1].Folded, s.Shown().Name)
	}
	if a := s.Key(" "); a != None || !s.Rows()[1].Folded {
		t.Errorf("space on an area: %v, folded %v", a, s.Rows()[1].Folded)
	}
	if got := names(s); strings.Contains(got, "restart") {
		t.Errorf("a folded area still lists its items: %s", got)
	}
	if got := (Line{Spans: rowSpans(s.Rows()[1])}).String(); got != "› people (1) ▶1!" {
		t.Errorf("a folded area draws %q", got)
	}
}

func TestFilterSearchesTheLevelsShownAndEscapeRestoresTheList(t *testing.T) {
	s := NewSidebar(tree())
	s.Key("F")
	for _, r := range "imag" {
		s.Key(string(r))
	}
	// images is not at the front level.
	if got := names(s); got != DeskRow {
		t.Errorf("filtered rows at the front level = %s", got)
	}
	s.Key("esc")
	s.Key("a")
	s.Key("a")
	before := names(s)
	s.Key("F")
	for _, r := range "imag" {
		s.Key(string(r))
	}
	if got := names(s); got != DeskRow+",people,images" {
		t.Errorf("filtered rows = %s", got)
	}
	if a := s.Key("enter"); a != Show {
		t.Errorf("enter while typing = %v", a)
	}
	s.Key("j")
	s.Key("j")
	if a := s.Key("enter"); a != ShowAndFocus || s.Current().Name != "images" {
		t.Errorf("enter on the match: %v on %s", a, s.Current().Name)
	}
	s.Key("esc")
	if got := names(s); got != before {
		t.Errorf("after escape = %s", got)
	}
}

func TestCursorStaysOnItsItemWhenTheItemsChange(t *testing.T) {
	s := NewSidebar(tree())
	for k := 0; k < 4; k++ {
		s.Key("j")
	}
	items := tree()
	items["first"] = Item{Name: "first", Title: "New", Kind: "goal", Parent: ptr("people"),
		Status: "open", Level: "front", Created: "0"}
	s.SetItems(items)
	if s.Current().Name != "sidebar" {
		t.Errorf("cursor moved to %s", s.Current().Name)
	}
}

func TestRenderKeepsTheCursorInViewAndClipsLongLines(t *testing.T) {
	s := NewSidebar(tree())
	s.Key("G")
	lines, cursor := s.Render(12, 4)
	if len(lines) != 4 {
		t.Fatalf("%d lines", len(lines))
	}
	if !strings.Contains(lines[cursor], "↳ ○ loo") {
		t.Errorf("cursor line = %q", lines[cursor])
	}
	for _, line := range lines {
		if len([]rune(line)) > 12 {
			t.Errorf("line wider than the pane: %q", line)
		}
	}
}

// fakeTmux records the commands a View runs and answers the reads it makes.
type fakeTmux struct {
	version string // the tmux server's version
	calls   []string
	exists  map[string]bool   // window ids and "=session:window" targets that exist
	panes   int               // panes in the view window: the sidebar, then the client
	noList  bool              // the sidebar's pane has gone and the client's remains
	clients string            // ttys list-clients prints
	aux     []string          // ids of the linked windows in the aux session
	stuck   map[string]bool   // ids unlink-window refuses to remove
	bell    map[string]bool   // "=session:window" targets whose tab has the bell flag
	oldAux  bool              // the right pane's client was started for the session's old name
	waiting map[string]string // "-w =session:window" or "-p =session:window" and the window's or its current pane's own @bay-waiting
	dead    map[string]bool   // ids of panes in the view window whose program has ended
	active  string            // the id of the aux session's current window, which the right pane shows
	fail    map[string]bool   // tmux commands that fail
}

func (f *fakeTmux) run(args ...string) (string, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	if f.fail[args[0]] {
		return "", fmt.Errorf("%s failed", args[0])
	}
	switch args[0] {
	case "switch-client":
		f.active = strings.TrimPrefix(args[len(args)-1], itemTarget)
	case "display-message":
		switch args[len(args)-1] {
		case "#{version}":
			return f.version + "\n", nil
		case "#{window_bell_flag}":
			if f.bell[args[3]] {
				return "1\n", nil
			}
			return "0\n", nil
		case "#{window_id}":
			return "@3\n", nil
		}
		return "/dev/ttys9\n", nil
	case "show-options":
		if args[len(args)-1] == "@bay-waiting" {
			return f.waiting[strings.TrimSuffix(args[1], "qv")+" "+args[3]] + "\n", nil
		}
	case "has-session":
		for target := range f.exists {
			if strings.HasPrefix(target, args[2]+":") {
				return "", nil
			}
		}
		return "", fmt.Errorf("can't find session")
	case "list-windows":
		if args[1] == "-t" && args[2] != itemTarget {
			// A dock's windows: its bay windows, and @3, its current window.
			out := "@3\n"
			for target := range f.exists {
				if strings.HasPrefix(target, "@") && target != "@3" {
					out += target + "\n"
				}
			}
			return out, nil
		}
		if args[1] == "-t" && strings.Contains(args[len(args)-1], "window_active") {
			out := ""
			for _, id := range append([]string{"@status"}, f.aux...) {
				flag := "0"
				if id == f.active {
					flag = "1"
				}
				out += flag + " " + id + "\n"
			}
			return out, nil
		}
		if args[1] == "-t" {
			out := ""
			if f.exists[statusTarget] {
				out = "@status\n"
			}
			return out + strings.Join(f.aux, "\n") + "\n", nil
		}
		// A window named like the docket sessions but in another session
		// must not be taken for one of them.
		out := "@1 =_docket-desk-old:view\n"
		for target := range f.exists {
			id := target
			if strings.HasPrefix(target, "=") {
				id = "@" + target[strings.Index(target, ":")+1:]
			}
			out += id + " " + target + "\n"
		}
		return out, nil
	case "list-panes":
		if len(args) > 2 && strings.HasPrefix(args[2], "=loom:@") {
			// A dock window's panes: two, named after the window.
			w := strings.TrimPrefix(args[2], "=loom:@")
			return "%" + w + "1\n%" + w + "2\n", nil
		}
		// The sidebar's pane may have been started by another copy of bay.
		started := []string{"%1\t\"/other/bay docket sidebar\"", "%2\t\"env -u TMUX tmux -S \"${TMUX%%,*}\" attach-session -t '=_docket-item'\""}
		if f.oldAux {
			started[1] = "%2\t\"env -u TMUX tmux -S \"${TMUX%%,*}\" attach-session -t '=docket-aux'\""
		}
		for k, id := range []string{"%1", "%2"} {
			if f.dead[id] {
				started[k] += "\t1"
			}
		}
		if f.noList {
			return started[1] + "\n", nil
		}
		return strings.Join(started[:f.panes], "\n") + "\n", nil
	case "respawn-pane":
		delete(f.dead, args[3])
	case "list-clients":
		return f.clients, nil
	case "rename-window":
		if f.exists[args[2]] {
			delete(f.exists, args[2])
			f.exists[args[2][:strings.Index(args[2], ":")+1]+args[3]] = true
		}
	case "rename-session":
		for target := range f.exists {
			if rest, ok := strings.CutPrefix(target, args[2]+":"); ok {
				delete(f.exists, target)
				f.exists["="+args[3]+":"+rest] = true
			}
		}
		if len(args) > 5 {
			return f.run(args[5:]...)
		}
	case "new-session":
		f.exists["="+args[3]+":"+args[5]] = true
		if args[3] == ViewSession {
			f.panes = 1
		}
	case "new-window":
		f.exists[args[3]+args[5]] = true
		if args[3] == "="+ViewSession+":" {
			f.panes = 1
		}
	case "split-window":
		if f.noList {
			f.noList, f.panes = false, 2
		} else {
			f.panes++
		}
		if args[len(args)-1] == "bay docket sidebar" {
			return "%3\n", nil
		}
	case "link-window":
		f.aux = append(f.aux, args[3])
	case "unlink-window":
		id := strings.TrimPrefix(args[2], itemTarget)
		if f.stuck[id] {
			return "", fmt.Errorf("window only linked to one session")
		}
		kept := f.aux[:0]
		for _, w := range f.aux {
			if w != id {
				kept = append(kept, w)
			}
		}
		f.aux = kept
	}
	return "", nil
}

func (f *fakeTmux) ran(prefix string) int {
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func newFakeView(f *fakeTmux) *View {
	return &View{
		Tmux: f.run, SidebarCommand: "bay docket sidebar", TmuxCommand: "tmux",
		BayWindow: func(ref string) (string, bool) {
			if ref == "loom/b7" {
				return "@7", true
			}
			if ref == "loom/b9" {
				return "@9", true
			}
			return "", false
		},
		StatusCommand: func(item string) string { return "bay docket status " + item },
		RoundCommand:  func(round, row string) string { return "bay docket round " + round + " --row " + row },
		StartDesk:     func() error { f.exists[deskTarget] = true; f.calls = append(f.calls, "start-desk"); return nil },
	}
}

func TestSetupCreatesTheSessionsOnceAndIsSafeToRepeat(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{}}
	v := newFakeView(f)
	if err := v.Setup(); err != nil {
		t.Fatal(err)
	}
	if f.ran("new-session") != 2 || f.ran("split-window") != 1 {
		t.Fatalf("first setup: %v", f.calls)
	}
	if f.ran("set-option -w -t =_docket-item:status remain-on-exit on") != 1 {
		t.Errorf("the status window is not kept when its pager quits: %v", f.calls)
	}
	if f.ran("set-option -t =_docket: prefix None") != 1 || f.ran("set-option -t =_docket: key-table docket") != 1 {
		t.Errorf("session options not set: %v", f.calls)
	}
	for _, key := range []string{"M-J F5", "M-K F6", "M-N F9", "M-P F10", "M-Space F7", "M-1 F12 1", "M-9 F12 9"} {
		k, sent, _ := strings.Cut(key, " ")
		// Each of these keys reaches the list whether it is collapsed or
		// hidden by a zoomed pane.
		want := "bind-key -T docket " + k + " send-keys -t %1 " + sent
		if f.ran(want) != 1 {
			t.Errorf("step key %s not bound as %q: %v", k, want, f.calls)
		}
	}
	// Option-j moves to the right side and goes on to the second client,
	// wherever the keyboard is.
	for _, want := range []string{
		`bind-key -T docket M-j select-pane -t =_docket:view.{right} \; send-keys -t =_docket:view.{right} M-j`,
		`bind-key -T docket M-k select-pane -t =_docket:view.{right} \; send-keys -t =_docket:view.{right} M-k`,
		"bind-key -T docket M-K send-keys -t %1 F6",
		"bind-key -T docket M-r send-keys -t %1 F12 r",
		`bind-key -T docket M-g select-pane -t %1 \; send-keys -t %1 F12 /`,
	} {
		if f.ran(want) != 1 {
			t.Errorf("not bound as %q: %v", want, f.calls)
		}
	}
	if f.ran("bind-key -T docket M-h select-pane -t %1") != 1 ||
		f.ran("bind-key -T docket M-l select-pane -t =_docket:view.{right}") != 1 {
		t.Errorf("Option-h and Option-l do not choose the list and the right side: %v", f.calls)
	}
	if f.ran("bind-key -T docket M-? send-keys -t %1 F8") != 1 {
		t.Errorf("the state key is not bound: %v", f.calls)
	}
	for _, want := range []string{
		"bind-key -T docket M-B send-keys -t %1 F11",
		"bind-key -T docket MouseDrag1Border resize-pane -M",
		"bind-key -T docket DoubleClick1Border resize-pane -t %1 -x 36",
	} {
		if f.ran(want) != 1 {
			t.Errorf("not bound: %q in %v", want, f.calls)
		}
	}
	// The width is set when the panes are started and not again, so a
	// width chosen later is kept.
	if f.ran("resize-pane -t %1 -x 36") != 1 {
		t.Errorf("first setup did not set the width once: %v", f.calls)
	}
	defer func() {
		if f.ran("resize-pane") != 1 {
			t.Errorf("a later setup changed the width: %v", f.calls)
		}
	}()
	emptied := 0
	for _, c := range f.calls {
		if c == "unbind-key -q -a -T docket" {
			emptied++
		}
	}
	// The other four are the two bookmark tables and the right pane's two
	// tables.
	if emptied != 1 || f.ran("unbind-key") != 5 {
		t.Errorf("the view's key tables were not emptied once each")
	}
	for _, want := range []string{
		"bind-key -T docket M-' switch-client -T docket-mark-go",
		"bind-key -T docket M-M switch-client -T docket-mark-set",
	} {
		if f.ran(want) != 1 {
			t.Errorf("bookmark key not bound as %q", want)
		}
	}
	for _, want := range []string{
		"bind-key -T docket-mark-go a send-keys -t %1 F12 ' a ;",
		"; bind-key -T docket-mark-go ' send-keys -t %1 F12 ' '",
		"; bind-key -T docket-mark-set 9 send-keys -t %1 F12 m 9",
	} {
		found := false
		for _, c := range f.calls {
			found = found || strings.Contains(c, want)
		}
		if !found {
			t.Errorf("bookmark table lacks %q", want)
		}
	}
	leaveBound := false
	defer func() {
		if !leaveBound {
			t.Errorf("the key that leaves the view is not bound: %v", f.calls)
		}
	}()
	if f.ran(`bind-key -T docket MouseDown1Pane select-pane -t = \; send-keys -M`) != 1 {
		t.Errorf("the mouse press is not bound to both commands: %v", f.calls)
	}
	// A drag over the status window, when its program asked for presses
	// only, starts copy mode in the right pane; any other drag is passed on.
	drag := "bind-key -T docket MouseDrag1Pane if-shell -F -t = #{pane_at_left} send-keys -M " +
		"if-shell -F -t '=_docket-item:' '#{&&:#{==:#{window_name},status},#{!:#{||:#{pane_in_mode},#{mouse_button_flag},#{mouse_all_flag}}}}' 'copy-mode -M' 'send-keys -M'"
	if f.ran(drag) != 1 {
		t.Errorf("the mouse drag is not bound as %q: %v", drag, f.calls)
	}
	for _, c := range f.calls {
		if c == "bind-key -T docket M-D if-shell -F #{client_last_session} switch-client -l detach-client" {
			leaveBound = true
		}
		if strings.HasPrefix(c, "bind-key") && !strings.HasPrefix(c, "bind-key -T docket ") &&
			!strings.HasPrefix(c, "bind-key -T docket-mark-") {
			t.Errorf("a key was bound outside the docket tables: %s", c)
		}
		// The only option set on a pane is on the sidebar's own.
		if strings.HasPrefix(c, "set-option") && !strings.Contains(c, "-t =_docket") &&
			!strings.HasPrefix(c, "set-option -p -t %1 remain-on-exit") {
			t.Errorf("an option was set outside the docket sessions: %s", c)
		}
	}
	if err := v.Setup(); err != nil {
		t.Fatal(err)
	}
	if f.ran("new-session") != 2 || f.ran("split-window") != 1 {
		t.Errorf("second setup created more: %v", f.calls)
	}
}

func TestTheViewsKeysKeepThePanesDrawn(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{}, version: "3.7b"}
	v := newFakeView(f)
	v.BayKeys = []BayKey{{Key: "M-o", Command: `display-message -d 2000 "agent" \; switch-client -T bay-agent`, Tmux: true}}
	if err := v.Setup(); err != nil {
		t.Fatal(err)
	}
	shown := 0
	for _, call := range f.calls {
		if !strings.HasPrefix(call, "bind-key") || !strings.Contains(call, "display-message") {
			continue
		}
		shown++
		if !strings.Contains(call, "display-message -C ") || !strings.Contains(call, tmux.PastList) {
			t.Errorf("stops the panes drawing, or starts beneath the list: %s", call)
		}
	}
	if shown != 4 {
		t.Errorf("%d keys show a message, want M-p, M-', M-M and M-o: %v", shown, f.calls)
	}
	if got := itemPrefixBindings("bind-key -T prefix d detach-client", true); !strings.Contains(got, "display-message -C '"+tmux.PastList+"not in") {
		t.Errorf("the right pane's prefix key: %s", got)
	}
}

func TestSetupBindsBaysKeysToRunFromTheShownBaysFolder(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{}}
	v := newFakeView(f)
	v.BayKeys = []BayKey{
		{Key: "M-s", Command: "bay shell --pane", Verb: "run-shell"},
		{Key: "M-x", Command: "bay palette --split pane", Verb: "display-popup -w 80% -h 80% -E"},
		{Key: "M-p", Command: "bay palette --split pane", Verb: "display-popup -w 80% -h 80% -E"},
		{Key: "M-g", Command: "bay go --pick", Verb: "run-shell"},
		{Key: "M-o", Command: `display-message -d 2000 "agent" \; switch-client -T bay-agent`, Tmux: true},
		{Table: "bay-agent", Key: "c", Command: "bay agent claude --pane", Verb: "run-shell"},
		{Table: "bay-agent", Key: "b", Command: `switch-client -T bay-agent-bay`, Tmux: true},
	}
	if err := v.Setup(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`bind-key -T docket M-s run-shell -t =_docket-item: "[ -n '#{@docket-bay-dir}' ] && cd '#{@docket-bay-dir}' && bay shell --pane || true"`,
		"bind-key -T docket M-p display-message not in the docket view",
		`bind-key -T docket M-x if-shell -F "#{@docket-bay-dir}" "display-popup -w 80% -h 80% -E -t =_docket-item: -d '#{@docket-bay-dir}' 'bay palette --split pane || true'"`,
		`bind-key -T docket M-o display-message -d 2000 "agent" ; switch-client -T docket-bay-agent`,
		`bind-key -T docket-bay-agent c run-shell -t =_docket-item: "[ -n '#{@docket-bay-dir}' ] && cd '#{@docket-bay-dir}' && bay agent claude --pane || true"`,
		`bind-key -T docket-bay-agent b switch-client -T docket-bay-agent-bay`,
		"unbind-key -q -a -T docket-bay-agent",
	} {
		if f.ran(want) != 1 {
			t.Errorf("not bound as %q: %v", want, f.calls)
		}
	}
	// Bay's keys that move between panes go to the right side's table.
	v.BayKeys = append(v.BayKeys, BayKey{Key: "M-H", Command: "select-pane -L", Tmux: true, Global: true})
	if got := v.itemBayKeys(); got != "bind-key -T docket-item M-H select-pane -L\n" {
		t.Errorf("the right side's bay keys = %q", got)
	}
	// A key the view gives its own meaning is not bound to bay's command.
	if f.ran("bind-key -T docket M-g run-shell") != 0 {
		t.Errorf("Option-g runs bay's command: %v", f.calls)
	}
}

func TestShowRecordsTheFolderOfTheBayShown(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{"@7": true, statusTarget: true}, panes: 2, clients: "/dev/ttys9\n"}
	v := newFakeView(f)
	v.BayDir = func(ref string) (string, bool) { return "/work/" + ref, ref == "loom/b7" }
	if _, err := v.Show(Row{Name: "x", Bays: []string{"loom/b7"}}, false); err != nil {
		t.Fatal(err)
	}
	if f.ran("set-option -g @docket-bay-dir /work/loom/b7") != 1 {
		t.Errorf("the shown bay's folder is not recorded: %v", f.calls)
	}
	if _, err := v.Show(Row{Name: "x"}, false); err != nil {
		t.Fatal(err)
	}
	if f.ran("set-option -gu @docket-bay-dir") != 1 {
		t.Errorf("the folder stays after a row with no bay is shown: %v", f.calls)
	}
}

func TestShowLinksTheBayWindowIntoTheViewsSessionOrShowsTheRecord(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{"@7": true, "@9": false, statusTarget: true}, panes: 2, clients: "/dev/ttys1\n/dev/ttys9\n"}
	delete(f.exists, "@9")
	v := newFakeView(f)

	note, err := v.Show(Row{Name: "restart", Bays: []string{"loom/b7"}}, true)
	if err != nil || note != "" {
		t.Fatalf("bay window: %q %v", note, err)
	}
	if f.ran("link-window -d -s @7 -t =_docket-item:") != 1 ||
		f.ran("switch-client -c /dev/ttys9 -t =_docket-item:@7") != 1 || f.ran("select-pane") != 1 {
		t.Errorf("calls: %v", f.calls)
	}

	// Showing the same window again links nothing more.
	if _, err := v.Show(Row{Name: "restart", Bays: []string{"loom/b7"}}, false); err != nil {
		t.Fatal(err)
	}
	if f.ran("link-window") != 1 || f.ran("unlink-window") != 0 {
		t.Errorf("calls: %v", f.calls)
	}

	// loom/b9 is in the manifest but its window is gone. Its status page is
	// shown, and the window shown before leaves the view's session.
	note, err = v.Show(Row{Name: "gone", Bays: []string{"loom/b9"}}, false)
	if err != nil || !strings.Contains(note, "no window") {
		t.Fatalf("missing window: %q %v", note, err)
	}
	if f.ran("respawn-window -k -t =_docket-item:status bay docket status gone") != 1 ||
		f.ran("switch-client -c /dev/ttys9 -t =_docket-item:@status") != 1 ||
		f.ran("unlink-window -t =_docket-item:@7") != 1 || len(f.aux) != 0 {
		t.Errorf("calls: %v", f.calls)
	}
	if f.ran("unlink-window -t =_docket-item:@status") != 0 || f.ran("link-window -d -s @status") != 0 {
		t.Errorf("the status window was linked or unlinked: %v", f.calls)
	}
	if f.ran("select-pane") != 1 {
		t.Errorf("focus moved without being asked: %v", f.calls)
	}

	if _, err := v.Show(Row{Name: "sidebar bay/b8", Bays: []string{"bay/b8"}, Bay: "bay/b8"}, false); err != nil {
		t.Fatal(err)
	}
	if f.ran("respawn-window -k -t =_docket-item:status bay docket status sidebar") != 1 {
		t.Errorf("a bay row did not show its item's status page: %v", f.calls)
	}

	// An area shows its status page; with focus the keyboard moves there.
	if note, err := v.Show(Row{Name: "people", Area: true}, false); err != nil || note != "" ||
		f.ran("respawn-window -k -t =_docket-item:status bay docket status people") != 1 || f.ran("select-pane") != 1 {
		t.Errorf("an area's page was not shown: %q %v", note, f.calls)
	}
	if _, err := v.Show(Row{Name: "people", Area: true}, true); err != nil || f.ran("select-pane") != 2 {
		t.Errorf("enter on an area: %v", f.calls)
	}

	// A round's row shows the round's page.
	if note, err := v.Show(Row{Name: "restart r3", Round: "r3", BayRow: "restart loom/b7"}, true); err != nil || note != "" ||
		f.ran("respawn-window -k -t =_docket-item:status bay docket round r3 --row restart loom/b7") != 1 || f.ran("select-pane") != 3 {
		t.Errorf("a round's page was not shown: %q %v", note, f.calls)
	}

	// While the view shows status pages, a row with a window shows its
	// page, and the window is not marked as seen.
	v.Page = true
	seen := f.ran("set-option -wu -t =loom:@7 @bay-waiting")
	if _, err := v.Show(Row{Name: "restart", Bays: []string{"loom/b7"}}, false); err != nil ||
		f.ran("respawn-window -k -t =_docket-item:status bay docket status restart") != 1 || f.ran("set-option -wu -t =loom:@7 @bay-waiting") != seen {
		t.Errorf("the page of a row with a window: %v", f.calls)
	}
	if _, err := v.Show(Row{Name: DeskRow, Desk: true}, false); err != nil ||
		f.ran("respawn-window -k -t =_docket-item:status bay docket status "+DeskRow) != 1 {
		t.Errorf("the page of the desk: %v", f.calls)
	}
}

func TestShowClearsTheWaitingMarkAndTheDocksBellFlag(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{"@7": true, "@9": true, statusTarget: true}, panes: 2, clients: "/dev/ttys9\n",
		bell: map[string]bool{"=loom:@9": true}}
	v := newFakeView(f)

	// No bell on the tab: only the waiting mark is cleared, and the dock's
	// current window is not touched.
	if _, err := v.Show(Row{Name: "restart", Bays: []string{"loom/b7"}}, false); err != nil {
		t.Fatal(err)
	}
	if f.ran("set-option -wu -t =loom:@7 @bay-waiting") != 1 || f.ran("set-option -pu -t %71 @bay-waiting") != 1 ||
		f.ran("set-option -pu -t %72 @bay-waiting") != 1 || f.ran("select-window") != 0 {
		t.Errorf("calls: %v", f.calls)
	}

	// A bell on the tab: the window is selected in its dock, then the
	// dock's current window is selected again.
	before := len(f.calls)
	if _, err := v.Show(Row{Name: "other", Bays: []string{"loom/b9"}}, false); err != nil {
		t.Fatal(err)
	}
	var selects []string
	for _, c := range f.calls[before:] {
		if strings.HasPrefix(c, "select-window") {
			selects = append(selects, c)
		}
	}
	if strings.Join(selects, "|") != "select-window -t =loom:@9|select-window -t =loom:@3" {
		t.Errorf("selects: %v", selects)
	}

	// The desk and the record are not bay windows and are left alone.
	before = len(f.calls)
	if _, err := v.Show(Row{Name: "gone", Bays: []string{"loom/b1"}}, false); err != nil {
		t.Fatal(err)
	}
	for _, c := range f.calls[before:] {
		if strings.HasPrefix(c, "set-window-option") {
			t.Errorf("the record was marked seen: %v", c)
		}
	}
}

func TestShowKeepsAWindowThatOnlyTheViewHolds(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{"@7": true, "@5": true, statusTarget: true}, panes: 2, clients: "/dev/ttys9\n",
		aux: []string{"@5"}, stuck: map[string]bool{"@5": true}}
	v := newFakeView(f)
	note, err := v.Show(Row{Name: "restart", Bays: []string{"loom/b7"}}, false)
	if err != nil || !strings.Contains(note, "@5") {
		t.Fatalf("note = %q, err = %v", note, err)
	}
	if f.ran("kill-window") != 0 || f.ran("unlink-window -k") != 0 {
		t.Errorf("a window was killed: %v", f.calls)
	}
}

func TestShowStartsTheDeskOnlyWhenItIsNotRunning(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{statusTarget: true}, panes: 2, clients: "/dev/ttys9\n"}
	v := newFakeView(f)
	for k := 0; k < 2; k++ {
		if _, err := v.Show(Row{Name: DeskRow, Desk: true}, false); err != nil {
			t.Fatal(err)
		}
	}
	if f.ran("start-desk") != 1 || f.ran("link-window -d -s @desk") != 1 ||
		f.ran("switch-client -c /dev/ttys9 -t =_docket-item:@desk") != 2 {
		t.Errorf("calls: %v", f.calls)
	}
}

func TestShowRestartsTheRightPaneWhenItHasGoneAndFailsWithoutAClient(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{"@7": true}, panes: 1, clients: "/dev/ttys1\n"}
	v := newFakeView(f)
	_, err := v.Show(Row{Name: "restart", Bays: []string{"loom/b7"}}, false)
	if err == nil || f.ran("split-window") != 1 || f.ran("switch-client") != 0 {
		t.Errorf("err = %v, calls: %v", err, f.calls)
	}
}

func TestSetupRestartsTheSidebarWhenOnlyTheRightPaneRemains(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{statusTarget: true, viewTarget: true}, noList: true}
	v := newFakeView(f)
	for k := 0; k < 2; k++ {
		if err := v.Setup(); err != nil {
			t.Fatal(err)
		}
	}
	if f.ran("split-window -h -b -f -d -P -F #{pane_id} -t =_docket:view bay docket sidebar") != 1 || f.ran("split-window") != 1 {
		t.Errorf("calls: %v", f.calls)
	}
	// The keys name the new pane.
	if f.ran("bind-key -T docket M-N send-keys -t %3 F9") != 1 ||
		f.ran("bind-key -T docket M-J send-keys -t %3 F5") != 1 {
		t.Errorf("calls: %v", f.calls)
	}
}

func TestSetupStartsAPaneAgainWhoseProgramHasEnded(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{statusTarget: true, viewTarget: true}, panes: 2,
		dead: map[string]bool{"%1": true, "%2": true}}
	v := newFakeView(f)
	for k := 0; k < 2; k++ {
		if err := v.Setup(); err != nil {
			t.Fatal(err)
		}
	}
	// Each pane is started again once, in place, and no pane is added.
	if f.ran("respawn-pane -k -t %1 bay docket sidebar") != 1 || f.ran("respawn-pane -k -t %2 env -u TMUX tmux -S") != 1 ||
		f.ran("respawn-pane") != 2 || f.ran("split-window") != 0 {
		t.Errorf("calls: %v", f.calls)
	}
	if f.ran("bind-key -T docket M-J send-keys -t %1 F5") != 2 {
		t.Errorf("the keys do not name the sidebar's pane: %v", f.calls)
	}
	// The sidebar's pane is kept when the sidebar ends badly, with a line
	// that says how it ended and how to start it again.
	if f.ran("set-option -p -t %1 remain-on-exit failed") != 2 ||
		f.ran("set-option -p -t %1 remain-on-exit-format List ended. Run: docket view") != 2 {
		t.Errorf("calls: %v", f.calls)
	}
	if !strings.Contains(listEnded, "killed by signal #{pane_dead_signal}") || !strings.HasPrefix(listEnded, "List ended. Run: docket view") {
		t.Errorf("the line a dead pane shows: %q", listEnded)
	}
}

func TestSetupPutsMessagesAtTheBottomInTheViewsSessionsOnly(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{}}
	v := newFakeView(f)
	if err := v.Setup(); err != nil {
		t.Fatal(err)
	}
	if f.ran("set-option -t =_docket: status-position bottom") != 1 ||
		f.ran("set-option -t =_docket-item: status-position bottom") != 1 {
		t.Errorf("calls: %v", f.calls)
	}
	for _, c := range f.calls {
		if strings.Contains(c, "status-position") && (strings.Contains(c, " -g") || !strings.Contains(c, "-t =_docket")) {
			t.Errorf("status-position was set outside the view's sessions: %s", c)
		}
	}
}

func TestSetupMakesTheViewWindowInASessionThatLostIt(t *testing.T) {
	// The view's session is alive with another window, and its view
	// window is gone.
	f := &fakeTmux{exists: map[string]bool{statusTarget: true, "=" + ViewSession + ":other": true}}
	v := newFakeView(f)
	if err := v.Setup(); err != nil {
		t.Fatal(err)
	}
	if f.ran("new-window -d -t =_docket: -n view bay docket sidebar") != 1 || f.ran("new-session") != 0 {
		t.Errorf("calls: %v", f.calls)
	}
	if !f.exists[viewTarget] {
		t.Errorf("the view window was not made: %v", f.exists)
	}
}

func TestShiftJAndKJumpTenRowsAndStopAtTheEnds(t *testing.T) {
	items := map[string]Item{}
	for k := 0; k < 25; k++ {
		name := fmt.Sprintf("item%02d", k)
		items[name] = Item{Name: name, Level: "front", Status: "open"}
	}
	s := NewSidebar(items)
	last := len(s.Rows()) - 1
	if last < 2*JumpRows {
		t.Fatalf("too few rows to test a jump: %d", last+1)
	}
	at := func() int {
		for k, r := range s.Rows() {
			if r.Name == s.Current().Name {
				return k
			}
		}
		return -1
	}
	if a := s.Key("K"); a != None || at() != 0 {
		t.Errorf("K at the top: %v at %d", a, at())
	}
	if a := s.Key("J"); a != Show || at() != JumpRows {
		t.Errorf("J: %v at %d", a, at())
	}
	s.Key("J")
	if a := s.Key("J"); a != Show || at() != last {
		t.Errorf("J near the bottom: %v at %d, last %d", a, at(), last)
	}
	if a := s.Key("J"); a != None {
		t.Errorf("J at the bottom: %v", a)
	}
	if a := s.Key("K"); a != Show || at() != last-JumpRows {
		t.Errorf("K: %v at %d", a, at())
	}
}

func TestClickGoesToTheRowFoldsAnAreaAndIgnoresLinesBelowTheRows(t *testing.T) {
	s := NewSidebar(tree())
	s.Render(30, 20)
	// Rows: the desk, people, restart, tooling, sidebar.
	if a := s.Click(2, 5); a != Show || s.Current().Name != "restart" {
		t.Errorf("click on an item: %v on %s", a, s.Current().Name)
	}
	if a := s.Click(1, 5); a != Show || s.Current().Name != "people" || s.Current().Folded {
		t.Errorf("first click on an area: %v on %s folded %v", a, s.Current().Name, s.Current().Folded)
	}
	if a := s.Click(1, 5); a != Show || s.Current().Name != "people" || !s.Current().Folded {
		t.Errorf("second click on an area: %v on %s folded %v", a, s.Current().Name, s.Current().Folded)
	}
	if a := s.Click(1, 5); a != Show || s.Current().Folded {
		t.Errorf("third click on an area: %v folded %v", a, s.Current().Folded)
	}
	at := s.Current().Name
	for _, line := range []int{-1, len(s.Rows()), 19, 40} {
		if a := s.Click(line, 5); a != None || s.Current().Name != at {
			t.Errorf("click on line %d: %v on %s", line, a, s.Current().Name)
		}
	}
	// A click counts from the first row drawn, not the first row.
	s = NewSidebar(tree())
	s.Key("G")
	s.Render(30, 4) // room for the last two rows
	rows := s.Rows()
	last := len(rows) - 1
	if rows[last].Area || rows[last-1].Area {
		t.Fatalf("the test needs two rows that are not areas at the end")
	}
	if a := s.Click(0, 5); a != Show || s.Current().Name != rows[last-1].Name {
		t.Errorf("click on the first row drawn: %v on %s", a, s.Current().Name)
	}
	if a := s.Click(1, 5); a != Show || s.Current().Name != rows[last].Name {
		t.Errorf("click on the second row drawn: %v on %s", a, s.Current().Name)
	}
}

func TestWheelScrollsTheRowsWithoutMovingTheCursorAndStopsAtTheEnds(t *testing.T) {
	items := map[string]Item{}
	for k := 0; k < 25; k++ {
		name := fmt.Sprintf("item%02d", k)
		items[name] = Item{Name: name, Level: "front", Status: "open"}
	}
	s := NewSidebar(items)
	rows := s.Rows()
	first := func() string {
		lines, _ := s.Render(30, 7) // five rows and the bars
		return lines[0]
	}
	top := first()
	if a := s.Key("wheelup"); a != None || first() != top {
		t.Errorf("wheel up at the top moved the rows: %v", a)
	}
	for k := 0; k < 3; k++ {
		if a := s.Key("wheeldown"); a != None {
			t.Errorf("the wheel asked for %v", a)
		}
	}
	if got := first(); !strings.Contains(got, rows[3].Name) {
		t.Errorf("after three steps the first line is %q, want %s", got, rows[3].Name)
	}
	if s.Current().Name != rows[0].Name {
		t.Errorf("the wheel moved the cursor to %s", s.Current().Name)
	}
	if _, cursor := s.Render(30, 7); cursor >= 0 && cursor < 5 {
		t.Errorf("the cursor's row is drawn at line %d after scrolling past it", cursor)
	}
	// A click lands on the row drawn under it.
	if a := s.Click(1, 5); a != Show || s.Current().Name != rows[4].Name {
		t.Errorf("click after scrolling: %v on %s", a, s.Current().Name)
	}
	for k := 0; k < 100; k++ {
		s.Key("wheeldown")
	}
	if got := first(); !strings.Contains(got, rows[len(rows)-5].Name) {
		t.Errorf("the wheel scrolled past the end: first line %q", got)
	}
	// The next key brings the cursor's row back into sight.
	s.Key("k")
	if _, cursor := s.Render(30, 7); cursor < 0 || cursor >= 5 {
		t.Errorf("after a key the cursor's row is not drawn: line %d", cursor)
	}
}

func TestParseKeysNamesKeysAndKeepsAnUnfinishedKeyForTheNextRead(t *testing.T) {
	wheel := "\x1b[<65;5;7M"
	for _, c := range []struct{ input, want, rest string }{
		{"j", "j", ""},
		{"\r", "enter", ""},
		{"\x1b", "esc", ""},
		{"\x7f\x03", "backspace ctrl-c", ""},
		{"\x1b[A\x1bOB", "up down", ""},
		{"é/", "é /", ""},
		{"\x1b[<0;5;7M", "click:6:4", ""},
		{"\x1b[<0;5;7m", "release:6:4", ""},
		{"\x1b[<2;5;7m", "", ""}, // another button's release
		{"\x1b[<64;5;7M" + wheel, "wheelup wheeldown", ""},
		{"\x1b[<2;5;7M\x1b[1;5C\x1bj", "", ""},                           // another button, another key, Option-j
		{"\x1b[15~\x1b[20~\x1b[21~\x1b[24~\x1b[2~", "f5 f9 f10 f12", ""}, // Insert has no name
		// A report cut at each point leaves no stray keys.
		{wheel + wheel[:1], "wheeldown", wheel[:1]},
		{wheel + wheel[:2], "wheeldown", wheel[:2]},
		{wheel + wheel[:7], "wheeldown", wheel[:7]},
		{"j\x1bO", "j", "\x1bO"},
		{"j\xc3", "j", "\xc3"}, // the first byte of é
	} {
		keys, rest := ParseKeys(c.input)
		if got := strings.Join(keys, " "); got != c.want || rest != c.rest {
			t.Errorf("ParseKeys(%q) = %q, rest %q; want %q, rest %q", c.input, got, rest, c.want, c.rest)
		}
	}
	// The rest of a cut report completes it on the next read.
	_, rest := ParseKeys(wheel[:7])
	if keys, rest := ParseKeys(rest + wheel[7:]); len(keys) != 1 || keys[0] != "wheeldown" || rest != "" {
		t.Errorf("a report in two reads gave %q, rest %q", keys, rest)
	}
}

func TestLevelsCycleAndTheHeadingSaysWhichAreShown(t *testing.T) {
	items := tree()
	items["later"] = Item{Name: "later", Kind: "goal", Parent: ptr("people"), Status: "open", Level: "back", Created: "1"}
	items["someday"] = Item{Name: "someday", Kind: "goal", Parent: ptr("people"), Status: "open", Level: "shelved", Created: "2"}
	s := NewSidebar(items)
	for _, c := range []struct{ heading, has, lacks string }{
		{"« ? help", "restart", "later someday"},
		{"« ? help (fb)", "restart later", "someday"},
		{"« ? help (fbs)", "restart later someday", ""},
		{"« ? help", "restart", "later someday"},
	} {
		lines, _ := s.Render(40, 30)
		got := names(s)
		if !strings.HasPrefix(lines[29], c.heading+" ") {
			t.Errorf("the bar above the key reminder = %q, want %q", lines[28], c.heading)
		}
		for _, name := range strings.Fields(c.has) {
			if !strings.Contains(got, name) {
				t.Errorf("%s: %s is missing from %s", c.heading, name, got)
			}
		}
		for _, name := range strings.Fields(c.lacks) {
			if strings.Contains(got, name) {
				t.Errorf("%s: %s is shown in %s", c.heading, name, got)
			}
		}
		s.Key("a")
	}
}

func TestUnfoldAllShowsEveryAreaAndPutsTheFoldsBack(t *testing.T) {
	s := NewSidebar(tree())
	// Rows: the desk, people, restart, tooling, sidebar and its bays.
	s.Key("j")
	s.Key(" ") // fold people
	folded := names(s)
	if strings.Contains(folded, "restart") {
		t.Fatalf("people is not folded: %s", folded)
	}
	s.Key("u")
	if got := names(s); !strings.Contains(got, "restart") {
		t.Errorf("unfold all left people folded: %s", got)
	}
	if lines, _ := s.Render(60, 30); !strings.Contains(lines[29], "all unfolded") {
		t.Errorf("the bar does not say every area is unfolded: %q", lines[29])
	}
	// A fold made in between is dropped when the folds are put back.
	for s.Current().Name != "tooling" {
		s.Key("j")
	}
	s.Key(" ")
	s.Key("u")
	if got := names(s); got != folded {
		t.Errorf("after putting the folds back: %s, want %s", got, folded)
	}
	// The areas above the cursor's row stay unfolded.
	s.Key("u")
	for s.Current().Name != "restart" {
		s.Key("k")
	}
	s.Key("u")
	if got := names(s); !strings.Contains(got, "restart") || s.Current().Name != "restart" {
		t.Errorf("the cursor's row was folded away: %s, cursor on %s", got, s.Current().Name)
	}
}

func TestCollapseAndExpandByKeyAndByClick(t *testing.T) {
	s := NewSidebar(tree())
	s.Render(36, 20)
	if a := s.Key("b"); a != Collapse {
		t.Errorf("b: %v", a)
	}
	// Of 20 lines, 19 are rows and line 19 is the bar with the mark.
	if a := s.Click(19, 0); a != Collapse {
		t.Errorf("click on the mark: %v", a)
	}
	for _, at := range [][2]int{{19, 9}, {20, 0}} {
		if a := s.Click(at[0], at[1]); a != None || !s.Current().Desk {
			t.Errorf("click on a bar at %v: %v on %s", at, a, s.Current().Name)
		}
	}
	if s.Collapsed() {
		t.Error("a full-width list reports that it is collapsed")
	}
	lines, cursor := s.Render(CollapsedWidth, 20)
	// The mark that expands is on the line where the mark that collapses was.
	if len(lines) != 20 || lines[19] != "»" || strings.TrimSpace(strings.Join(lines[:19], "")) != "" || cursor != -1 {
		t.Errorf("collapsed: %q, cursor %d", lines, cursor)
	}
	if a := s.Key("b"); a != Expand {
		t.Errorf("b on a collapsed list: %v", a)
	}
	if a := s.Key("f11"); a != Expand {
		t.Errorf("f11 on a collapsed list: %v", a)
	}
	// Expanding gives back the width the list had, not the first width.
	if s.FullWidth() != 36 {
		t.Errorf("FullWidth = %d", s.FullWidth())
	}
	s.Render(50, 20)
	s.Render(CollapsedWidth, 20)
	if s.FullWidth() != 50 {
		t.Errorf("FullWidth after a wider list = %d", s.FullWidth())
	}
	if a := s.Key("="); a != ResetWidth {
		t.Errorf("=: %v", a)
	}
	if !s.Collapsed() {
		t.Error("a narrow list does not report that it is collapsed")
	}
	if a := s.Click(5, 1); a != Expand || !s.Current().Desk {
		t.Errorf("click on the collapsed list: %v on %s", a, s.Current().Name)
	}
}

func TestKeysSentByTmuxWorkWhileAFilterIsBeingTyped(t *testing.T) {
	s := NewSidebar(tree())
	s.Key("F")
	s.Key("r")
	before := names(s)
	if a := s.Key("f5"); a != Show {
		t.Errorf("f5 while typing: %v", a)
	}
	if a := s.Key("f8"); a != State {
		t.Errorf("f8 while typing: %v", a)
	}
	if names(s) != before {
		t.Errorf("a key sent by tmux changed the filter: %s", names(s))
	}
	// The same letters typed by hand go into the filter.
	s.Key("s")
	if names(s) == before {
		t.Errorf("a typed letter did not change the filter")
	}
}

func TestRowsAreStyledByKindAndTheLastLineIsABar(t *testing.T) {
	s := NewSidebar(tree())
	lines, _ := s.RenderLines(60, 12)
	if len(lines) != 12 || !lines[11].Bar {
		t.Fatalf("%d lines; bar: %v", len(lines), lines[11].Bar)
	}
	styleOf := func(text string) string {
		for _, line := range lines[:11] {
			if line.Bar {
				t.Errorf("a row is drawn as a bar: %q", line.String())
			}
			for _, span := range line.Spans {
				if strings.Contains(span.Text, text) {
					return span.Style
				}
			}
		}
		return "not drawn"
	}
	for text, want := range map[string]string{"the desk": "desk", "⌄": "area", "↳": "bay", "?1": "question", "!": "blocking", " restart": ""} {
		if got := styleOf(text); got != want {
			t.Errorf("%q is drawn as %q, want %q", text, got, want)
		}
	}
	for _, c := range []struct {
		mark   Mark
		symbol string
		style  string
	}{{MarkNeedsYou, "▶", "waiting"}, {MarkWorking, "●", "dim"}, {MarkOutside, "‖", "dim"},
		{MarkLanding, "✓", "dim"}, {MarkIdle, "○", "dim"}, {MarkNoBay, "▷", "dim"}} {
		if symbol, style := c.mark.Symbol(); symbol != c.symbol || style != c.style {
			t.Errorf("Symbol of %v = %q %q", c.mark, symbol, style)
		}
	}
	// In the bar, the names of keys and the mark to click are styled as
	// keys, and what each key does is not.
	bars := map[string]string{}
	for _, line := range lines[11:] {
		for _, span := range line.Spans {
			bars[strings.TrimSpace(span.Text)] = span.Style
		}
	}
	for text, want := range map[string]string{"«": "key", "?": "key", "help": ""} {
		if got, ok := bars[text]; !ok || got != want {
			t.Errorf("in the bars %q is drawn as %q (present %v), want %q", text, got, ok, want)
		}
	}
	// A line too long for the pane is cut inside whichever span crosses
	// the edge, and keeps that span's style.
	narrow, _ := s.RenderLines(12, 12)
	for _, line := range narrow {
		if n := len([]rune(line.String())); n > 12 {
			t.Errorf("%q is %d columns", line.String(), n)
		}
	}
	// The legend names every style a row can have.
	legend := ""
	for _, line := range Legend() {
		for _, span := range line.Spans {
			legend += span.Style + " "
		}
	}
	for _, style := range []string{"area", "desk", "bay", "dim", "waiting", "question", "blocking"} {
		if !strings.Contains(legend, style) {
			t.Errorf("the legend has no entry drawn as %q", style)
		}
	}
}

func TestWrapBreaksAtSpacesAndKeepsLineBreaks(t *testing.T) {
	got := Wrap("one two three\n\nfour averyveryverylongword five\n", 9)
	want := []string{"one two", "three", "", "four", "averyveryverylongword", "five"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("Wrap = %q, want %q", got, want)
	}
}

func TestListHiddenOnlyWhenAnotherPaneIsZoomed(t *testing.T) {
	for _, c := range []struct {
		flags string
		err   error
		want  bool
	}{
		{"10\n", nil, true},             // zoomed, and the list is not the zoomed pane
		{"11\n", nil, false},            // the list itself is zoomed
		{"00\n", nil, false},            // nothing zoomed
		{"", fmt.Errorf("gone"), false}, // tmux could not answer
	} {
		var asked string
		v := &View{Tmux: func(args ...string) (string, error) {
			asked = strings.Join(args, " ")
			return c.flags, c.err
		}}
		if got := v.ListHidden(); got != c.want {
			t.Errorf("flags %q: ListHidden = %v, want %v", c.flags, got, c.want)
		}
		if asked != "display-message -p -t =_docket:view.{left} #{window_zoomed_flag}#{pane_active}" {
			t.Errorf("asked tmux %q", asked)
		}
	}
}

func TestANewSidebarIsGivenTheSavedWidth(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{}}
	v := newFakeView(f)
	v.Width = 52
	if err := v.Setup(); err != nil {
		t.Fatal(err)
	}
	if f.ran("resize-pane -t %1 -x 52") != 1 || f.ran("resize-pane -t %1 -x 36") != 0 {
		t.Errorf("sidebar not given the saved width: %v", f.calls)
	}
}

func TestBookmarkKeysFromTheRightSideActWhileAFilterIsTyped(t *testing.T) {
	s := NewSidebar(tree())
	s.Key("j")
	toRow(s, "sidebar")
	if a := keyShown(s, "j"); a != Show {
		t.Fatalf("j: %v", a)
	}
	shown := s.Current().Name
	// A filter is being typed; while it is, the cursor's row is not shown.
	for _, key := range []string{"F", "p", "e"} {
		s.Key(key)
	}
	// Option-M a: F12, m, a. The mark goes on the row the right side shows.
	for _, key := range []string{"f12", "m"} {
		if a := s.Key(key); a != None {
			t.Fatalf("%s: %v", key, a)
		}
	}
	if a := s.Key("a"); a != MarksChanged || s.Marks()["a"] != shown {
		t.Fatalf("Option-M a: %v, marks %v, shown %s", a, s.Marks(), shown)
	}
	// Option-' a: F12, ', a.
	s.Key("f12")
	s.Key("'")
	if a := s.Key("a"); a != Show || s.Current().Name != shown {
		t.Fatalf("Option-' a: %v on %s", a, s.Current().Name)
	}
	// Without F12, a quote typed into a filter is filter text.
	s.Key("F")
	s.Key("'")
	if a := s.Key("a"); a == Show || s.pending != "" {
		t.Errorf("a quote in a filter named a mark: %v", a)
	}
}

func TestXClosesAnItemOnlyWithNothingListedUnderIt(t *testing.T) {
	items := tree()
	restart := items["restart"]
	restart.Questions = nil
	items["restart"] = restart
	s := NewSidebar(items)
	press := func(keys ...string) (a Action) {
		for _, k := range keys {
			a = s.Key(k)
		}
		return a
	}
	// people has restart and the back item images under it.
	press("j")
	if press("x"); s.Notice() != "people has open items under it: restart, images" {
		t.Errorf("people: %q", s.Notice())
	}
	// restart lists one bay, which the list shows on restart's own row.
	press("j")
	if a := press("x", "f"); a != CloseItem {
		t.Fatalf("x f on %s: %v", s.Current().Name, a)
	}
	if item, outcome, reason := s.CloseRequest(); item != "restart" || outcome != "finished" || reason != "" {
		t.Errorf("request: %s %s %q", item, outcome, reason)
	}
	// Dropping needs a reason.
	if a := press("x", "d", "enter"); a != None || s.Notice() != "a dropped item needs a reason" {
		t.Errorf("empty reason: %v %q", a, s.Notice())
	}
	if a := press("n", "o", "enter"); a != CloseItem {
		t.Fatalf("reason: %v", a)
	}
	if item, outcome, reason := s.CloseRequest(); item != "restart" || outcome != "dropped" || reason != "no" {
		t.Errorf("request: %s %s %q", item, outcome, reason)
	}
	// Esc and any other key give up; j still moves after them.
	if a := press("x", "esc"); a != None {
		t.Errorf("esc: %v", a)
	}
	// tooling has sidebar open under it; the closed item old does not count.
	press("j")
	if press("x"); s.Current().Name != "tooling" || s.Notice() != "tooling has open items under it: sidebar" {
		t.Errorf("%s: %q", s.Current().Name, s.Notice())
	}
	// sidebar lists two bays, shown as rows under it.
	press("j")
	if a := press("x"); a != None || s.Notice() != "" || s.pending != "x" {
		t.Errorf("sidebar: %v %q", a, s.Notice())
	}
	press("esc", "g")
	if press("x"); s.Notice() != "the desk cannot be closed" {
		t.Errorf("desk: %q", s.Notice())
	}
}

func TestXAndShiftXCloseTheBayOnABayRow(t *testing.T) {
	s := NewSidebar(tree())
	s.SetMissing(map[string]bool{"loom/b19": true})
	press := func(keys ...string) (a Action) {
		for _, k := range keys {
			a = s.Key(k)
		}
		return a
	}
	at := func(name string) {
		t.Helper()
		for press("j"); s.Current().Name != name; press("j") {
			if s.Current().Name == s.Rows()[len(s.Rows())-1].Name {
				t.Fatalf("no row %s in %s", name, names(s))
			}
		}
	}
	at("sidebar")
	if press("X"); s.Notice() != "X closes a bay; on a bay's row" {
		t.Errorf("X on an item: %q", s.Notice())
	}
	at("sidebar bay/b8")
	ask := func(key string) Action {
		t.Helper()
		if a := press(key); a != InspectBay {
			t.Fatalf("%s: %v", key, a)
		}
		s.AskBayClose(s.BayAsked(), FinishBay{Ref: s.BayAsked().Ref})
		return None
	}
	ask("x")
	if a := press("y"); a != CloseBay {
		t.Fatalf("x y: %v", a)
	}
	if b := s.BayCloseRequest(); b != (BayClose{Item: "sidebar", Ref: "bay/b8"}) {
		t.Errorf("x: %+v", b)
	}
	ask("X")
	if a := press("y"); a != CloseBay {
		t.Fatalf("X y: %v", a)
	}
	if b := s.BayCloseRequest(); b != (BayClose{Item: "sidebar", Ref: "bay/b8", Force: true}) {
		t.Errorf("X: %+v", b)
	}
	ask("x")
	if a := press("n"); a != None || s.BayCloseRequest().Ref != "" {
		t.Errorf("x n: %v", a)
	}
	// A bay that no longer exists is taken off its item, never forced.
	at("sidebar loom/b19")
	press("X", "y")
	if b := s.BayCloseRequest(); b != (BayClose{Item: "sidebar", Ref: "loom/b19", Gone: true}) {
		t.Errorf("gone: %+v", b)
	}
}

func TestAnOpenAreaIsListedAtItsLevelWhateverIsBeneathItAndAnEmptyOneCanBeClosed(t *testing.T) {
	items := tree()
	items["empty"] = Item{Name: "empty", Title: "Nothing left", Kind: "area", Status: "open", Level: "front"}
	items["backonly"] = Item{Name: "backonly", Title: "Only back items", Kind: "area", Status: "open", Level: "front"}
	items["later"] = Item{Name: "later", Title: "Later", Kind: "goal", Parent: ptr("backonly"), Status: "open", Level: "back"}
	s := NewSidebar(items)
	got := names(s)
	if !strings.Contains(got, "empty") || !strings.Contains(got, "backonly") {
		t.Errorf("rows = %s", got)
	}
	for _, r := range s.Rows() {
		if want := r.Name == "empty"; r.Area && (r.Name == "empty" || r.Name == "backonly") && r.Empty != want {
			t.Errorf("%s: Empty = %v", r.Name, r.Empty)
		}
	}
	goTo := func(name string) {
		s.Key("g")
		for i := 0; i < len(s.Rows()) && s.Current().Name != name; i++ {
			s.Key("j")
		}
		if s.Current().Name != name {
			t.Fatalf("no row %s", name)
		}
	}
	goTo("backonly")
	if a := s.Key("x"); a != None || !strings.Contains(s.Notice(), "open items under it") {
		t.Errorf("x on an area whose items are at hidden levels: %v %q", a, s.Notice())
	}
	goTo("empty")
	if a := s.Key("x"); a != None || s.Notice() != "" {
		t.Errorf("x: %v %q", a, s.Notice())
	}
	if a := s.Key("f"); a != CloseItem {
		t.Errorf("f: %v", a)
	}
}

func TestAWaitingBayMarksItsRowItsItemAndItsArea(t *testing.T) {
	s := NewSidebar(tree())
	if !s.SetWaiting(map[string]bool{"loom/b19": true}) || s.SetWaiting(map[string]bool{"loom/b19": true}) {
		t.Error("SetWaiting reported a change wrongly")
	}
	for _, r := range s.Rows() {
		text := Line{Spans: rowSpans(r)}.String()
		want := map[string]string{"sidebar": "▶ sidebar", "sidebar loom/b19": "↳ ▶ loom/b19", "sidebar bay/b8": "↳ ● bay/b8",
			"tooling": "⌄ tooling ▶1"}[r.Name]
		if want != "" && !strings.Contains(text, want) {
			t.Errorf("row %s drawn as %q, want %q", r.Name, text, want)
		}
	}
}

func TestAnAreaWithABayOfItsOwnCountsItselfAmongTheItemsThatNeedThePerson(t *testing.T) {
	items := tree()
	tooling := items["tooling"]
	tooling.Sites = []Site{{"bay", "bay/b9"}}
	tooling.Questions = []Question{{BlocksAll: true}, {}}
	items["tooling"] = tooling
	items["quiet"] = Item{Name: "quiet", Title: "Quiet", Kind: "area", Status: "open", Level: "front",
		Sites: []Site{{"bay", "bay/b3"}}}
	s := NewSidebar(items)
	s.SetWaiting(map[string]bool{"bay/b9": true})
	var area, quiet Row
	for _, r := range s.Rows() {
		switch r.Name {
		case "tooling":
			area = r
		case "quiet":
			quiet = r
		}
	}
	// The area needs the person, and so does the sidebar item beneath it.
	if area.Tally.Need != 2 || !area.Tally.Blocking || len(area.Bays) != 1 {
		t.Errorf("area row = %+v", area)
	}
	if text := (Line{Spans: rowSpans(area)}).String(); text != "⌄ tooling ▶2! ?2" {
		t.Errorf("area drawn as %q", text)
	}
	if token, _ := quiet.Tally.Token(); token != "" || len(quiet.Bays) != 1 {
		t.Errorf("area with no open items = %+v", quiet)
	}
	for i := 0; i < 20 && s.Current().Name != "tooling"; i++ {
		s.Key("j")
	}
	if got := s.Shown(); got.Area || got.Name != "tooling" || len(got.Bays) != 1 || got.Bays[0] != "bay/b9" {
		t.Errorf("shown = %+v", got)
	}
	// An area with open items under it still cannot be closed.
	if a := s.Key("x"); a != None || !strings.Contains(s.Notice(), "open items under it") {
		t.Errorf("x: %v %q", a, s.Notice())
	}
	// An area with a bay and nothing under it closes from its row.
	for i := 0; i < 20 && s.Current().Name != "quiet"; i++ {
		s.Key("k")
	}
	if s.Current().Name != "quiet" {
		t.Fatalf("cursor on %s", s.Current().Name)
	}
	if a := s.Key("x"); a != None || s.Notice() != "" {
		t.Errorf("x on quiet: %v %q", a, s.Notice())
	}
	if a := s.Key("f"); a != CloseItem {
		t.Errorf("f: %v", a)
	}
}

func TestTheRightPanesPrefixKeysLeaveOutCommandsOnTheViewsSession(t *testing.T) {
	listing := `bind-key    -T prefix       !                    break-pane
bind-key    -T prefix       %                    split-window -h
bind-key    -T prefix       \$                   command-prompt -I "#S" { rename-session "%%" }
bind-key -r -T prefix       Up                   select-pane -U
bind-key    -T prefix       <                    display-menu -T "x" "New After" w { new-window -a }
bind-key    -T prefix       [                    copy-mode
bind-key    -T prefix       d                    detach-client
bind-key    -T prefix       (                    switch-client -p
bind-key    -T prefix       n                    next-window
bind-key    -T prefix       0                    select-window -t :=0
bind-key    -T prefix       l                    last-window
bind-key    -T copy-mode    q                    send-keys -X cancel`
	got := strings.Split(strings.TrimSpace(itemPrefixBindings(listing, false)), "\n")
	want := []string{
		"bind-key -T docket-item-prefix ! display-message 'not in the docket view: this key acts on the view'",
		"bind-key    -T docket-item-prefix       %                    split-window -h",
		"bind-key -T docket-item-prefix \\$ display-message 'not in the docket view: this key acts on the view'",
		"bind-key -r -T docket-item-prefix       Up                   select-pane -U",
		"bind-key -T docket-item-prefix < display-message 'not in the docket view: this key acts on the view'",
		"bind-key    -T docket-item-prefix       [                    copy-mode",
		"bind-key -T docket-item-prefix d display-message 'not in the docket view: this key acts on the view'",
		"bind-key -T docket-item-prefix ( display-message 'not in the docket view: this key acts on the view'",
		"bind-key -T docket-item-prefix n display-message 'not in the docket view: this key acts on the view'",
		"bind-key -T docket-item-prefix 0 display-message 'not in the docket view: this key acts on the view'",
		"bind-key -T docket-item-prefix l display-message 'not in the docket view: this key acts on the view'",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got:\n%s", strings.Join(got, "\n"))
	}
}

func TestTheRightPaneGetsTheRootTablesMouseKeys(t *testing.T) {
	listing := `bind-key  -T root MouseDown1Pane            select-pane -t = \; send-keys -M
bind-key  -T root MouseDown1Status          switch-client -t =
bind-key  -T root MouseDrag1Pane            if-shell -F "#{||:#{pane_in_mode},#{mouse_any_flag}}" { send-keys -M } { copy-mode -M }
bind-key  -T root WheelUpPane               if-shell -F "#{||:#{alternate_on},#{pane_in_mode},#{mouse_any_flag}}" { send-keys -M } { copy-mode -e }
bind-key  -T root DoubleClick1Pane          select-pane -t = \; copy-mode -H
bind-key  -T root M-MouseDown3StatusLeft    display-menu -T "x" Detach d { detach-client } "New Window" w { new-window }
bind-key  -T root C-MouseDown1Pane          swap-pane -s @
bind-key  -T root M-h                       select-pane -L
bind-key  -T prefix MouseDown1Pane          select-pane`
	got := strings.Split(strings.TrimSpace(itemMouseBindings(listing)), "\n")
	want := []string{
		`bind-key  -T docket-item MouseDown1Pane            select-pane -t = \; send-keys -M`,
		`bind-key  -T docket-item MouseDrag1Pane            if-shell -F "#{||:#{pane_in_mode},#{mouse_any_flag}}" { send-keys -M } { copy-mode -M }`,
		`bind-key  -T docket-item WheelUpPane               if-shell -F "#{||:#{alternate_on},#{pane_in_mode},#{mouse_any_flag}}" { send-keys -M } { copy-mode -e }`,
		`bind-key  -T docket-item DoubleClick1Pane          select-pane -t = \; copy-mode -H`,
		"bind-key  -T docket-item C-MouseDown1Pane          swap-pane -s @",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got:\n%s", strings.Join(got, "\n"))
	}
}

func TestSetupGivesTheRightPaneItsOwnPrefix(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{}, clients: "/dev/ttys9\n"}
	v := newFakeView(f)
	if err := v.Setup(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"set-option -t =_docket-item: key-table docket-item",
		"set-option -t =_docket-item: prefix None",
		"set-option -t =_docket-item: prefix2 None",
		"list-keys -T prefix",
		"list-keys -T root",
		"unbind-key -q -a -T docket-item",
		"unbind-key -q -a -T docket-item-prefix",
		"source-file ",
	} {
		if f.ran(want) < 1 {
			t.Errorf("not run: %q in %v", want, f.calls)
		}
	}
}

func TestShiftBShowsARowForEveryBayWhereXClosesIt(t *testing.T) {
	items := tree()
	people := items["people"]
	people.Sites = []Site{{"bay", "loom/b1"}}
	items["people"] = people
	s := NewSidebar(items)
	before := names(s)
	if strings.Contains(before, "restart loom/b7") || strings.Contains(before, "people loom/b1") {
		t.Fatalf("bay rows before B: %s", before)
	}
	s.Key("B")
	after := names(s)
	for _, want := range []string{"people,people loom/b1,", "restart,restart loom/b7,", "sidebar,sidebar bay/b8,sidebar loom/b19"} {
		if !strings.Contains(after, want) {
			t.Errorf("after B, no %q in %s", want, after)
		}
	}

	toRow(s, "restart loom/b7")
	if a := s.Key("x"); a != InspectBay {
		t.Fatalf("x: %v", a)
	}
	s.AskBayClose(s.BayAsked(), FinishBay{Ref: "loom/b7"})
	if a := s.Key("y"); a != CloseBay || s.BayCloseRequest() != (BayClose{Item: "restart", Ref: "loom/b7"}) {
		t.Errorf("x y on a single bay's row: %v %+v", a, s.BayCloseRequest())
	}

	s.Key("B")
	if names(s) != before {
		t.Errorf("B again: %s, want %s", names(s), before)
	}
}

func TestSetupRenamesTheViewsSessionsFromTheirOldNames(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{"=docket-desk:desk": true, "=docket:view": true, "=_docket:view": true}, clients: "/dev/ttys9\n"}
	v := newFakeView(f)
	if err := v.Setup(); err != nil {
		t.Fatal(err)
	}
	if f.ran("rename-session -t =docket-desk _docket-desk") != 1 {
		t.Errorf("the old desk session was not renamed: %v", f.calls)
	}
	// A session that already has its new name is left as it is.
	if f.ran("rename-session -t =docket ") != 0 || f.ran("rename-session -t =docket-aux") != 0 {
		t.Errorf("renamed a session that needed no rename: %v", f.calls)
	}
}

func TestSetupStartsTheListAgainWhenItRenamesTheRightSidesSession(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{"=_docket-aux:record": true, "=_docket:view": true}, panes: 2, clients: "/dev/ttys9\n"}
	v := newFakeView(f)
	if err := v.Setup(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"rename-session -t =_docket-aux _docket-item ; rename-window -t =_docket-item:record status",
		"unbind-key -q -a -T docket-aux-prefix",
		"respawn-pane -k -t %1 bay docket sidebar",
	} {
		if f.ran(want) != 1 {
			t.Errorf("not run once: %q in %v", want, f.calls)
		}
	}
	if f.ran("unbind-key -q -a -T docket-aux") != 2 {
		t.Errorf("the old key tables were not cleared: %v", f.calls)
	}
	if f.ran("new-session") != 0 {
		t.Errorf("started a session: %v", f.calls)
	}
	if err := v.Setup(); err != nil {
		t.Fatal(err)
	}
	if f.ran("rename-window") != 1 || f.ran("respawn-pane") != 1 {
		t.Errorf("the second setup renamed or started something: %v", f.calls)
	}
}

func TestSetupLeavesAnOldSessionWhoseNewNameIsInUse(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{"=_docket-aux:record": true, "=_docket-item:other": true, "=_docket:view": true}, panes: 2, clients: "/dev/ttys9\n"}
	if err := newFakeView(f).Setup(); err != nil {
		t.Fatal(err)
	}
	if f.ran("rename-session") != 0 || f.ran("rename-window") != 0 || !f.exists["=_docket-item:status"] {
		t.Errorf("want nothing renamed and a status window in _docket-item: %v", f.calls)
	}
}

func TestSetupKeepsAStatusWindowOfTheOldSession(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{"=_docket-aux:record": true, "=_docket-aux:status": true, "=_docket:view": true}, panes: 2, clients: "/dev/ttys9\n"}
	if err := newFakeView(f).Setup(); err != nil {
		t.Fatal(err)
	}
	if f.ran("rename-session -t =_docket-aux _docket-item") != 1 || f.ran("rename-window") != 0 {
		t.Errorf("want only the session renamed: %v", f.calls)
	}
}

func TestShowStartsTheRightPanesSessionAgainWhenItWasKilled(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{"@7": true}, panes: 2, clients: "/dev/ttys9\n"}
	v := newFakeView(f)
	if _, err := v.Show(Row{Name: "restart", Bays: []string{"loom/b7"}}, false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"new-session -d -s _docket-item -n status",
		"set-option -w -t =_docket-item:status remain-on-exit on",
		"set-option -t =_docket-item: key-table docket-item",
		"switch-client -c /dev/ttys9 -t =_docket-item:@7",
	} {
		if f.ran(want) != 1 {
			t.Errorf("not run once: %q in %v", want, f.calls)
		}
	}
	// With the session running, Show starts nothing.
	if _, err := v.Show(Row{Name: "restart", Bays: []string{"loom/b7"}}, false); err != nil {
		t.Fatal(err)
	}
	if f.ran("new-session") != 1 {
		t.Errorf("started again: %v", f.calls)
	}
}

func TestACycleOfParentsDoesNotStopTheList(t *testing.T) {
	items := tree()
	a, b := ptr("loop-b"), ptr("loop-a")
	items["loop-a"] = Item{Name: "loop-a", Kind: "area", Status: "open", Level: "front", Parent: a}
	items["loop-b"] = Item{Name: "loop-b", Kind: "area", Status: "open", Level: "front", Parent: b}
	s := NewSidebar(items)
	if got := s.ancestors("loop-a"); strings.Join(got, ",") != "loop-b" {
		t.Errorf("ancestors = %v", got)
	}
	s.Key("u")
	s.Key("u")
}

func TestTheRightPanesClientNamesTheSocketWithoutAShellVariable(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{}, clients: "/dev/ttys9\n"}
	if err := newFakeView(f).Setup(); err != nil {
		t.Fatal(err)
	}
	if f.ran("split-window -h -d -t =_docket:view env -u TMUX tmux -S '/dev/ttys9' attach-session -t '=_docket-item'") != 1 {
		t.Errorf("calls: %v", f.calls)
	}
}

func TestSetupKeepsARightPaneStartedForTheOldSessionName(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{"=docket:view": true, "=docket-aux:record": true}, panes: 2, oldAux: true, clients: "/dev/ttys9\n"}
	if err := newFakeView(f).Setup(); err != nil {
		t.Fatal(err)
	}
	if f.ran("split-window") != 0 {
		t.Errorf("a pane was started: %v", f.calls)
	}
}

func selectsIn(calls []string) string {
	var selects []string
	for _, c := range calls {
		if strings.HasPrefix(c, "select-window") || (strings.HasPrefix(c, "set-option") && strings.Contains(c, "@bay-waiting")) {
			selects = append(selects, c)
		}
	}
	return strings.Join(selects, "|")
}

func TestShowKeepsTheWaitingMarkOfTheWindowItSelectsAgain(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{"@9": true, statusTarget: true}, panes: 2, clients: "/dev/ttys9\n",
		bell: map[string]bool{"=loom:@9": true}, waiting: map[string]string{"-w =loom:@3": "1", "-p =loom:@3": "1"}}
	v := newFakeView(f)
	if _, err := v.Show(Row{Name: "other", Bays: []string{"loom/b9"}}, false); err != nil {
		t.Fatal(err)
	}
	want := "set-option -wu -t =loom:@9 @bay-waiting|set-option -pu -t %91 @bay-waiting|set-option -pu -t %92 @bay-waiting|select-window -t =loom:@9|select-window -t =loom:@3|" +
		"set-option -w -t =loom:@3 @bay-waiting 1|set-option -p -t =loom:@3 @bay-waiting 1"
	if got := selectsIn(f.calls); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestShowClearsTheBellOfTheDocksCurrentWindow(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{"@3": true, "@9": true, statusTarget: true}, panes: 2, clients: "/dev/ttys9\n",
		bell: map[string]bool{"=loom:@3": true}}
	v := newFakeView(f)
	v.BayWindow = func(string) (string, bool) { return "@3", true }
	if _, err := v.Show(Row{Name: "current", Bays: []string{"loom/b3"}}, false); err != nil {
		t.Fatal(err)
	}
	want := "set-option -wu -t =loom:@3 @bay-waiting|set-option -pu -t %31 @bay-waiting|set-option -pu -t %32 @bay-waiting|select-window -t =loom:@9|select-window -t =loom:@3"
	if got := selectsIn(f.calls); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestShowRefusesAWindowThatIsNotInTheBaysDock(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{statusTarget: true}, panes: 2, clients: "/dev/ttys9\n"}
	v := newFakeView(f)
	// @7 exists, but as a window of the view's own session, not of loom.
	f.exists["=_docket:view"] = true
	v.BayWindow = func(string) (string, bool) { return "@view", true }
	note, err := v.Show(Row{Name: "restart", Bays: []string{"loom/b7"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if note != "loom/b7 has no window; showing the status page" || f.ran("link-window") != 0 {
		t.Errorf("note %q, calls %v", note, f.calls)
	}
}

func TestShowStartsTheStatusWindowAgainInARunningSession(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{"@7": true, "=_docket-item:@7": true}, panes: 2, clients: "/dev/ttys9\n"}
	v := newFakeView(f)
	if _, err := v.Show(Row{Name: "restart", Bays: []string{"loom/b7"}}, false); err != nil {
		t.Fatal(err)
	}
	if f.ran("new-window -d -t =_docket-item: -n status") != 1 || f.ran("new-session") != 0 {
		t.Errorf("calls: %v", f.calls)
	}
}

func TestTheTopOfTheTreeFollowsTheRootOrder(t *testing.T) {
	items := map[string]Item{
		"first":  {Name: "first", Title: "First", Kind: "goal", Status: "open", Level: "front", Created: "2026-01-01"},
		"second": {Name: "second", Title: "Second", Kind: "goal", Status: "open", Level: "front", Created: "2026-01-02"},
		"third":  {Name: "third", Title: "Third", Kind: "goal", Status: "open", Level: "front", Created: "2026-01-03"},
	}
	s := NewSidebar(items)
	if got := names(s); strings.Index(got, "first") > strings.Index(got, "third") {
		t.Fatalf("without a root order the rows follow creation: %s", got)
	}
	s.SetRootOrder([]string{"third", "first"})
	got := names(s)
	if !(strings.Index(got, "third") < strings.Index(got, "first") && strings.Index(got, "first") < strings.Index(got, "second")) {
		t.Errorf("rows = %s, want third, first, then second", got)
	}
}

func TestLoadRootOrderReadsRootJSON(t *testing.T) {
	dir := t.TempDir()
	if order, err := LoadRootOrder(dir); err != nil || order != nil {
		t.Fatalf("missing file: %v %v", order, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "root.json"), []byte(`{"order": ["b", "a"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if order, err := LoadRootOrder(dir); err != nil || strings.Join(order, ",") != "b,a" {
		t.Errorf("order = %v %v", order, err)
	}
}

func TestRenderedLinesFitTheWidth(t *testing.T) {
	s := NewSidebar(tree())
	lines, _ := s.RenderLines(30, 10)
	if len(lines) != 10 {
		t.Fatalf("got %d lines, want 10", len(lines))
	}
	for _, line := range lines {
		if w := TextWidth(line.String()); w > 30 {
			t.Errorf("line %q is %d columns", line.String(), w)
		}
	}
}

func TestLongFindTextShowsItsEnd(t *testing.T) {
	s := NewSidebar(tree())
	s.Key("F")
	for _, r := range strings.Repeat("abcdefghij", 5) + "XYZ" {
		s.Key(string(r))
	}
	lines, _ := s.Render(30, 10)
	bar := lines[len(lines)-1]
	if TextWidth(bar) > 30 || !strings.HasSuffix(bar, "XYZ_") || !strings.Contains(bar, "…") {
		t.Errorf("find bar %q (%d columns) should end with the typed end", bar, TextWidth(bar))
	}
}

// hotNames lists the names of the rows of the hotlist.
func hotNames(s *Sidebar) string {
	var out []string
	for _, r := range s.Rows() {
		if r.HotRow {
			out = append(out, r.Name)
		}
	}
	return strings.Join(out, ",")
}

func TestStarAddsTheRowToTheHotlistAndTakesItOff(t *testing.T) {
	s := NewSidebar(tree())
	// Rows: the desk, people, restart, tooling, sidebar and its bays.
	toRow(s, "restart")
	if a := s.Key("*"); a != HotlistChanged || s.Current().Name != "restart" || s.Current().HotRow {
		t.Fatalf("*: %v on %+v", a, s.Current())
	}
	s.Key("j") // tooling
	s.Key("*")
	if got := names(s); got != DeskRow+","+hotHeadName+",restart,tooling,people,restart,tooling,sidebar,sidebar bay/b8,sidebar loom/b19" {
		t.Fatalf("rows = %q", got)
	}
	if s.Current().Name != "tooling" || s.Current().HotRow {
		t.Errorf("the cursor left its row: %+v", s.Current())
	}
	lines, _ := s.RenderLines(30, 14)
	if got := lines[1].String(); got != "⌄ hotlist" {
		t.Errorf("the hotlist's own row = %q", got)
	}
	if got := lines[2].String(); !strings.HasPrefix(got, "1 ") {
		t.Errorf("hotlist row 1 = %q", got)
	}
	if got := lines[6].String(); !strings.HasSuffix(got, "*2") {
		t.Errorf("the area row of tooling = %q", got)
	}
	// * on the row in the hotlist takes it off; the cursor goes to the
	// row that takes its place.
	s.Key("1")
	if s.Current().Name != "restart" || !s.Current().HotRow {
		t.Fatalf("1: on %+v", s.Current())
	}
	if a := s.Key("*"); a != HotlistChanged || hotNames(s) != "tooling" || s.Current().Name != "tooling" || !s.Current().HotRow {
		t.Fatalf("* on row 1: %v, hotlist %s, on %+v", a, hotNames(s), s.Current())
	}
	// The last row's removal leaves the cursor on the desk.
	s.Key("*")
	if hotNames(s) != "" || !s.Current().Desk {
		t.Errorf("after the last: hotlist %q, on %+v", hotNames(s), s.Current())
	}
	if len(s.Hotlist()) != 0 {
		t.Errorf("hotlist = %v", s.Hotlist())
	}
}

func TestTheCursorGoesToTheRowAboveWhenTheLastHotlistRowIsTakenOff(t *testing.T) {
	s := NewSidebar(tree())
	for _, name := range []string{"people", "tooling"} {
		s.SetHotlist(append(s.Hotlist(), name))
	}
	s.Key("2")
	if !s.Current().HotRow || s.Current().Name != "tooling" {
		t.Fatalf("on %+v", s.Current())
	}
	s.Key("*")
	if s.Current().Name != "people" || !s.Current().HotRow {
		t.Errorf("on %+v", s.Current())
	}
}

func TestADigitGoesToThatHotlistRowFromEitherSide(t *testing.T) {
	s := NewSidebar(tree())
	s.SetHotlist([]string{"tooling", "restart"})
	if a := s.Key("2"); a != Show || s.Current().Name != "restart" || !s.Current().HotRow {
		t.Fatalf("2: %v on %+v", a, s.Current())
	}
	if a := s.Key("3"); a != None || s.Notice() == "" || s.Current().Name != "restart" {
		t.Errorf("3: %v %q on %s", a, s.Notice(), s.Current().Name)
	}
	// Option-1 while a filter is typed: F12, 1.
	s.Key("F")
	s.Key("f12")
	if a := s.Key("1"); a != Show || s.Current().Name != "tooling" || !s.Current().HotRow {
		t.Errorf("Option-1: %v on %+v", a, s.Current())
	}
	// The hotlist shows the row whatever the filter shows.
	for _, key := range []string{"s", "i"} {
		s.Key(key)
	}
	if got := hotNames(s); got != "tooling,restart" {
		t.Errorf("hotlist under a filter = %s", got)
	}
}

func TestADigitAfterMIsRefusedAndAfterAQuoteGoesToThatHotlistRow(t *testing.T) {
	s := NewSidebar(tree())
	s.SetHotlist([]string{"restart", "tooling"})
	toRow(s, "restart") // in its area
	for _, key := range []string{"1", "2"} {
		s.Key("m")
		if a := s.Key(key); a != None || s.Notice() == "" || hotNames(s) != "restart,tooling" || len(s.Marks()) != 0 {
			t.Errorf("m %s: %v %q, hotlist %s, marks %v", key, a, s.Notice(), hotNames(s), s.Marks())
		}
	}
	s.Key("1") // restart, in the hotlist
	s.Key("m")
	if a := s.Key("1"); a != None || hotNames(s) != "restart,tooling" {
		t.Errorf("m 1 on hotlist row 1: %v, hotlist %s", a, hotNames(s))
	}
	// Option-M 2 from the right side: F12, m, 2.
	s.Key("f12")
	s.Key("m")
	if a := s.Key("2"); a != None || hotNames(s) != "restart,tooling" {
		t.Errorf("Option-M 2: %v, hotlist %s", a, hotNames(s))
	}
	s.Key("g")
	s.Key("'")
	if a := s.Key("2"); a != Show || s.Current().Name != "tooling" || !s.Current().HotRow {
		t.Fatalf("' 2: %v on %+v", a, s.Current())
	}
	s.Key("'")
	if a := s.Key("'"); a != Show || !s.Current().Desk {
		t.Errorf("'' after ' 2: %v on %+v", a, s.Current())
	}
	s.Key("'")
	if a := s.Key("3"); a != None || s.Notice() == "" {
		t.Errorf("' 3: %v %q", a, s.Notice())
	}
}

func TestBracketsMoveAHotlistRowAndTheCursorFollowsIt(t *testing.T) {
	s := NewSidebar(tree())
	s.SetHotlist([]string{"restart", "tooling", "people"})
	s.Key("1")
	if a := s.Key("["); a != None || s.Notice() == "" {
		t.Errorf("[ on the first row: %v %q", a, s.Notice())
	}
	if a := s.Key("]"); a != HotlistChanged || hotNames(s) != "tooling,restart,people" || s.Current().Name != "restart" || !s.Current().HotRow {
		t.Errorf("]: %v %s on %+v", a, hotNames(s), s.Current())
	}
	if got := s.Current().Hot; got != 2 {
		t.Errorf("number = %d", got)
	}
}

func TestBracketsOutsideTheHotlistMoveAnItemAmongItsShownSiblings(t *testing.T) {
	s := NewSidebar(tree())
	s.Key("a") // show the back level
	// Rows: the desk, people, restart, images, tooling, sidebar and its bays.
	s.Key("j") // people
	if a := s.Key("["); a != None || s.Notice() == "" {
		t.Errorf("[ on the first top row: %v %q", a, s.Notice())
	}
	if a := s.Key("]"); a != MoveSibling {
		t.Fatalf("]: %v", a)
	}
	if item, flag, sibling := s.SiblingRequest(); item != "people" || flag != "--after" || sibling != "tooling" {
		t.Errorf("request = %s %s %s", item, flag, sibling)
	}
	s.Key("j") // restart
	if a := s.Key("]"); a != MoveSibling {
		t.Fatalf("] on restart: %v", a)
	}
	if item, flag, sibling := s.SiblingRequest(); item != "restart" || flag != "--after" || sibling != "images" {
		t.Errorf("request = %s %s %s", item, flag, sibling)
	}
	// A move does not leave the parent.
	if a := s.Key("["); a != None {
		t.Errorf("[ on the first of its parent: %v", a)
	}
	s.Key("G") // the last bay row
	if a := s.Key("["); a != None || s.Notice() == "" {
		t.Errorf("[ on a bay's row: %v %q", a, s.Notice())
	}
	s.Key("g")
	if a := s.Key("]"); a != None || s.Notice() == "" {
		t.Errorf("] on the desk: %v %q", a, s.Notice())
	}
}

func TestAHotlistRowOfAClosedItemIsForgotten(t *testing.T) {
	items := tree()
	s := NewSidebar(items)
	s.SetHotlist([]string{"restart", "sidebar loom/b19"})
	if got := hotNames(s); got != "restart,sidebar loom/b19" {
		t.Fatalf("hotlist = %s", got)
	}
	closed := items["restart"]
	closed.Status = "closed"
	items["restart"] = closed
	s.SetItems(items)
	if !s.ForgetHotlist() || hotNames(s) != "sidebar loom/b19" {
		t.Errorf("hotlist = %s", hotNames(s))
	}
}

func TestTheHotlistHoldsNineRows(t *testing.T) {
	items := map[string]Item{}
	var order []string
	for k := 0; k < 10; k++ {
		name := fmt.Sprintf("g%d", k)
		items[name] = Item{Name: name, Title: name, Kind: "goal", Status: "open", Level: "front"}
		order = append(order, name)
	}
	s := NewSidebar(items)
	s.SetRootOrder(order)
	for _, name := range order {
		s.cursor = s.rowNamed(name)
		s.Key("*")
	}
	if got := len(s.Hotlist()); got != MaxHot || s.Notice() == "" {
		t.Errorf("hotlist has %d rows, notice %q", got, s.Notice())
	}
}

func TestOGoesBetweenAHotlistRowAndItsRowInItsArea(t *testing.T) {
	s := NewSidebar(tree())
	s.SetHotlist([]string{"images", "people"})
	// images is at the back level, which is not shown; people is folded.
	s.Key("j") // people, in its area
	s.Key(" ")
	if a := s.Key("1"); a != Show || s.Current().Name != "images" {
		t.Fatalf("1: %v on %+v", a, s.Current())
	}
	if a := s.Key("o"); a != Show || s.Current().Name != "images" || s.Current().HotRow {
		t.Fatalf("o on hotlist row 1: %v on %+v", a, s.Current())
	}
	s.Key("'")
	if a := s.Key("'"); a != Show || s.Current().Name != "images" || !s.Current().HotRow {
		t.Errorf("'' after o: %v on %+v", a, s.Current())
	}
	// o on an area in the hotlist unfolds the area.
	s.Key("2")
	s.Key("o")
	if cur := s.Current(); cur.Name != "people" || cur.HotRow || cur.Folded {
		t.Fatalf("o on hotlist row 2: on %+v", cur)
	}
	if next := s.Rows()[s.cursor+1]; next.Name != "restart" {
		t.Errorf("below the area: %s", next.Name)
	}
	// From the area's row, o goes to the hotlist row.
	if a := s.Key("o"); a != Show || s.Current().Name != "people" || !s.Current().HotRow {
		t.Errorf("o on people in its area: %v on %+v", a, s.Current())
	}
	s.Key("G")
	if a := s.Key("o"); a != None || s.Notice() == "" {
		t.Errorf("o on a row not in the hotlist: %v %q", a, s.Notice())
	}
}

func TestTheOtherCopyOfAHotlistRowIsMarked(t *testing.T) {
	s := NewSidebar(tree())
	s.SetHotlist([]string{"images", "people", "sidebar loom/b19"})
	marked := func() string {
		lines, _ := s.RenderLines(40, 20)
		var out []string
		for k, line := range lines {
			if line.Twin {
				out = append(out, strings.ReplaceAll(rowKey(s.Rows()[k]), hotPrefix, "*"))
			}
		}
		return strings.Join(out, ",")
	}
	at := func(key string) {
		if s.cursor = s.rowKeyed(key); s.cursor < 0 {
			t.Fatalf("no row %q", key)
		}
	}
	for _, c := range []struct{ cursor, want string }{
		{DeskRow, ""},
		{hotPrefix + "images", ""}, // at the back level, which is not shown
		{hotPrefix + "people", "people"},
		{"people", "*people"},
		{"restart", ""},
		{hotPrefix + "sidebar loom/b19", "sidebar loom/b19"},
		{"sidebar loom/b19", "*sidebar loom/b19"},
		{"sidebar", ""},
	} {
		at(c.cursor)
		if got := marked(); got != c.want {
			t.Errorf("cursor on %q: marked %q, want %q", c.cursor, got, c.want)
		}
	}
	// A row in a folded area is not marked, and drawing does not unfold it.
	at("tooling")
	s.Key(" ")
	at(hotPrefix + "sidebar loom/b19")
	if got := marked(); got != "" || s.rowNamed("sidebar") >= 0 {
		t.Errorf("in a folded area: marked %q, rows %s", got, names(s))
	}
	// The marked row is the one o goes to.
	s.Key("o")
	if got := marked(); got != "*sidebar loom/b19" {
		t.Errorf("after o: marked %q on %s", got, s.Current().Name)
	}
}

func TestAStartedListReturnsToTheRowTheRightSideShows(t *testing.T) {
	s := NewSidebar(tree())
	if s.ShownKey() != "" {
		t.Fatalf("a key before any row is shown: %q", s.ShownKey())
	}
	s.SetHotlist([]string{"tooling"})
	s.Key("j")
	if a := keyShown(s, "j"); a != Show {
		t.Fatalf("j: %v", a)
	}
	want, shown := s.Current().Name, s.Shown().Name
	key := s.ShownKey()

	again := NewSidebar(tree())
	again.SetHotlist([]string{"tooling"})
	if !again.ReturnTo(key) || again.Current().Name != want || again.Shown().Name != shown {
		t.Errorf("returned to %q showing %q, want %q showing %q", again.Current().Name, again.Shown().Name, want, shown)
	}

	// The hotlist's row and the row in its area are told apart.
	keyShown(s, "1")
	hot := s.ShownKey()
	again = NewSidebar(tree())
	again.SetHotlist([]string{"tooling"})
	if !again.ReturnTo(hot) || !again.Current().HotRow {
		t.Errorf("hotlist row: on %+v", again.Current())
	}

	// A row no longer listed leaves the cursor where it starts.
	if again := NewSidebar(tree()); again.ReturnTo("gone-item") || again.cursor != 0 {
		t.Errorf("returned to a row that is not listed")
	}
}

func TestTheHotlistDoesNotGiveAnAreaAHiddenFirstItem(t *testing.T) {
	items := tree()
	items["quiet"] = Item{Name: "quiet", Title: "Quiet", Kind: "area", Status: "open", Level: "front"}
	// At the front level the area lists only an empty area beneath it.
	items["empty"] = Item{Name: "empty", Title: "Empty", Kind: "area", Status: "open", Level: "front", Parent: ptr("quiet")}
	items["later"] = Item{Name: "later", Title: "Later", Kind: "goal", Status: "open", Level: "back", Parent: ptr("quiet")}
	s := NewSidebar(items)
	s.SetHotlist([]string{"tooling"})
	k := s.rowNamed("quiet")
	if k < 0 {
		t.Fatalf("the area is not listed: %s", names(s))
	}
	s.cursor = k
	if got := s.Shown().Name; got == "later" {
		t.Errorf("the area shows %q, an item at a level not shown", got)
	}
}

func TestAnAreaDrawsItsTokenFoldedOrNot(t *testing.T) {
	s := NewSidebar(tree())
	draw := func() string {
		for _, r := range s.Rows() {
			if r.Name == "people" {
				return Line{Spans: rowSpans(r)}.String()
			}
		}
		t.Fatal("no people row")
		return ""
	}
	if text := draw(); text != "⌄ people ▶1!" {
		t.Errorf("unfolded: %q", text)
	}
	s.Key("j")
	s.Key(" ")
	if text := draw(); text != "› people (1) ▶1!" {
		t.Errorf("folded: %q", text)
	}
}

// press presses a key and returns the name of the row the cursor is on,
// the action and the notice.
func press(s *Sidebar, key string) (string, Action, string) {
	a := s.Key(key)
	return s.Current().Name, a, s.Notice()
}

func TestNAndPStepBetweenSiblingsAndStayPutAtTheEnds(t *testing.T) {
	s := NewSidebar(tree())
	// Rows: the desk, people, restart, tooling, sidebar, and sidebar's two
	// bays. images is not at the front level.
	for _, c := range []struct {
		key, row string
		action   Action
		notice   string
	}{
		{"n", DeskRow, None, "the desk has no siblings"},
		{"j", "people", Show, ""},
		{"n", "tooling", Show, ""},
		{"n", "tooling", None, "last at the top level"},
		{"f10", "people", Show, ""}, // tmux sends f10 for Option-P
		{"p", "people", None, "first at the top level"},
		{"j", "restart", Show, ""},
		{"n", "restart", None, "last under people"},
		{"p", "restart", None, "first under people"},
		{"G", "sidebar loom/b19", Show, ""},
		{"n", "sidebar loom/b19", None, "last under sidebar"},
		{"f10", "sidebar bay/b8", Show, ""},
		{"p", "sidebar bay/b8", None, "first under sidebar"},
		{"k", "sidebar", Show, ""},
		{"n", "sidebar", None, "last under tooling"},
	} {
		if row, a, notice := press(s, c.key); row != c.row || a != c.action || notice != c.notice {
			t.Errorf("%s: on %s (%v), notice %q; want %s (%v), %q", c.key, row, a, notice, c.row, c.action, c.notice)
		}
	}
}

func TestSiblingStepsPassOverFoldedAndUnfoldedRowsAlike(t *testing.T) {
	s := NewSidebar(tree())
	s.Key("j") // people, with restart under it
	if row, a, _ := press(s, "n"); row != "tooling" || a != Show {
		t.Errorf("n over an unfolded area: on %s (%v)", row, a)
	}
	s.Key("p")
	s.Key(" ")
	if row, a, _ := press(s, "n"); row != "tooling" || a != Show {
		t.Errorf("n over a folded area: on %s (%v)", row, a)
	}
	// An item's own row is a sibling of the items beside it; its bay rows
	// are passed over.
	items := tree()
	more := items["tooling"]
	more.Order = []string{"sidebar", "extra"}
	items["tooling"] = more
	items["extra"] = Item{Name: "extra", Title: "Extra", Kind: "goal", Parent: ptr("tooling"), Status: "open", Level: "front"}
	s = NewSidebar(items)
	s.Key("G") // extra
	for range 3 {
		s.Key("k")
	}
	if s.Current().Name != "sidebar" {
		t.Fatalf("on %s", s.Current().Name)
	}
	if row, _, _ := press(s, "n"); row != "extra" {
		t.Errorf("n from an item that lists bays: on %s", row)
	}
}

// searchTree is tree with one more item at the back level, and an area
// folded so that its items are out of sight.
func TestSearchMovesToMatchesAndNAndPFollowThem(t *testing.T) {
	items := tree()
	items["sidebar-two"] = Item{Name: "sidebar-two", Title: "Second sidebar", Kind: "goal", Parent: ptr("people"),
		Status: "open", Level: "front"}
	people := items["people"]
	people.Order = []string{"restart", "sidebar-two", "images"}
	items["people"] = people
	s := NewSidebar(items)
	// Rows: the desk, people, restart, sidebar-two, tooling, sidebar and its bays.
	s.Key("j") // people
	s.Key(" ") // fold people: its items are not in the list
	if got := names(s); strings.Contains(got, "sidebar-two") {
		t.Fatalf("rows = %s", got)
	}
	for _, key := range []string{"/", "s", "i", "d"} {
		if a := s.Key(key); a != None {
			t.Errorf("%s: %v", key, a)
		}
	}
	// Typing moves the cursor to the first match, unfolding what hides it,
	// and asks for nothing to be shown.
	if s.Current().Name != "sidebar-two" || s.Rows()[1].Folded {
		t.Errorf("typing: on %s, people folded %v", s.Current().Name, s.Rows()[1].Folded)
	}
	// Esc puts the cursor and the fold back.
	s.Key("esc")
	if s.Current().Name != "people" || !s.Rows()[1].Folded {
		t.Errorf("esc: on %s, people folded %v", s.Current().Name, s.Rows()[1].Folded)
	}
	for _, key := range []string{"/", "s", "i", "d"} {
		s.Key(key)
	}
	if a := s.Key("enter"); a != Show || s.Current().Name != "sidebar-two" {
		t.Errorf("enter: %v on %s", a, s.Current().Name)
	}
	if bar := lastButOne(s); !strings.Contains(bar, "/sid 1 of 2") {
		t.Errorf("bar = %q", bar)
	}
	// n goes to the next match; the item and its bay rows are one match.
	if row, a, _ := press(s, "n"); row != "sidebar" || a != Show {
		t.Errorf("n: on %s (%v)", row, a)
	}
	if bar := lastButOne(s); !strings.Contains(bar, "/sid 2 of 2") {
		t.Errorf("bar = %q", bar)
	}
	// Past the last match it wraps, and says so.
	if row, a, notice := press(s, "n"); row != "sidebar-two" || a != Show || notice != "search wrapped to the top" {
		t.Errorf("n at the end: on %s (%v) %q", row, a, notice)
	}
	if row, _, notice := press(s, "p"); row != "sidebar" || notice != "search wrapped to the bottom" {
		t.Errorf("p at the start: on %s, %q", row, notice)
	}
	// From a bay row, p goes to the match before the item, not to the item.
	s.Key("j")
	if row, _, _ := press(s, "p"); row != "sidebar-two" {
		t.Errorf("p from a bay row: on %s", row)
	}
	// Esc clears the search, and n steps between siblings again.
	s.Key("esc")
	if bar := lastButOne(s); strings.Contains(bar, "/sid") {
		t.Errorf("bar after esc = %q", bar)
	}
	if s.Notice() != "search cleared" {
		t.Errorf("notice = %q", s.Notice())
	}
}

func lastButOne(s *Sidebar) string {
	lines, _ := s.RenderLines(80, 16)
	return lines[len(lines)-1].String()
}

func TestSearchWithNoMatchLeavesTheCursorAndTheEarlierSearch(t *testing.T) {
	s := NewSidebar(tree())
	s.Key("j")
	for _, key := range []string{"/", "z", "z"} {
		s.Key(key)
	}
	if a := s.Key("enter"); a != None || s.Current().Name != "people" || s.Notice() != "no match for zz" {
		t.Errorf("enter: %v on %s, notice %q", a, s.Current().Name, s.Notice())
	}
	if bar := lastButOne(s); strings.Contains(bar, "/zz") {
		t.Errorf("bar = %q", bar)
	}
}

func TestSearchCountsMatchesInLevelsNotShown(t *testing.T) {
	s := NewSidebar(tree())
	// "es" is in restart, at the front, and in images, at the back.
	for _, key := range []string{"/", "e", "s", "enter"} {
		s.Key(key)
	}
	if s.Current().Name != "restart" {
		t.Fatalf("on %s", s.Current().Name)
	}
	if bar := lastButOne(s); !strings.Contains(bar, "/es 1 of 1, 1 more in other levels") {
		t.Errorf("bar = %q", bar)
	}
}

func TestSearchMatchesNamesTitlesAndBaysWithARow(t *testing.T) {
	s := NewSidebar(tree())
	// restart's one bay, loom/b7, has no row of its own.
	for _, query := range []string{"b7", "nothing"} {
		for _, key := range append(append([]string{"/"}, strings.Split(query, "")...), "enter") {
			s.Key(key)
		}
		if s.Notice() != "no match for "+query {
			t.Errorf("%s: notice %q on %s", query, s.Notice(), s.Current().Name)
		}
	}
	// A bay that has its own row is shown, so it matches, and the cursor
	// goes to that row.
	for _, key := range []string{"/", "b", "1", "9", "enter"} {
		s.Key(key)
	}
	if s.Current().Name != "sidebar loom/b19" {
		t.Errorf("b19: on %s", s.Current().Name)
	}
	// An item and its bay rows are one match, at the first row that
	// matches: "b" is in sidebar and in both its bays.
	s.Key("g")
	for _, key := range []string{"/", "s", "i", "d", "e", "b", "enter"} {
		s.Key(key)
	}
	if bar := lastButOne(s); !strings.Contains(bar, "/sideb 1 of 1") {
		t.Errorf("bar = %q", bar)
	}
}

func TestSearchHighlightsEveryMatchItCounts(t *testing.T) {
	s := NewSidebar(tree())
	s.Key("a") // front and back: images is listed too
	for _, key := range []string{"/", "e", "enter"} {
		s.Key(key)
	}
	lines, _ := s.RenderLines(60, 16)
	highlighted := map[string]bool{}
	for k, line := range lines {
		if k >= len(s.Rows()) {
			break
		}
		for _, span := range line.Spans {
			if span.Style == "match" {
				highlighted[s.Rows()[k].Name] = true
			}
		}
	}
	for _, r := range s.Rows() {
		if rowMatches(r, "e") != highlighted[r.Name] {
			t.Errorf("%s: matches %v, highlighted %v", r.Name, rowMatches(r, "e"), highlighted[r.Name])
		}
	}
}

func TestSearchHighlightsTheTextItFinds(t *testing.T) {
	s := NewSidebar(tree())
	for _, key := range []string{"/", "i", "d", "e", "enter"} {
		s.Key(key)
	}
	lines, _ := s.RenderLines(40, 12)
	found := false
	for _, line := range lines {
		for _, span := range line.Spans {
			if span.Style == "match" {
				found = found || strings.EqualFold(span.Text, "ide")
			}
		}
	}
	if !found {
		t.Errorf("no span highlights ide in %v", lines)
	}
}

func TestSearchFindsTitlesAndNamesOfItemsAndAreas(t *testing.T) {
	items := tree()
	area := items["people"]
	area.Title = "Humans in Loom"
	items["people"] = area
	for query, want := range map[string]string{"survives": "restart", "HUMANS": "people", "people": "people"} {
		s := NewSidebar(items)
		for _, key := range append(append([]string{"/"}, strings.Split(query, "")...), "enter") {
			s.Key(key)
		}
		if s.Current().Name != want {
			t.Errorf("%s: on %s, want %s", query, s.Current().Name, want)
		}
		lines, _ := s.RenderLines(60, 12)
		found := false
		for _, line := range lines {
			for _, span := range line.Spans {
				found = found || (span.Style == "match" && strings.EqualFold(span.Text, query))
			}
		}
		if !found {
			t.Errorf("%s: no span is highlighted", query)
		}
	}
}

func TestTheTitleLineShowsTheTitleOfTheRowUnderTheCursor(t *testing.T) {
	s := NewSidebar(tree())
	title := func(width, height int) string {
		lines, _ := s.RenderLines(width, height)
		if len(lines) != height || !lines[height-1].Bar || !lines[height-2].Bar {
			t.Fatalf("%d lines, want %d with two bars last", len(lines), height)
		}
		return lines[height-2].String()
	}
	if got := title(60, 12); got != "" {
		t.Errorf("on the desk: %q", got)
	}
	for _, want := range []string{"People", "List survives a restart", "Tooling", "The sidebar", "The sidebar"} {
		s.Key("j")
		if got := title(60, 12); got != want {
			t.Errorf("on %s: %q, want %q", s.Current().Name, got, want)
		}
	}
	s.Key("k")
	if got := title(10, 12); TextWidth(got) > 10 || got == "" {
		t.Errorf("in ten columns: %q", got)
	}
	// Only the last line has the mark that collapses the list.
	if a := s.Click(10, 0); a != None {
		t.Errorf("click on the title line: %v", a)
	}
	if a := s.Click(11, 0); a != Collapse {
		t.Errorf("click on the foot: %v", a)
	}
	// Two lines have room for a row and the foot only.
	lines, _ := s.RenderLines(30, 2)
	if len(lines) != 2 || lines[0].Bar || !lines[1].Bar {
		t.Errorf("two lines: %v", lines)
	}
	if a := s.Click(1, 0); a != Collapse {
		t.Errorf("click on the foot of two lines: %v", a)
	}
}

// toRow moves the cursor down to the row in its area with the given name.
func toRow(s *Sidebar, name string) {
	for k := 0; k < len(s.Rows()) && (s.Current().Name != name || s.Current().HotRow); k++ {
		keyShown(s, "j")
	}
}

// keyShown gives the list a key and, as the list's caller does, tells it
// that the right side shows the row when the key asks for it to be shown.
func keyShown(s *Sidebar, key string) Action {
	a := s.Key(key)
	if a == Show || a == ShowAndFocus {
		s.Showed()
	}
	return a
}

func TestNAndPKeepTheHotlistApartFromTheTree(t *testing.T) {
	s := NewSidebar(tree())
	s.SetHotlist([]string{"restart", "tooling"})
	// Rows: the desk, the hotlist's own row, its restart and tooling, then
	// the tree.
	s.Key("j")
	s.Key("j")
	for _, c := range []struct {
		key, row string
		hot      bool
		notice   string
	}{
		{"n", "tooling", true, ""},
		{"n", "tooling", true, "last in the hotlist"},
		{"p", "restart", true, ""},
		{"p", "restart", true, "first in the hotlist"},
		{"j", "tooling", true, ""},
		{"j", "people", false, ""},
		{"p", hotHeadName, false, ""},
		{"p", hotHeadName, false, "first at the top level"},
		{"n", "people", false, ""},
	} {
		if row, _, notice := press(s, c.key); row != c.row || s.Current().HotRow != c.hot || notice != c.notice {
			t.Errorf("%s: on %s (hotlist %v), %q; want %s (hotlist %v), %q", c.key, row, s.Current().HotRow, notice, c.row, c.hot, c.notice)
		}
	}
	// A search from a row of the hotlist goes to the rows in their areas.
	s.Key("g")
	s.Key("j") // restart, in the hotlist
	for _, key := range []string{"/", "s", "i", "d", "enter"} {
		s.Key(key)
	}
	if cur := s.Current(); cur.Name != "sidebar" || cur.HotRow {
		t.Errorf("search from the hotlist: on %+v", cur)
	}
}

func TestTheRootItemOrdersTheTopOfTheTreeAndIsNotARow(t *testing.T) {
	items := tree()
	items[RootItem] = Item{Name: RootItem, Title: "The whole tree", Kind: "area", Status: "open",
		Level: "front", Order: []string{"tooling", "people"}, Questions: []Question{{}, {BlocksAll: true}}}
	s := NewSidebar(items)
	// root.json's order is ignored once the root item exists.
	s.SetRootOrder([]string{"people", "tooling"})
	if got := names(s); got != DeskRow+",tooling,sidebar,sidebar bay/b8,sidebar loom/b19,people,restart" {
		t.Errorf("rows = %s", got)
	}
	desk := s.Rows()[0]
	// The root's own questions make it one of the three that need the
	// person, with restart and sidebar.
	if !desk.Desk || desk.Tally.Need != 3 || !desk.Tally.Blocking {
		t.Errorf("desk row = %+v, want three items that need the person, one with all work stopped", desk)
	}
	if got := (Line{Spans: rowSpans(desk)}).String(); got != "◆ the desk ▶3! ?2" {
		t.Errorf("desk row drawn as %q", got)
	}
}

func TestRMovesToTheNextWaitingRowAndWrapsPastTheEnd(t *testing.T) {
	items := tree()
	for _, name := range []string{"restart", "sidebar"} {
		item := items[name]
		item.Questions = nil
		items[name] = item
	}
	s := NewSidebar(items)
	if a := s.Key("r"); a != None || s.Notice() == "" {
		t.Errorf("r with nothing waiting: %v %q", a, s.Notice())
	}
	// A bay that waits is the place to go, not the row of its item.
	s.SetWaiting(map[string]bool{"loom/b19": true})
	if a := s.Key("r"); a != Show || s.Current().Name != "sidebar loom/b19" {
		t.Errorf("r: %v on %q", a, s.Current().Name)
	}
	s.Key("G")
	if a := s.Key("r"); a != Show || s.Current().Name != "sidebar loom/b19" {
		t.Errorf("r from the last row: %v on %q", a, s.Current().Name)
	}
	// An item that needs the person for another reason is a stop too: a
	// question, or a bay whose session says it waits for a judgement.
	s.SetStates(map[string]string{"loom/b7": "judging"})
	if a := s.Key("r"); a != Show || s.Current().Name != "restart" {
		t.Errorf("r to an item whose bay waits for a judgement: %v on %q", a, s.Current().Name)
	}
}

func TestKeysQuoteAPaneTargetInsideACommandString(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{}}
	var binds [][]string
	v := newFakeView(f)
	v.Tmux = func(args ...string) (string, error) {
		if args[0] == "bind-key" {
			binds = append(binds, args)
		}
		return f.run(args...)
	}
	if err := v.Setup(); err != nil {
		t.Fatal(err)
	}
	for _, b := range binds {
		for _, arg := range b {
			// An argument with a space is a command string that tmux
			// parses again when the key is pressed.
			if !strings.Contains(arg, " ") {
				continue
			}
			for _, side := range []string{".{left}", ".{right}"} {
				for rest := arg; strings.Contains(rest, side); {
					at := strings.Index(rest, side) + len(side)
					if at >= len(rest) || rest[at] != '\'' {
						t.Errorf("%s: unquoted %s in %q", b[3], side, arg)
						break
					}
					rest = rest[at:]
				}
			}
		}
	}
}

// renamed returns items with the item old renamed to now, as docket rename
// leaves them: the item keeps its old name as an alias, and its children
// and its parent's order name it by the new name.
func renamed(items map[string]Item, old, now string) map[string]Item {
	out := map[string]Item{}
	for name, item := range items {
		if item.Parent != nil && *item.Parent == old {
			item.Parent = ptr(now)
		}
		item.Order = slices.Clone(item.Order)
		for k, n := range item.Order {
			if n == old {
				item.Order[k] = now
			}
		}
		if name == old {
			name, item.Name, item.Aliases = now, now, append(slices.Clone(item.Aliases), old)
		}
		out[name] = item
	}
	return out
}

func TestTheListFollowsARenamedItem(t *testing.T) {
	s := NewSidebar(tree())
	s.SetMarks(map[string]string{"r": "restart", "b": "restart loom/b7", "s": "sidebar"})
	s.SetHotlist([]string{"restart", "sidebar"})
	s.ForgetMarks()
	s.ForgetHotlist()
	for s.Current().Name != "people" {
		s.Key("j")
	}
	s.Key(" ") // fold people
	for s.Current().Name != "tooling" {
		s.Key("j")
	}
	s.Key(" ")
	s.Key(" ") // unfold tooling, so that it has a fold entry of false
	s.SetItems(renamed(renamed(tree(), "people", "staff"), "restart", "survive"))
	if got := s.Current().Name; got != "tooling" {
		t.Errorf("cursor on %q, want tooling", got)
	}
	if !s.folded["staff"] || s.folded["people"] {
		t.Errorf("folds = %v", s.folded)
	}
	if !s.ForgetMarks() {
		t.Error("ForgetMarks reported no change")
	}
	if got := s.Marks(); got["r"] != "survive" || got["b"] != "survive loom/b7" || got["s"] != "sidebar" {
		t.Errorf("marks = %v", got)
	}
	if !s.ForgetHotlist() || hotNames(s) != "survive,sidebar" {
		t.Errorf("hotlist = %s", hotNames(s))
	}
	if s.ForgetMarks() || s.ForgetHotlist() {
		t.Error("a second pass changed the marks or the hotlist")
	}
}

func TestTheCursorStaysOnARenamedItemsRow(t *testing.T) {
	s := NewSidebar(tree())
	for s.Current().Name != "restart" {
		s.Key("j")
	}
	s.showing = "sidebar" // the right side shows another row
	// A new item above it moves its row down as it is renamed.
	items := renamed(tree(), "restart", "survive")
	items["hire"] = Item{Name: "hire", Title: "Hire", Kind: "goal", Parent: ptr("people"), Status: "open", Level: "front"}
	people := items["people"]
	people.Order = append([]string{"hire"}, people.Order...)
	items["people"] = people
	s.SetItems(items)
	if got := s.Current().Name; got != "survive" {
		t.Errorf("cursor on %q, want survive", got)
	}
}

func TestPageViewHasNoKeyToMessageASession(t *testing.T) {
	v := NewPageView("tooling")
	if v.Key("t") != PageNone || v.typing != "" || v.notice != "" {
		t.Errorf("t: typing %q, notice %q", v.typing, v.notice)
	}
	lines, _ := v.Render(120, 5)
	if bar := lines[len(lines)-1].String(); strings.Contains(bar, "session") {
		t.Errorf("bar = %q", bar)
	}
}

func TestUnhandledReports(t *testing.T) {
	dir := t.TempDir()
	if n, err := UnhandledReports(dir, Item{Name: "tooling"}); n != 0 || err != nil {
		t.Errorf("no file: %d, %v", n, err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "items", "tooling"), 0o755); err != nil {
		t.Fatal(err)
	}
	data := `{"event": "report", "id": "r1", "at": 1, "text": "a"}
{"event": "report", "id": "r2", "at": 1, "text": "b"}
{"event": "handled", "id": "r1", "at": 2, "text": "done"}
{"event": "handled", "id": "r9", "at": 2, "text": "none such"}
{"event": "later-kind", "id": "r3"}
not json
{"event": "report", "id": "r3", "at": 3, "text": "c"}
{"event": "rep`
	if err := os.WriteFile(filepath.Join(dir, "items", "tooling", "reports.jsonl"), []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	if n, err := UnhandledReports(dir, Item{Name: "tooling"}); n != 2 || err != nil {
		t.Errorf("got %d, %v; want 2", n, err)
	}
}

func TestUnhandledReportsCountsReportsKeptInTheSendingItem(t *testing.T) {
	dir := t.TempDir()
	write := func(folder, file, data string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, "items", folder), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "items", folder, file), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	area := Item{ID: "aaaa", Name: "tooling", Kind: "area", Folder: "aaaa"}
	other := Item{ID: "dddd", Name: "other", Kind: "area", Folder: "dddd"}
	// The area's own list: a report from before, handled; one not handled;
	// a handled line before its report, which does not count; and the
	// handling of alpha r1.
	write("aaaa", "reports.jsonl", `{"event": "report", "id": "r1", "at": 1, "text": "a"}
{"event": "handled", "id": "r1", "at": 2, "text": "done"}
{"event": "report", "id": "r2", "at": 1, "text": "b"}
{"event": "handled", "id": "r3", "at": 2, "text": "early"}
{"event": "report", "id": "r3", "at": 3, "text": "c"}
{"event": "handled", "id": "r1", "item": "bbbb", "at": 4, "text": "done"}
`)
	write("bbbb", "sent-reports.jsonl", `{"event": "report", "id": "r1", "to": "aaaa", "at": 3, "text": "x"}
{"event": "report", "id": "r2", "to": "aaaa", "at": 3, "text": "y"}
{"event": "report", "id": "r3", "to": "dddd", "at": 3, "text": "elsewhere"}
`)
	write("cccc", "sent-reports.jsonl", `{"event": "report", "id": "r1", "to": "aaaa", "at": 3, "text": "z"}
not json
{"event": "report", "id": "x2", "to": "aaaa", "at": 3, "text": "not a report number"}
`)
	// An item whose item.json cannot be read still sent its reports.
	write("eeee", "item.json", "{")
	write("eeee", "sent-reports.jsonl", `{"event": "report", "id": "r1", "to": "aaaa", "at": 3, "text": "w"}
`)
	// r2, r3, alpha r2, beta r1 and eeee r1.
	if n, err := UnhandledReports(dir, area); n != 5 || err != nil {
		t.Errorf("got %d, %v; want 5", n, err)
	}
	if n, err := UnhandledReports(dir, other); n != 1 || err != nil {
		t.Errorf("other: got %d, %v; want 1", n, err)
	}
}
