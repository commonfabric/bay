package docket

import (
	"strings"
	"testing"
	"time"
)

func reminderNames(rs []Reminder) string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Item)
	}
	return strings.Join(out, ",")
}

func TestARemindedConversationWaitsOnThePerson(t *testing.T) {
	now := at(27, 12) // a Friday
	items := map[string]Item{}
	touches := map[string]Touch{}
	add := func(name string, touch Touch) {
		items[name] = frontGoal(name)
		touches["d/"+name] = touch
	}
	hours := func(n int) time.Time { return now.Add(-time.Duration(n) * time.Hour) }
	add("waiting", Touch{Person: hours(5), Typed: hours(5), Waits: hours(2)})
	add("older", Touch{Person: hours(30), Typed: hours(30), Waits: hours(26)})
	add("answered", Touch{Person: hours(1), Typed: hours(1), Waits: hours(2)})
	add("recent", Touch{Person: hours(2), Typed: hours(2), Waits: now.Add(-30 * time.Minute)})
	add("seen", Touch{Person: hours(5), Typed: hours(5), Waits: hours(2)})
	add("seenlong", Touch{Person: hours(9), Typed: hours(9), Waits: hours(5)})
	add("dismissed", Touch{Person: hours(5), Typed: hours(5), Waits: hours(3)})
	add("again", Touch{Person: hours(5), Typed: hours(5), Waits: hours(2)})
	// Two weekdays after the turn ended, the age mark speaks for it.
	add("old", Touch{Person: hours(60), Typed: hours(60), Waits: hours(50)})
	add("unasked", Touch{Unasked: hours(3)})
	add("made", Touch{Unasked: hours(3)})
	add("madeelsewhere", Touch{Unasked: hours(3)})
	add("madeunwatched", Touch{Unasked: hours(3)})
	touches["d/talk"] = Touch{Person: hours(10), Typed: hours(10)}
	touches["d/program"] = Touch{}
	touches["d/unwatched"] = Touch{Person: hours(10)}
	closed := frontGoal("closed")
	closed.Status = "closed"
	items["closed"] = closed
	touches["d/closed"] = Touch{Person: hours(5), Typed: hours(5), Waits: hours(2)}
	area := frontGoal("area")
	area.Kind, area.Level = "area", "back"
	items["area"] = area
	touches["d/area"] = Touch{Person: hours(5), Typed: hours(5), Waits: hours(2)}
	created := func(name, bay string) string {
		return `{"at":"` + hours(20).Format(time.RFC3339) + `","event":"created","name":"` + name + `","bay":"` + bay + `"}`
	}
	events := loggedEvents(t, created("made", "d/talk"), created("madeelsewhere", "d/program"),
		created("madeunwatched", "d/unwatched"))
	shown := map[string]time.Time{"d/seen": hours(1), "d/seenlong": hours(4), "d/waiting": hours(3)}
	renamed := items["dismissed"]
	renamed.Aliases = []string{"oldname"}
	items["dismissed"] = renamed
	dismissed := map[string]time.Time{"oldname": hours(1), "again": hours(4)}

	got := reminderNames(Reminders(items, touches, events, shown, dismissed, now))
	if want := "older,seenlong,made,again,area,waiting"; got != want {
		t.Errorf("reminders = %s, want %s", got, want)
	}
}

func TestAReminderMarkStrengthensWithTheWait(t *testing.T) {
	now := at(27, 12)
	for _, c := range []struct {
		wait  time.Duration
		level int
		text  string
	}{
		{time.Hour, 1, "1h"},
		{4 * time.Hour, 2, "4h"},
		{30 * time.Hour, 3, "30h"},
		{50 * time.Hour, 3, "2d"},
	} {
		r := Reminder{Item: "x", Since: now.Add(-c.wait)}
		if got := r.Level(now); got != c.level {
			t.Errorf("%v: level %d, want %d", c.wait, got, c.level)
		}
		if got := WaitText(c.wait); got != c.text {
			t.Errorf("%v: %q, want %q", c.wait, got, c.text)
		}
	}
	if got := RemindStyle(3); got != "remind3" {
		t.Errorf("style %q", got)
	}
}

// remindedTree is tree() with three more items at the top of the tree,
// each with a bay, so that the reminders can outnumber MaxReminders.
func remindedTree() map[string]Item {
	items := tree()
	for _, name := range []string{"alpha", "beta", "gamma"} {
		items[name] = Item{Name: name, Title: strings.ToUpper(name), Kind: "goal", Status: "open",
			Level: "front", Sites: []Site{{"bay", "d/" + name}}}
	}
	return items
}

