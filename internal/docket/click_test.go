package docket

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestDoubleClickOnAnAreasNameGoesToItAndFoldsIt(t *testing.T) {
	s := NewSidebar(tree())
	s.Render(30, 20)
	// Rows: the desk, people, restart, tooling, sidebar.
	for _, folded := range []bool{true, false} {
		if a := s.Click(1, 5); a != Show || s.Current().Folded == folded {
			t.Errorf("first press: %v folded %v", a, s.Current().Folded)
		}
		if a := s.DoubleClick(1, 5); a != Show || s.Current().Name != "people" || s.Current().Folded != folded {
			t.Errorf("second press: %v on %s folded %v, want %v", a, s.Current().Name, s.Current().Folded, folded)
		}
	}
	// On an item it is a further click.
	s.Click(2, 5)
	if a := s.DoubleClick(2, 5); a != Show || s.Current().Name != "restart" {
		t.Errorf("double click on an item: %v on %s", a, s.Current().Name)
	}
}

func TestClickOnTheFoldMarkFoldsAndLeavesTheCursor(t *testing.T) {
	s := NewSidebar(tree())
	s.Render(30, 20)
	folded := func() string { return strings.Join(s.Folds(), " ") }
	for column, want := range []string{"tooling", ""} {
		if a := s.Click(3, column); a != None || !s.Current().Desk || folded() != want {
			t.Errorf("column %d: %v on %s, folds %q, want %q", column, a, s.Current().Name, folded(), want)
		}
	}
	// A double click there folds or unfolds once.
	s.Click(3, 0)
	if a := s.DoubleClick(3, 0); a != None || folded() != "tooling" || !s.Current().Desk {
		t.Errorf("double click on the mark: %v on %s, folds %q", a, s.Current().Name, folded())
	}
	// A cursor on a row that is folded away goes to the area.
	s.Click(2, 5)
	if a := s.Click(1, 0); a != Show || s.Current().Name != "people" || !s.Current().Folded {
		t.Errorf("folding the cursor's row away: %v on %s", a, s.Current().Name)
	}
}

func TestTheFoldMarkOfAnAreaInAnAreaIsAtItsIndent(t *testing.T) {
	items := tree()
	items["inner"] = Item{Name: "inner", Kind: "area", Parent: ptr("tooling"), Status: "open", Level: "front"}
	s := NewSidebar(items)
	s.Render(30, 20)
	line := s.rowKeyed("inner")
	for column, fold := range []bool{false, false, true, true, false} {
		s.SetFolds(nil)
		s.Click(line, column)
		if got := len(s.Folds()) == 1; got != fold {
			t.Errorf("column %d folds: %v, want %v", column, got, fold)
		}
	}
}

func TestTheHotlistFoldsByItsMarkAndByADoubleClick(t *testing.T) {
	s := NewSidebar(tree())
	s.SetHotlist([]string{"tooling"})
	s.Render(30, 20)
	head := -1
	for k, r := range s.Rows() {
		if r.HotHead {
			head = k
		}
	}
	name := s.Rows()[head].Name
	s.Click(head, 0)
	if !s.folded[name] || !s.Current().Desk {
		t.Errorf("click on the mark: folded %v, cursor on %s", s.folded[name], s.Current().Name)
	}
	s.Click(head, 4)
	s.DoubleClick(head, 4)
	if s.folded[name] || !s.Current().HotHead {
		t.Errorf("double click: folded %v, cursor on %s", s.folded[name], s.Current().Name)
	}
	// A pinned area has no mark in the hotlist and does not fold there.
	if lines, _ := s.Render(30, 20); !strings.HasPrefix(lines[head+1], "1   tooling") {
		t.Errorf("a pinned area is drawn as %q", lines[head+1])
	}
	s.Click(head+1, 2)
	s.DoubleClick(head+1, 2)
	if !s.Current().HotRow || len(s.Folds()) != 0 {
		t.Errorf("a pinned area: cursor on %s, folds %v", s.Current().Name, s.Folds())
	}
}

// lineOf returns the line that draws the named area in a pane of the given
// height, or -1.
func lineOf(s *Sidebar, area string, height int) int {
	lines, _ := s.Render(30, height)
	for k, l := range lines {
		if strings.HasPrefix(l, FoldOpen+" "+area) || strings.HasPrefix(l, FoldFolded+" "+area) {
			return k
		}
	}
	return -1
}

func TestADoubleClickOnTheMoreRowListsEveryReminder(t *testing.T) {
	items := remindedTree()
	items["delta"] = Item{Name: "delta", Kind: "goal", Status: "open", Level: "front", Sites: []Site{{"bay", "d/delta"}}}
	s := NewSidebar(items)
	setReminders(s, at(27, 12), "alpha", "beta", "gamma", "delta")
	few := sectionNames(s)
	line := func() int {
		s.Render(30, 30)
		for k, r := range s.Rows() {
			if r.More {
				return k
			}
		}
		t.Fatal("no row for more reminders")
		return -1
	}
	for range 2 {
		s.Click(line(), 4)
		if got := sectionNames(s); got != few || !s.Current().More {
			t.Errorf("a click: %s, cursor on %s", got, s.Current().Name)
		}
	}
	s.DoubleClick(line(), 4)
	if got := sectionNames(s); !strings.Contains(got, "~delta") || !s.Current().More {
		t.Errorf("a double click: %s, cursor on %s", got, s.Current().Name)
	}
	s.Click(line(), 4)
	s.DoubleClick(line(), 4)
	if got := sectionNames(s); got != few {
		t.Errorf("another double click: %s, want %s", got, few)
	}
}

