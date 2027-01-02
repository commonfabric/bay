package docket

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// topTree is tree() with three more items at the top of the tree.
func topTree() map[string]Item {
	items := tree()
	for _, name := range []string{"alpha", "beta", "gamma"} {
		items[name] = frontGoal(name)
	}
	return items
}

func stamped(at time.Time) string { return at.Format(time.RFC3339) }

// newsTree is an area with an area beneath it, and entries of each kind.
func newsTree(now time.Time) map[string]Item {
	hours := func(n int) string { return stamped(now.Add(-time.Duration(n) * time.Hour)) }
	closed := hours(1)
	goal := func(name, parent, level string, questions ...Question) Item {
		return Item{Name: name, ID: "id-" + name, Kind: "goal", Status: "open", Level: level, Parent: ptr(parent), Questions: questions}
	}
	items := map[string]Item{
		"top": {Name: "top", ID: "id-top", Kind: "area", Status: "open", Level: "front",
			Questions: []Question{{ID: "q1", Added: hours(50)}}},
		"inner": {Name: "inner", ID: "id-inner", Kind: "area", Status: "open", Level: "front", Parent: ptr("top")},
		"asks": goal("asks", "inner", "front",
			Question{ID: "q1", Added: hours(2), BlocksAll: true},
			Question{ID: "q2", Added: hours(2), Weight: "minor"},
			Question{ID: "q3", Added: hours(2), Answered: &closed},
			Question{ID: "t4", Kind: KindTrial, Added: hours(30)},
			Question{ID: "d5", Kind: KindDecision, Added: hours(2)},
			Question{ID: "d6", Kind: KindDecision, Weight: "major", Added: hours(3)}),
		"later": goal("later", "inner", "paused", Question{ID: "q1", Added: hours(2)}),
		"other": {Name: "other", ID: "id-other", Kind: "area", Status: "open", Level: "front"},
	}
	done := func(name string, ago int, by *ClosedBy) {
		item := goal(name, "inner", "front")
		item.Status, item.ClosedAt, item.ClosedBy = "closed", hours(ago), by
		items[name] = item
	}
	done("byagent", 4, &ClosedBy{By: "agent"})
	done("byhand", 4, &ClosedBy{By: "owner", Via: "list"})
	done("before", 20, nil)
	return items
}

func waitingNames(list []raised) string {
	var out []string
	for _, r := range list {
		out = append(out, r.item.Name+" "+r.q.ID)
	}
	slices.Sort(out)
	return strings.Join(out, ",")
}

func TestTheEntriesForThePersonAreThoseOfTheAreaAndTheFrontItemsBeneathIt(t *testing.T) {
	items := newsTree(at(27, 12))
	if got := waitingNames(entriesForPerson(items, "top")); got != "asks d6,asks q1,asks t4,top q1" {
		t.Errorf("top: %s", got)
	}
	if got := waitingNames(entriesForPerson(items, "inner")); got != "asks d6,asks q1,asks t4" {
		t.Errorf("inner: %s", got)
	}
	// An item's own entries count whatever its level.
	if got := waitingNames(entriesForPerson(items, "later")); got != "later q1" {
		t.Errorf("later: %s", got)
	}
}

func TestNewsIsWhatCameAfterTheLastLook(t *testing.T) {
	now := at(27, 12)
	items := newsTree(now)
	if NewsOf(items, "top", Looks{}).Any() {
		t.Error("an area never looked at has news")
	}
	n := NewsOf(items, "top", Looks{"id-top": now.Add(-10 * time.Hour)})
	want := "Since you last looked, today 02:00: asked asks q1; decided without you asks d6; closed byagent."
	if got := n.Text(now); got != want {
		t.Errorf("news = %q, want %q", got, want)
	}
	if got := NewsOf(items, "top", Looks{"id-top": now}).Text(now); got != "" {
		t.Errorf("news after a look now = %q", got)
	}
}