func setReminders(s *Sidebar, now time.Time, names ...string) {
	var rs []Reminder
	for k, name := range names {
		rs = append(rs, Reminder{Item: name, Since: now.Add(-time.Duration(10-k) * time.Hour)})
	}
	s.SetReminders(rs, now)
}

func sectionNames(s *Sidebar) string {
	var out []string
	for _, r := range s.Rows() {
		switch {
		case r.HotHead:
			out = append(out, "[hotlist]")
		case r.More:
			out = append(out, "[more]")
		case r.HotRow && r.Hot > 0:
			out = append(out, "*"+r.Name)
		case r.HotRow:
			out = append(out, "~"+r.Name)
		}
	}
	return strings.Join(out, ",")
}

func TestTheHotlistShowsThreeRemindersAndAMoreRow(t *testing.T) {
	now := at(27, 12)
	s := NewSidebar(remindedTree())
	if got := sectionNames(s); got != "" {
		t.Fatalf("an empty hotlist has no section: %s", got)
	}
	s.SetHotlist([]string{"tooling"})
	setReminders(s, now, "restart", "alpha", "beta", "gamma", "sidebar")
	if got := sectionNames(s); got != "[hotlist],*tooling,~restart,~alpha,~beta,[more]" {
		t.Fatalf("section = %s", got)
	}
	lines, _ := s.RenderLines(40, 30)
	if got := lines[3].String(); !strings.HasPrefix(got, "  ") || !strings.HasSuffix(got, RemindMark+"10h") {
		t.Errorf("a reminder's row = %q", got)
	}
	if got := lines[6].String(); got != "  +2 more" {
		t.Errorf("the more row = %q", got)
	}
	// The row of a reminded item in the tree shows the mark too.
	k := s.rowNamed("gamma")
	if got := rowSpans(s.Rows()[k]); !strings.Contains(Line{Spans: got}.String(), RemindMark+"7h") {
		t.Errorf("gamma in the tree = %q", Line{Spans: got}.String())
	}

	// Enter on the more row shows every reminder; the right side stays.
	for s.Current().Name != hotMoreName {
		s.Key("j")
	}
	if a := s.Key("enter"); a != None || sectionNames(s) != "[hotlist],*tooling,~restart,~alpha,~beta,~gamma,~sidebar,[more]" {
		t.Fatalf("enter: %v, section %s", a, sectionNames(s))
	}
	if a := s.Key("k"); a != Show || s.Current().Name != "sidebar" || !s.Current().HotRow {
		t.Errorf("k from the more row: %v on %+v", a, s.Current())
	}
	if !strings.Contains(sectionNames(s), "~gamma") {
		t.Errorf("moving among the reminders folded them: %s", sectionNames(s))
	}
	// Leaving the reminders folds them back to three.
	s.Key("1")
	if got := sectionNames(s); got != "[hotlist],*tooling,~restart,~alpha,~beta,[more]" {
		t.Errorf("after leaving: %s", got)
	}
	// Space on the more row opens it too, and again closes it.
	for s.Current().Name != hotMoreName {
		s.Key("j")
	}
	s.Key(" ")
	s.Key(" ")
	if got := sectionNames(s); strings.Contains(got, "gamma") {
		t.Errorf("space twice: %s", got)
	}
}

func TestAPinnedItemHasNoReminder(t *testing.T) {
	now := at(27, 12)
	s := NewSidebar(remindedTree())
	setReminders(s, now, "alpha", "sidebar")
	s.SetHotlist([]string{"sidebar loom/b19"})
	if got := sectionNames(s); got != "[hotlist],*sidebar loom/b19,~alpha" {
		t.Errorf("section = %s", got)
	}
	// * on a reminder's row pins it, and the cursor stays on it.
	s.Key("j")
	s.Key("j")
	s.Key("j")
	if a := s.Key("*"); a != HotlistChanged || sectionNames(s) != "[hotlist],*sidebar loom/b19,*alpha" || s.Current().Hot != 2 {
		t.Errorf("*: %v, section %s, on %+v", a, sectionNames(s), s.Current())
	}
}

