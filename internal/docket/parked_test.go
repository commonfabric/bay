package docket

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
	loads := AreaLoads(items, Facts{}, now)
	if got, want := loads["people"], (AreaLoad{Front: 1, Ideas: 3, Paused: 1, Due: 3}); got != want {
		t.Errorf("people: %+v, want %+v", got, want)
	}
	if got := loads["tooling"]; got.Front != 9 || !got.Over() {
		t.Errorf("tooling: %+v", got)
	}
	var due []string
	for _, it := range DueForReview(items, "people", now) {
		due = append(due, it.Name)
	}
	// Never reviewed counts from when it became an idea or paused.
	if got := strings.Join(due, ","); got != "colour,sub,export" && got != "sub,colour,export" {
		t.Errorf("due: %s", got)
	}
}

func TestAnAreaRowShowsItsIdeasPausedItemsDueReviewsAndALimitPassed(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	s := NewSidebar(parkedTree(now))
	s.now = func() time.Time { return now }
	s.rebuild()
	got := drawn(s)
	if want := "⌄ people ▶1! ◇2 □1 ↻2"; got["people"] != want {
		t.Errorf("people drawn as %q, want %q", got["people"], want)
	}
	if !strings.HasPrefix(got["tooling"], "⌄ tooling ") || !strings.Contains(got["tooling"], " 9/7") {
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

func reviewSource(t *testing.T) PageSource {
	t.Helper()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	dir := t.TempDir()
	path := filepath.Join(dir, "items", "colour")
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	record := "# Colour the marks\n\n## Purpose\n\nThe marks are hard to tell apart.\n"
	if err := os.WriteFile(filepath.Join(path, "record.md"), []byte(record), 0o644); err != nil {
		t.Fatal(err)
	}
	return PageSource{StateDir: dir, Items: parkedTree(now), Now: now}
}

func TestAnAreasPageOffersItsDueIdeasAndPausedItemsForReview(t *testing.T) {
	src := reviewSource(t)
	page, err := StatusPage(src, "people", 100)
	if err != nil {
		t.Fatal(err)
	}
	text := pageText(page)
	for _, want := range []string{
		" Review\n   2 ideas and 1 paused item; 2 due for review.",
		"   colour  idea · not reviewed, idea since 40d ago · kept 2 times",
		"       Why: The marks are hard to tell apart.",
		"       Recommended by docket: drop, kept twice without being promoted",
		"   export  paused · not reviewed, paused since 7d ago",
		"       Recommended: keep, picks up after the restart work",
		"Keys: p promotes it to the front. l keeps it for 28 days. x drops it: you type why. y does\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the page lacks %q:\n%s", want, text)
		}
	}
	review, _, _ := strings.Cut(text[strings.Index(text, " Review\n"):], "\n\n")
	if strings.Contains(review, "theme") {
		t.Errorf("theme is not due and is offered:\n%s", text)
	}
	if got := entryNames(page); !strings.HasSuffix(got, "colour ,export ") {
		t.Errorf("entries: %q", got)
	}
	over, err := StatusPage(src, "tooling", 100)
	if err != nil {
		t.Fatal(err)
	}
	if text := pageText(over); !strings.Contains(text, "9 front goals, over the limit of 7.") ||
		strings.Contains(text, "due for review") {
		t.Errorf("tooling:\n%s", text)
	}
	plain, err := StatusPage(PageSource{StateDir: src.StateDir, Items: tree(), Now: src.Now}, "people", 100)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(pageText(plain), "Review") {
		t.Errorf("an area with no ideas or paused items has a Review section:\n%s", pageText(plain))
	}
}

func TestTheReviewKeysPromoteKeepDropOrDoWhatIsRecommended(t *testing.T) {
	src := reviewSource(t)
	page, err := StatusPage(src, "people", 100)
	if err != nil {
		t.Fatal(err)
	}
	choose := func(item string) *PageView {
		v := NewPageView("people")
		v.SetPage(page)
		for v.chosen = 0; v.chosen < len(page.Entries) && page.Entries[v.chosen].Item != item; v.chosen++ {
		}
		return v
	}
	for _, c := range []struct {
		item, key string
		args      []string
	}{
		{"export", "p", []string{"promote", "--", "export"}},
		{"export", "l", []string{"keep", "--", "export"}},
		{"export", "y", []string{"keep", "--", "export"}},
		{"colour", "y", []string{"drop", "--in-list", "--", "colour", "kept twice without being promoted"}},
	} {
		v := choose(c.item)
		if a := v.Key(c.key); a != PageRun || !slices.Equal(v.Request().Args, c.args) || v.Request().Tell {
			t.Errorf("%s %s: %v %q", c.item, c.key, a, v.Request().Args)
		}
		if v.Request().Done == "" {
			t.Errorf("%s %s: no notice for when it is done", c.item, c.key)
		}
	}
	// export has a bay: x goes to the list's close, which names the bay.
	v := choose("export")
	if a := v.Key("x"); a != PageClose || v.Request().Item != "export" {
		t.Errorf("x on an item with a bay: %v %q", a, v.Request().Item)
	}
	v = choose("colour")
	if a := v.Key("x"); a != PageNone {
		t.Fatalf("x: %v", a)
	}
	for _, k := range []string{"o", "l", "d"} {
		v.Key(k)
	}
	if a := v.Key("enter"); a != PageRun ||
		!slices.Equal(v.Request().Args, []string{"drop", "--in-list", "--", "colour", "old"}) {
		t.Errorf("x then a reason: %v %q", a, v.Request().Args)
	}
	// While a reason is typed, the item leaves the review elsewhere.
	v = choose("colour")
	v.Key("x")
	v.Key("n")
	v.SetPage(Page{})
	if !strings.Contains(v.notice, "colour left the review") {
		t.Errorf("notice: %q", v.notice)
	}
	// y on a recommendation to drop an item with a bay goes to the list too.
	items := parkedTree(src.Now)
	export := items["export"]
	export.Advice = &Advice{Action: "drop", Text: "superseded"}
	items["export"] = export
	src.Items = items
	page, err = StatusPage(src, "people", 100)
	if err != nil {
		t.Fatal(err)
	}
	if a := choose("export").Key("y"); a != PageClose {
		t.Errorf("y on a drop of an item with a bay: %v", a)
	}
	lines, _ := choose("export").Render(200, 40)
	if bar := lines[len(lines)-1].String(); !strings.Contains(bar, "y drop") || !strings.Contains(bar, "p promote") {
		t.Errorf("bar: %q", bar)
	}
}