func TestNewsNamesFiveChangesAndCountsTheRest(t *testing.T) {
	now := at(27, 12)
	items := newsTree(now)
	for _, name := range []string{"c1", "c2", "c3", "c4", "c5"} {
		items[name] = Item{Name: name, Status: "closed", Parent: ptr("inner"), ClosedAt: stamped(now.Add(-time.Hour))}
	}
	got := NewsOf(items, "inner", Looks{"id-inner": now.AddDate(0, 0, -1).Add(-time.Hour)}).Text(now)
	want := "Since you last looked, yesterday 11:00: asked asks q1; decided without you asks d6; closed before, byagent, c1; and 4 more."
	if got != want {
		t.Errorf("news = %q, want %q", got, want)
	}
}

func TestAMainAreasRowShowsWhatWaitsAndADot(t *testing.T) {
	now := at(27, 12)
	s := NewSidebar(newsTree(now))
	s.SetHotlist([]string{"top", "inner", "other"})
	lines := func(width int) []string {
		out, _ := s.Render(width, 20)
		return out[1:5]
	}
	want := []string{"⌄ main areas", "  1 top    4! for you", "  2 inner  3! for you", "  3 other"}
	if got := lines(40); !slices.Equal(got, want) {
		t.Errorf("rows = %q", got)
	}
	if !s.SetLooks(Looks{"id-inner": now.Add(-10 * time.Hour), "id-other": now.Add(-10 * time.Hour)}) {
		t.Error("the looks changed nothing")
	}
	if got := lines(40)[2]; got != "  2 inner  3! for you •" {
		t.Errorf("inner = %q", got)
	}
	// A narrow list cuts the name, not what follows it.
	if got := lines(20)[2]; got != "  2 i…  3! for you •" {
		t.Errorf("inner in 20 columns = %q", got)
	}
	// Folded, an entry beneath two of the areas counts once.
	s.Key("j")
	s.Key(" ")
	if got := lines(50)[0]; got != "› main areas (3) 4! for you •" {
		t.Errorf("folded = %q", got)
	}
	if s.SetLooks(Looks{"id-inner": now.Add(-9 * time.Hour)}) {
		t.Error("a look that leaves the dot redraws the list")
	}
}

func TestAMainAreaOpensOnItsPageUntilItsWindowIsAskedFor(t *testing.T) {
	s := NewSidebar(tree())
	s.SetHotlist([]string{"sidebar", "tooling"})
	s.Key("1")
	s.Showed()
	check := func(when string, on, page bool) {
		t.Helper()
		if gotOn, gotPage := s.OnMainArea(); gotOn != on || gotPage != page {
			t.Errorf("%s: on %v, page %v", when, gotOn, gotPage)
		}
	}
	check("at first", true, true)
	// A tab is shown in place of the page, and the cursor stays.
	s.Key("f12")
	s.Key("T")
	if a := s.Key(">"); a != ShowTab || !s.Current().HotRow {
		t.Fatalf("the next tab: %v on %+v", a, s.Current())
	}
	if !s.SetMainPage(false) {
		t.Error("not on a main area")
	}
	check("after a tab", true, false)
	s.Key("2")
	check("on the next area", true, true)
	s.Key("1")
	check("back again", true, true)
	toRow(s, "sidebar")
	check("in the tree", false, false)
	if s.SetMainPage(false) {
		t.Error("a row of the tree took the choice of a main area")
	}
}

func TestWhichItemsALookIsKeptFor(t *testing.T) {
	s := NewSidebar(tree())
	s.SetHotlist([]string{"restart"})
	for name, want := range map[string]bool{"people": true, "restart": true, "sidebar": false} {
		toRow(s, name)
		s.Showed()
		if item, ok := s.LookedAt(); ok != want || (ok && item.Name != name) {
			t.Errorf("%s: %q, %v", name, item.Name, ok)
		}
		s.Key("g")
	}
	s.Showed()
	if _, ok := s.LookedAt(); ok {
		t.Error("the desk")
	}
}