func TestDDismissesTheReminderUnderTheCursor(t *testing.T) {
	now := at(27, 12)
	s := NewSidebar(remindedTree())
	setReminders(s, now, "alpha")
	s.Key("j")
	if a := s.Key("d"); a != None || s.Notice() == "" {
		t.Errorf("d on the hotlist's own row: %v %q", a, s.Notice())
	}
	s.Key("j")
	if a := s.Key("d"); a != Dismiss || s.DismissRequest() != "alpha" {
		t.Errorf("d on alpha's reminder: %v", a)
	}
	// In the tree too.
	toRow(s, "alpha")
	if a := s.Key("d"); a != Dismiss || s.DismissRequest() != "alpha" {
		t.Errorf("d on alpha in the tree: %v", a)
	}
}

func TestTheHotlistFoldsToOneRowWithItsCounts(t *testing.T) {
	now := at(27, 12)
	s := NewSidebar(remindedTree())
	s.SetHotlist([]string{"tooling", "people"})
	setReminders(s, now, "alpha")
	s.Key("j")
	if a := s.Key(" "); a != None || sectionNames(s) != "[hotlist]" {
		t.Fatalf("space on the hotlist's row: %v, %s", a, sectionNames(s))
	}
	lines, _ := s.RenderLines(40, 20)
	if got := lines[1].String(); got != "› hotlist (2) "+RemindMark+"1" {
		t.Errorf("folded = %q", got)
	}
	if got := s.Folds(); len(got) != 1 || got[0] != hotHeadName {
		t.Errorf("folds = %q", got)
	}
	// A digit goes to a pinned row of a folded hotlist and unfolds it.
	s.Key("g")
	if a := s.Key("2"); a != Show || s.Current().Name != "people" || !s.Current().HotRow {
		t.Errorf("2: %v on %+v", a, s.Current())
	}
	// Enter on the hotlist's row folds it as Space does.
	s.Key("g")
	s.Key("j")
	s.Key("enter")
	if got := sectionNames(s); got != "[hotlist]" {
		t.Errorf("enter: %s", got)
	}
}

func TestBracketsOnTheHotlistsRowMoveTheSection(t *testing.T) {
	s := NewSidebar(remindedTree())
	s.SetHotlist([]string{"alpha"})
	tops := func() string {
		var out []string
		for _, r := range s.Rows() {
			if r.HotHead {
				out = append(out, "[hotlist]")
			} else if r.topRow() {
				out = append(out, r.Name)
			}
		}
		return strings.Join(out, ",")
	}
	if got := tops(); got != "[hotlist],alpha,beta,gamma,people,tooling" {
		t.Fatalf("tops = %s", got)
	}
	s.Key("j")
	if a := s.Key("["); a != None || s.Notice() == "" {
		t.Errorf("[ at the top: %v %q", a, s.Notice())
	}
	if a := s.Key("]"); a != HotlistChanged || tops() != "alpha,[hotlist],beta,gamma,people,tooling" || !s.Current().HotHead {
		t.Errorf("]: %v, %s, on %+v", a, tops(), s.Current())
	}
	s.Key("]")
	if s.HotlistPlace() != "beta" {
		t.Errorf("place = %q", s.HotlistPlace())
	}
	s.Key("[")
	s.Key("[")
	if got := tops(); got != "[hotlist],alpha,beta,gamma,people,tooling" || s.HotlistPlace() != "" {
		t.Errorf("back to the top: %s, place %q", got, s.HotlistPlace())
	}
	// An item at the top of the tree moves past the section.
	s.SetHotlistPlace("alpha")
	toRow(s, "beta")
	if a := s.Key("["); a != MoveSibling {
		t.Fatalf("[ on beta: %v %q", a, s.Notice())
	}
	if item, flag, sibling := s.SiblingRequest(); item != "beta" || flag != "--before" || sibling != "alpha" {
		t.Errorf("[ on beta: %s %s %s", item, flag, sibling)
	}
}

func TestTheCreatingBayIsReadFromTheLog(t *testing.T) {
	e := loggedEvents(t, `{"at":"2026-11-24T08:00:00-08:00","event":"created","name":"x","bay":"loom/b3"}`)
	if e.madeIn["x"] != "loom/b3" {
		t.Errorf("madeIn = %v", e.madeIn)
	}
}

func TestBracketOnTheLastPinnedRowDoesNotReachTheTree(t *testing.T) {
	s := NewSidebar(remindedTree())
	s.SetHotlist([]string{"alpha", "beta"})
	s.Key("2")
	if a := s.Key("]"); a != None || s.Notice() == "" || hotNames(s) != "alpha,beta" || strings.Join(s.Hotlist(), ",") != "alpha,beta" {
		t.Errorf("] on the last pinned row: %v %q, hotlist %v", a, s.Notice(), s.Hotlist())
	}
}
