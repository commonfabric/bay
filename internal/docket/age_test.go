package docket

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// at is a time on a day of November 2026, whose 27th is a Friday.
func at(day, hour int) time.Time { return time.Date(2026, 11, day, hour, 0, 0, 0, time.Local) }

func TestWeekdaysLeavesOutTheWeekend(t *testing.T) {
	for _, c := range []struct {
		from, to time.Time
		want     float64
	}{
		{at(27, 15), at(31, 15), 2}, // Friday to Tuesday
		{at(28, 1), at(29, 23), 0},
		{at(23, 12), at(27, 12), 4},
		{at(24, 12), at(24, 6), 0},
	} {
		if got := Weekdays(c.from, c.to); got < c.want-0.001 || got > c.want+0.001 {
			t.Errorf("Weekdays(%v, %v) = %v, want %v", c.from, c.to, got, c.want)
		}
	}
}

func loggedEvents(t *testing.T, lines ...string) Events {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "log.jsonl"), []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	return LoadEvents(dir)
}

func frontGoal(name string) Item {
	return Item{Name: name, Kind: "goal", Status: "open", Level: "front", Sites: []Site{{Kind: "bay", Ref: "d/" + name}}}
}

func TestAgeLevelsFollowTheLastWork(t *testing.T) {
	now := at(27, 12)
	items := map[string]Item{}
	touches := map[string]Touch{}
	add := func(name string, touch Touch) {
		items[name] = frontGoal(name)
		touches["d/"+name] = touch
	}
	add("fresh", Touch{Person: at(26, 12)})
	add("one", Touch{Person: at(25, 12)})
	add("two", Touch{Person: at(23, 12)})
	add("three", Touch{Person: at(17, 12)})
	add("four", Touch{Person: at(5, 12)})
	add("worked", Touch{Person: at(5, 12), Agent: at(26, 12)})
	answered := at(26, 12).Format(time.RFC3339)
	add("answered", Touch{Person: at(5, 12)})
	item := items["answered"]
	item.Questions = []Question{{ID: "q1", Answered: &answered}}
	items["answered"] = item
	add("withdrawn", Touch{Person: at(5, 12)})
	item = items["withdrawn"]
	item.Questions = []Question{{ID: "q1", Answered: &answered, Withdrawn: true}}
	items["withdrawn"] = item
	back := frontGoal("back")
	back.Level = "back"
	items["back"] = back
	area := frontGoal("area")
	area.Kind = "area"
	items["area"] = area

	levels := Levels(Ages(items, touches, Events{}, now))
	want := map[string]int{"one": 1, "two": 2, "three": 3, "four": 4, "withdrawn": 4}
	for name := range items {
		if levels[name] != want[name] {
			t.Errorf("%s: level %d, want %d", name, levels[name], want[name])
		}
	}
}

func TestOnlyAHoldOnAFrontItemOrADatePausesTheAge(t *testing.T) {
	now := at(27, 12)
	old := map[string]Touch{}
	items := map[string]Item{}
	add := func(name string, h ...Hold) {
		item := frontGoal(name)
		item.Holds = h
		items[name] = item
		old["d/"+name] = Touch{Person: at(5, 12)}
	}
	add("waited")
	add("text", Hold{On: "Mike"})
	add("item", Hold{On: "x", Item: "waited"})
	add("later", Hold{On: "x", Until: "2026-12-06"})
	add("came", Hold{On: "x", Until: "2026-11-26"})
	add("onback", Hold{On: "x", Item: "back"})
	add("onclosed", Hold{On: "x", Item: "closed"})
	add("released")
	back := frontGoal("back")
	back.Level = "back"
	items["back"] = back
	done := frontGoal("closed")
	done.Status = "closed"
	items["closed"] = done
	events := loggedEvents(t,
		`{"at":"`+at(27, 1).Format(time.RFC3339)+`","event":"closed","name":"closed"}`,
		`{"at":"`+at(27, 1).Format(time.RFC3339)+`","event":"released","name":"released","paused":true}`,
		`{"at":"`+at(27, 1).Format(time.RFC3339)+`","event":"released","name":"text","paused":false}`)
	levels := Levels(Ages(items, old, events, now))
	want := map[string]int{"waited": 4, "text": 4, "onback": 4}
	for name := range items {
		if levels[name] != want[name] {
			t.Errorf("%s: level %d, want %d", name, levels[name], want[name])
		}
	}
}

func TestABulkChangeIsNotAnAction(t *testing.T) {
	var lines []string
	for _, name := range []string{"a", "b", "c", "d", "e", "f"} {
		lines = append(lines, `{"at":"2026-11-23T00:32:09-08:00","event":"created","name":"`+name+`"}`)
	}
	lines = append(lines, `{"at":"2026-11-24T08:00:00-08:00","event":"created","name":"alone"}`,
		`{"at":"2026-11-24T09:00:00-08:00","event":"level","name":"a","now":"front"}`)
	e := loggedEvents(t, lines...)
	if len(e.created) != 1 || e.created["alone"].IsZero() || e.fronted["a"].IsZero() {
		t.Errorf("created %v, fronted %v", e.created, e.fronted)
	}
}

func TestTheListShowsAges(t *testing.T) {
	parent := "zone"
	one, two := frontGoal("one"), frontGoal("two")
	one.Parent, two.Parent = &parent, &parent
	s := NewSidebar(map[string]Item{"zone": {Name: "zone", Kind: "area", Status: "open", Level: "front"}, "one": one, "two": two})
	if !s.SetAges(map[string]int{"one": 1, "two": 3}) || s.SetAges(map[string]int{"one": 1, "two": 3}) {
		t.Error("SetAges does not say whether the ages changed")
	}
	text := func() string {
		lines, _ := s.Render(36, 12)
		return strings.Join(lines, "\n")
	}
	if got := text(); !strings.Contains(got, "one ▁") || !strings.Contains(got, "two ▅") || !strings.Contains(got, deskLabel+" ▅2") || strings.Contains(got, "zone ▅2") {
		t.Errorf("unfolded:\n%s", got)
	}
	if s.Key("Z"); s.Current().Name != "one" {
		t.Errorf("Z went to %s", s.Current().Name)
	}
	if s.Key("Z"); s.Current().Name != "two" {
		t.Errorf("Z went to %s", s.Current().Name)
	}
	s.Key("-")
	s.Key(" ")
	if got := text(); !strings.Contains(got, "zone (2) ▅2") {
		t.Errorf("folded:\n%s", got)
	}
	s.SetAges(nil)
	if s.Key("Z"); s.Notice() != "no item shows an age" {
		t.Errorf("notice %q", s.Notice())
	}
}