func TestAPageSaysWhatChangedSinceTheLastLook(t *testing.T) {
	now := at(27, 12)
	src := PageSource{StateDir: t.TempDir(), Items: newsTree(now), Now: now}
	text := func() string {
		page, err := StatusPage(src, "inner", 100)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, l := range page.Lines[:min(5, len(page.Lines))] {
			out = append(out, l.String())
		}
		return strings.Join(out, "\n")
	}
	if got := text(); strings.Contains(got, "last looked") {
		t.Errorf("never looked at: %s", got)
	}
	src.Looks = Looks{"id-inner": now.Add(-10 * time.Hour)}
	if got := text(); !strings.Contains(got, "Since you last looked, today 02:00: asked asks q1;") {
		t.Errorf("the page begins:\n%s", got)
	}
}

func TestTheMainAreasFoldToOneRow(t *testing.T) {
	s := NewSidebar(topTree())
	s.SetHotlist([]string{"tooling", "people"})
	s.Key("j")
	if a := s.Key(" "); a != None || hotNames(s) != "" || !s.Current().HotHead {
		t.Fatalf("space: %v, %s", a, hotNames(s))
	}
	if got := s.Folds(); len(got) != 1 || got[0] != hotHeadName {
		t.Errorf("folds = %q", got)
	}
	// A digit goes to a main area and unfolds the section.
	s.Key("g")
	if a := s.Key("2"); a != Show || s.Current().Name != "people" || !s.Current().HotRow {
		t.Errorf("2: %v on %+v", a, s.Current())
	}
	s.Key("g")
	s.Key("j")
	if s.Key("enter"); hotNames(s) != "" {
		t.Errorf("enter: %s", hotNames(s))
	}
}

func TestBracketsOnTheHotlistsRowMoveTheSection(t *testing.T) {
	s := NewSidebar(topTree())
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

func TestBracketOnTheLastPinnedRowDoesNotReachTheTree(t *testing.T) {
	s := NewSidebar(topTree())
	s.SetHotlist([]string{"alpha", "beta"})
	s.Key("2")
	if a := s.Key("]"); a != None || s.Notice() == "" || hotNames(s) != "alpha,beta" || strings.Join(s.Hotlist(), ",") != "alpha,beta" {
		t.Errorf("] on the last pinned row: %v %q, hotlist %v", a, s.Notice(), s.Hotlist())
	}
}

func TestASavedMainAreaThatNamesABayCountsForItsItem(t *testing.T) {
	now := at(27, 12)
	s := NewSidebar(newsTree(now))
	s.SetHotlist([]string{"asks loom/b7"})
	s.SetLooks(Looks{"id-asks": now.Add(-10 * time.Hour)})
	if r := s.Rows()[s.hotRowAt(1)]; r.Name != "asks" || r.ForYou != 3 || !r.News {
		t.Errorf("row %q counts %d, dot %v", r.Name, r.ForYou, r.News)
	}
}

// While only the items that run are listed, the numbers of the main areas
// that are drawn can have gaps.
func TestStarTakesOutAMainAreaWhileOthersAreNotDrawn(t *testing.T) {
	for _, c := range []struct {
		hotlist []string
		on      int
		want    string
	}{
		{[]string{"rests", "works", "later"}, 2, "later"},
		{[]string{"rests", "works", "later"}, 3, "works"},
		{[]string{"rests", "still", "works", "later"}, 4, "works"},
		{[]string{"rests", "works"}, 2, DeskRow},
	} {
		s := runsOnlyList()
		s.SetHotlist(c.hotlist)
		s.Key("w")
		s.cursor = s.hotRowAt(c.on)
		if s.Key("*"); s.Current().Name != c.want {
			t.Errorf("%q: after taking out %d, on %q, want %q", c.hotlist, c.on, s.Current().Name, c.want)
		}
	}
}
