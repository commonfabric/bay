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
	// Each press of a double click there folds or unfolds.
	s.Click(3, 0)
	if a := s.DoubleClick(3, 0); a != None || folded() != "" || !s.Current().Desk {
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
	// A pinned area does not fold in the hotlist.
	s.Click(head+1, 2)
	s.DoubleClick(head+1, 2)
	if !s.Current().HotRow || len(s.Folds()) != 0 {
		t.Errorf("a pinned area: cursor on %s, folds %v", s.Current().Name, s.Folds())
	}
}

// Unfolding by the mark adds rows above the cursor's row. The area stays on
// its line, and a second press acts on it.
func TestTheFoldMarkStaysUnderTheMouse(t *testing.T) {
	items := map[string]Item{"area": {Name: "area", Kind: "area", Status: "open", Level: "front"}}
	for k := range 20 {
		name := fmt.Sprintf("item%02d", k)
		items[name] = Item{Name: name, Parent: ptr("area"), Status: "open", Level: "front"}
	}
	items["later"] = Item{Name: "later", Kind: "area", Status: "open", Level: "front"}
	s := NewSidebar(items)
	s.SetFolds([]string{"area"})
	s.Key("G")
	line := func() int {
		lines, _ := s.Render(30, 8)
		for k, l := range lines {
			if strings.HasPrefix(l, FoldOpen+" area") || strings.HasPrefix(l, FoldFolded+" area") {
				return k
			}
		}
		return -1
	}
	was, on := line(), s.Current().Name
	if a := s.Click(was, 0); a != None || line() != was || s.Current().Name != on {
		t.Errorf("unfolding: %v, line %d, was %d, cursor on %s, was %s", a, line(), was, s.Current().Name, on)
	}
	s.DoubleClick(was, 0)
	if got := s.Folds(); len(got) != 1 || got[0] != "area" || line() != was {
		t.Errorf("folding again: folds %v, line %d, was %d", got, line(), was)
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