// A fold by the mouse adds or removes rows above the cursor's row, or at
// the end of the list. The area stays on its line.
func TestTheFoldMarkStaysUnderTheMouse(t *testing.T) {
	items := map[string]Item{}
	add := func(area string, count int) {
		items[area] = Item{Name: area, Kind: "area", Status: "open", Level: "front"}
		for k := range count {
			name := fmt.Sprintf("%s-item%02d", area, k)
			items[name] = Item{Name: name, Parent: ptr(area), Status: "open", Level: "front"}
		}
	}
	add("area", 20)
	add("later", 0)
	s := NewSidebar(items)
	s.SetFolds([]string{"area"})
	s.Key("G")
	was, on := lineOf(s, "area", 8), s.Current().Name
	if a := s.Click(was, 0); a != None || lineOf(s, "area", 8) != was || s.Current().Name != on {
		t.Errorf("unfolding: %v, line %d, was %d, cursor on %s, was %s", a, lineOf(s, "area", 8), was, s.Current().Name, on)
	}
	s.Click(was, 0)
	if got := s.Folds(); len(got) != 1 || got[0] != "area" || lineOf(s, "area", 8) != was {
		t.Errorf("folding again: folds %v, line %d, was %d", got, lineOf(s, "area", 8), was)
	}

	add("zarea", 3)
	for what, fold := range map[string]func(s *Sidebar, line int){
		"the mark":       func(s *Sidebar, line int) { s.Click(line, 0) },
		"a double click": func(s *Sidebar, line int) { s.Click(line, 4); s.Render(30, 10); s.DoubleClick(line, 4) },
	} {
		s := NewSidebar(items)
		s.Key("G")
		was := lineOf(s, "zarea", 10)
		if was < 1 {
			t.Fatalf("zarea is on line %d of a list that must be scrolled", was)
		}
		for _, folds := range []string{"zarea", ""} {
			fold(s, was)
			if got := strings.Join(s.Folds(), " "); got != folds || lineOf(s, "zarea", 10) != was {
				t.Errorf("%s at the end of the list: folds %q, want %q; line %d, was %d", what, got, folds, lineOf(s, "zarea", 10), was)
			}
		}
		// The next key or turn of the wheel fills the pane again.
		for _, key := range []string{"k", "wheelup"} {
			fold(s, was)
			s.Key(key)
			if lines, _ := s.Render(30, 10); lines[7] == "" {
				t.Errorf("%s, then %s: the last line for rows is empty", what, key)
			}
			s.SetFolds(nil)
			s.Key("G")
			s.Render(30, 10)
		}
	}
}

func TestTheFoldMarkTakesClicksOnlyWhereItIsDrawn(t *testing.T) {
	for _, c := range []struct {
		text   string
		column int
		want   bool
	}{
		{"⌄ area", 0, true}, {"› area", 1, true}, {"⌄ area", 2, false},
		{"    ⌄ area", 3, false}, {"    ⌄ area", 5, true}, {"    ⌄ area", 6, false},
		{"          …", 10, false}, {"", 0, false},
	} {
		if got := onFoldMark(c.text, c.column); got != c.want {
			t.Errorf("column %d of %q: %v, want %v", c.column, c.text, got, c.want)
		}
	}
}

func TestDoubleClicksAreTwoPressesCloseInTimeAndPlace(t *testing.T) {
	type key struct {
		name string
		ms   int
	}
	for _, c := range []struct {
		what, want string
		keys       []key
	}{
		{"a release and the keyboard's arrival come between", "click:3:4 release:3:4 focus-in double:3:5",
			[]key{{"click:3:4", 0}, {"release:3:4", 80}, {"focus-in", 90}, {"click:3:5", 500}}},
		{"too late", "click:3:4 click:3:4", []key{{"click:3:4", 0}, {"click:3:4", 501}}},
		{"another line", "click:3:4 click:4:4", []key{{"click:3:4", 0}, {"click:4:4", 100}}},
		{"another column", "click:3:4 click:3:6", []key{{"click:3:4", 0}, {"click:3:6", 100}}},
		{"a key between", "click:3:4 j click:3:4", []key{{"click:3:4", 0}, {"j", 50}, {"click:3:4", 100}}},
		{"the wheel between", "click:3:4 wheelup click:3:4", []key{{"click:3:4", 0}, {"wheelup", 50}, {"click:3:4", 100}}},
		{"a third and a fourth press", "click:3:4 double:3:4 click:3:4 double:3:4",
			[]key{{"click:3:4", 0}, {"click:3:4", 100}, {"click:3:4", 200}, {"click:3:4", 300}}},
	} {
		var d DoubleClicks
		var got []string
		start := time.Unix(1000, 0)
		for _, k := range c.keys {
			got = append(got, d.Name(k.name, start.Add(time.Duration(k.ms)*time.Millisecond)))
		}
		if strings.Join(got, " ") != c.want {
			t.Errorf("%s: %q, want %q", c.what, got, c.want)
		}
	}
}
