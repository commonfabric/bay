package docket

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// parkedTree is tree() with two ideas and a paused item in people, one
// idea reviewed a week ago and so not due, and nine front goals in
// tooling, over its limit.
func parkedTree(now time.Time) map[string]Item {
	items := tree()
	week := now.Add(-7 * 24 * time.Hour).Format(time.RFC3339)
	month := now.Add(-40 * 24 * time.Hour).Format(time.RFC3339)
	items["colour"] = Item{Name: "colour", Title: "Colour the marks", Kind: "goal", Parent: ptr("people"),
		Status: "open", Level: LevelIdea, Created: month, Parked: month,
		Advice: &Advice{Action: "drop", Text: "kept twice without being promoted", By: "docket"}, Kept: 2}
	items["theme"] = Item{Name: "theme", Title: "A darker theme", Kind: "goal", Parent: ptr("people"),
		Status: "open", Level: LevelIdea, Created: month, Parked: month, Reviewed: &week, Kept: 1}
	items["export"] = Item{Name: "export", Title: "Export the list", Kind: "goal", Parent: ptr("people"),
		Status: "open", Level: LevelPaused, Created: week, Parked: week, Sites: []Site{{"bay", "bay/b4"}},
		Advice: &Advice{Action: "keep", Text: "picks up after the restart work"}}
	people := items["people"]
	people.Order = append(people.Order, "colour", "theme", "export")
	items["people"] = people
	for k := range 8 {
		name := fmt.Sprintf("g%d", k)
		items[name] = Item{Name: name, Title: "G", Kind: "goal", Parent: ptr("tooling"), Status: "open", Level: "front"}
	}
	return items
}

func TestAreaLoadsCountTheGoalsWhoseNearestAreaItIs(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	items := parkedTree(now)
	// A goal under a goal counts for the area above them both, except
	// toward the front limit, which counts the goals directly beneath it.
	items["sub"] = Item{Name: "sub", Kind: "goal", Parent: ptr("export"), Status: "open", Level: LevelIdea}
	items["deep"] = Item{Name: "deep", Kind: "goal", Parent: ptr("g0"), Status: "open", Level: "front"}
	loads := AreaLoads(items, now)
	if got, want := loads["people"], (AreaLoad{Front: 1, Ideas: 3, Paused: 1, Due: 3}); got != want {
		t.Errorf("people: %+v, want %+v", got, want)
	}
	if got := loads["tooling"]; got.Front != 9 || !got.Over() {
		t.Errorf("tooling: %+v", got)
	}
}

func TestAnAreaRowShowsItsIdeasPausedItemsDueReviewsAndALimitPassed(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	s := NewSidebar(parkedTree(now))
	s.SetReminders(nil, now)
	got := drawn(s)
	if want := "▾ people ▶1! ◇2 □1 ↻2"; got["people"] != want {
		t.Errorf("people drawn as %q, want %q", got["people"], want)
	}
	if !strings.HasPrefix(got["tooling"], "▾ tooling ") || !strings.Contains(got["tooling"], " 9/7") {
		t.Errorf("tooling drawn as %q", got["tooling"])
	}
	// Ideas and paused items are not listed at the front level.
	for _, name := range []string{"colour", "theme", "export"} {
		if _, ok := got[name]; ok {
			t.Errorf("%s is listed at the front level", name)
		}
	}
}

func TestDeeperPausesFrontWorkThenMakesItAnIdeaAndNearerBringsItToTheFront(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	items := parkedTree(now)
	s := NewSidebar(items)
	s.levels = len(levelNames) - 1
	s.rebuild()
	for _, c := range []struct {
		row    string
		action Action
		level  string
		ok     bool
	}{
		{"g0", Deeper, LevelPaused, true},
		{"g0", Nearer, "", false},
		{"export", Deeper, LevelIdea, true},
		{"export", Nearer, "front", true},
		{"colour", Deeper, "", false},
		{"colour", Nearer, "front", true},
		{"images", Deeper, LevelPaused, true},
	} {
		if k := s.rowNamed(c.row); k < 0 {
			t.Fatalf("no row %s in %s", c.row, names(s))
		} else {
			s.cursor = k
		}
		item, level, ok := s.LevelChange(c.action)
		if item != c.row || level != c.level || ok != c.ok {
			t.Errorf("%s %v: %s %q %v, want %q %v", c.row, c.action, item, level, ok, c.level, c.ok)
		}
	}
}