func TestAStatusPageAsksTheListToCloseAnItemOnItsOwnRow(t *testing.T) {
	s := NewSidebar(tree())
	// sidebar has two bays; @ would end on its first bay's row, and % must
	// not, so that x's close is the item's and not a bay's.
	for _, key := range []string{"f12", "%", "s", "i", "d", "e", "b", "a", "r", "enter"} {
		s.Key(key)
	}
	if s.Current().Name != "sidebar" || s.closing != "sidebar" || s.pending != "x" {
		t.Errorf("on %q, closing %q, pending %q", s.Current().Name, s.closing, s.pending)
	}
	if !strings.Contains(strings.Join(s.details, "\n"), "bay/b8") {
		t.Errorf("the close does not name the bays: %q", s.details)
	}
}

func TestAPageRequestGivesUpALineBeingTypedInTheList(t *testing.T) {
	s := NewSidebar(tree())
	s.dropping, s.closing, s.following = true, "restart", "restart"
	for _, key := range []string{"f12", "%", "s", "i", "d", "e", "b", "a", "r", "enter"} {
		s.Key(key)
	}
	if s.dropping || s.following != "" || s.closing != "sidebar" || s.pending != "x" {
		t.Errorf("dropping %v, following %q, closing %q, pending %q", s.dropping, s.following, s.closing, s.pending)
	}
}

// landingTree is parkedTree with goals whose bays are built and wait for
// review: two in tooling, one of them under a goal, one closed, and one in
// people whose first bay is gone and whose second waits.
func landingTree(now time.Time) (map[string]Item, Facts) {
	items := parkedTree(now)
	set := func(name, bay string, extra ...string) {
		it := items[name]
		it.Sites = []Site{{"bay", bay}}
		for _, b := range extra {
			it.Sites = append(it.Sites, Site{"bay", b})
		}
		items[name] = it
	}
	set("g1", "bay/b41")
	set("g2", "bay/b42")
	items["deep"] = Item{Name: "deep", Kind: "goal", Parent: ptr("g0"), Status: "open", Level: "front",
		Sites: []Site{{"bay", "bay/b43"}}}
	items["shut"] = Item{Name: "shut", Kind: "goal", Parent: ptr("tooling"), Status: "closed",
		Sites: []Site{{"bay", "bay/b44"}}}
	set("export", "bay/b45", "bay/b46")
	f := Facts{
		States: map[string]string{"bay/b41": ReviewState, "bay/b42": "pr", "bay/b43": ReviewState,
			"bay/b44": ReviewState, "bay/b45": "building", "bay/b46": ReviewState},
		Missing: map[string]bool{"bay/b45": true},
	}
	return items, f
}

func TestAreaLoadsCountTheGoalsWaitingForTheAreasReview(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	items, f := landingTree(now)
	loads := AreaLoads(items, f, now)
	if got := loads["tooling"].Review; got != 2 {
		t.Errorf("tooling waits on %d, want 2 (g1 and deep)", got)
	}
	if got := loads["people"].Review; got != 1 {
		t.Errorf("people waits on %d, want 1 (export, by its first bay that exists)", got)
	}
	if got := strings.Join(WaitingToLand(items, f, "tooling"), ","); got != "deep,g1" {
		t.Errorf("waiting to land in tooling: %s", got)
	}
	if got := Stand(items["g1"], f); got.Mark != MarkOutside {
		t.Errorf("g1 marked %v, want waits on something outside", got.Mark)
	}
}

func TestAnAreaRowAndPageShowTheGoalsWaitingForTheAreasReview(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	items, f := landingTree(now)
	s := NewSidebar(items)
	s.now = func() time.Time { return now }
	s.rebuild()
	s.SetMissing(f.Missing)
	s.SetStates(f.States)
	if got := drawn(s)["tooling"]; !strings.Contains(got, " 9/7 "+LandMark+"2") {
		t.Errorf("tooling drawn as %q, want the limit then %s2", got, LandMark)
	}
	page, err := StatusPage(PageSource{StateDir: t.TempDir(), Items: items, Facts: f, Now: now}, "tooling", 100)
	if err != nil {
		t.Fatal(err)
	}
	if want := "2 goals built and waiting for this area to review and merge: deep and g1."; !strings.Contains(pageText(page), want) {
		t.Errorf("page lacks %q:\n%s", want, pageText(page))
	}
}
