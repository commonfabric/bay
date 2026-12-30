package docket

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/headless"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/manifest/manifesttest"
)

// ofReview reports whether the row is one of the lines for rounds.
func ofReview(r Row) bool { return r.review.label.Text != "" }

func reviewTexts(s *Sidebar) []string {
	var texts []string
	for _, row := range s.Rows() {
		if ofReview(row) {
			texts = append(texts, Line{Spans: rowSpans(row)}.String())
		}
	}
	return texts
}

func TestReviewRowsFollowTheItemsBaysAndLeaveTheirMarksAlone(t *testing.T) {
	s := NewSidebar(tree())
	before := slices.Clone(s.Rows())
	now := time.Now()
	fourMinutesAgo := now.Add(-4 * time.Minute)
	twentyMinutesAgo := now.Add(-20 * time.Minute)
	fiftyMinutesAgo := now.Add(-50 * time.Minute)
	s.setReviews([]headless.Record{
		{Number: 9, Dock: "loom", BayID: "b19", State: headless.Failed, Ended: &fiftyMinutesAgo},
		{Number: 10, Dock: "bay", BayID: "b7", State: headless.Waiting, Created: fiftyMinutesAgo},
		{Number: 11, Dock: "loom", BayID: "b7", State: headless.Done, Ended: &twentyMinutesAgo},
		{Number: 12, Dock: "bay", BayID: "b8", Role: headless.Implement, State: headless.Running, Created: fiftyMinutesAgo, Started: &fourMinutesAgo},
	}, now)
	lines, _ := s.RenderLines(60, 15)
	var got []string
	for k, row := range s.Rows() {
		if !ofReview(row) {
			got = append(got, row.Name)
		} else {
			got = append(got, lines[k].String())
		}
	}
	want := []string{DeskRow, "people", "restart", "    r11 review done 20m ago", "tooling",
		"sidebar", "sidebar bay/b8", "sidebar loom/b19", "    r12 implement running 4m", "    r9 review failed 50m ago"}
	if !slices.Equal(got, want) {
		t.Errorf("rows = %q\nwant   %q", got, want)
	}
	for text, style := range map[string]string{"r11 review done": "dim", "r12 implement running": "", "r9 review failed": "blocking"} {
		found := false
		for _, line := range lines {
			found = found || slices.Contains(line.Spans, Span{"    " + text, style})
		}
		if !found {
			t.Errorf("%q has no %q span", text, style)
		}
	}
	if got := slices.DeleteFunc(slices.Clone(s.Rows()), ofReview); !reflect.DeepEqual(got, before) {
		t.Errorf("item and bay rows changed from %+v to %+v", before, got)
	}
}

func TestReviewRowsShowFiveRecentOrActiveReviewsWithAnOverflowCount(t *testing.T) {
	s := NewSidebar(tree())
	now := time.Now()
	old := now.Add(-2 * time.Hour)
	hourAgo := now.Add(-time.Hour)
	justUnder := hourAgo.Add(time.Second)
	broken := now.Add(-2 * time.Minute)
	records := []headless.Record{
		{Number: 1, Dock: "bay", BayID: "b8", State: headless.Running, Started: &old},
		{Number: 2, Dock: "loom", BayID: "b19", State: headless.Waiting, Created: old},
		{Number: 3, Dock: "bay", BayID: "b8", State: headless.Stopped, Ended: &justUnder},
		{Number: 4, Dock: "bay", BayID: "b8", State: headless.Done, Ended: &justUnder},
		{Number: 5, Dock: "loom", BayID: "b19", State: headless.Failed, Ended: &justUnder},
		{Number: 6, Dock: "bay", BayID: "b8", State: headless.Waiting, Created: old},
		{Number: 7, Dock: "loom", BayID: "b19", State: headless.BrokenOff, Started: &broken},
		{Number: 8, Dock: "bay", BayID: "b8", State: headless.Done, Ended: &hourAgo},
		{Number: 9, Dock: "loom", BayID: "b19", State: headless.Failed, Ended: &old},
		{Number: 10, Dock: "loom", BayID: "b19", State: headless.BrokenOff, Created: old},
	}
	s.setReviews(records, now)
	want := []string{"    r7 review broken off started 2m ago", "    r6 review waiting 2h", "    r5 review failed 59m ago",
		"    r4 review done 59m ago", "    r3 review stopped 59m ago", "    and 2 more"}
	if got := reviewTexts(s); !slices.Equal(got, want) {
		t.Errorf("reviews = %q\nwant      %q", got, want)
	}
	s.setReviews(records, now.Add(time.Second))
	want = []string{"    r7 review broken off started 2m ago", "    r6 review waiting 2h", "    r2 review waiting 2h", "    r1 review running 2h"}
	if got := reviewTexts(s); !slices.Equal(got, want) {
		t.Errorf("after expiration = %q\nwant               %q", got, want)
	}
}

func TestFoldingHidesReviewsOfTheAreaAndItsItems(t *testing.T) {
	items := tree()
	area := items["tooling"]
	area.Sites = []Site{{"bay", "bay/b9"}}
	items[area.Name] = area
	s := NewSidebar(items)
	now := time.Now()
	s.setReviews([]headless.Record{
		{Number: 1, Dock: "bay", BayID: "b9", State: headless.Waiting, Created: now},
		{Number: 2, Dock: "bay", BayID: "b8", State: headless.Waiting, Created: now},
	}, now)
	want := []string{"  r1 review waiting 0s", "    r2 review waiting 0s"}
	if got := reviewTexts(s); !slices.Equal(got, want) {
		t.Fatalf("unfolded = %q, want %q", got, want)
	}
	if !s.ReturnTo("tooling") {
		t.Fatal("tooling is missing")
	}
	s.Key(" ")
	if got := reviewTexts(s); len(got) != 0 {
		t.Errorf("folded = %q", got)
	}
	s.Key(" ")
	if got := reviewTexts(s); !slices.Equal(got, want) {
		t.Errorf("unfolded again = %q, want %q", got, want)
	}
}

func TestTheCursorMovesThroughRoundRows(t *testing.T) {
	items := tree()
	area := items["tooling"]
	area.Sites = []Site{{"bay", "bay/b9"}}
	items[area.Name] = area
	s := NewSidebar(items)
	now := time.Now()
	s.setReviews([]headless.Record{
		{Number: 1, Dock: "loom", BayID: "b7", State: headless.Waiting, Created: now},
		{Number: 2, Dock: "bay", BayID: "b9", State: headless.Waiting, Created: now},
		{Number: 3, Dock: "loom", BayID: "b19", State: headless.Waiting, Created: now},
	}, now)
	s.SetHotlist([]string{"restart", "sidebar"})
	if a := s.Key("2"); a != Show || !s.Current().HotRow || s.Current().Name != "sidebar" {
		t.Fatalf("2: action %v, row %+v", a, s.Current())
	}
	for _, c := range []struct{ key, row string }{
		{"1", "restart"}, {"n", "sidebar"}, {"o", "sidebar"}, {"G", "sidebar r3"}, {"n", "sidebar r3"},
		{"-", "sidebar"}, {"n", "sidebar"}, {"G", "sidebar r3"}, {"k", "sidebar loom/b19"}, {"n", "sidebar loom/b19"},
		{"K", hotHeadName}, {"J", "sidebar loom/b19"}, {"j", "sidebar r3"},
		{"1", "restart"}, {"o", "restart"}, {"j", "restart r1"}, {"n", "restart r1"}, {"-", "restart"},
		{"down", "restart r1"}, {"j", "tooling"}, {"j", "tooling r2"}, {"j", "sidebar"}, {"p", "sidebar"},
		{"r", "restart"},
	} {
		if row, _, _ := press(s, c.key); row != c.row {
			t.Fatalf("%q: on %q, want %q", c.key, row, c.row)
		}
	}
	if hits := s.searchHits("review waiting", s.levels); len(hits) != 0 {
		t.Errorf("review text matched search: %v", hits)
	}
	for _, key := range strings.Split("/sidebar", "") {
		s.Key(key)
	}
	s.Key("enter")
	s.Key("n")
	if got := s.Current().Name; got != "sidebar" {
		t.Errorf("search for sidebar reached %q", got)
	}
	s.RenderLines(60, 20)
	for k, row := range s.Rows() {
		if ofReview(row) {
			if a := s.Click(k, 4); a != Show || s.Current().Name != row.Name {
				t.Errorf("click on %q: action %v, cursor on %q", row.review.label.Text, a, s.Current().Name)
			}
		}
	}
}

// The keys that act on an item do nothing on a round's row but say so, and
// the row stays under the cursor as the round goes on.
func TestARoundRowIsShownAndHasNoItemKeys(t *testing.T) {
	s := NewSidebar(tree())
	now := time.Now()
	round := headless.Record{Number: 4, Dock: "loom", BayID: "b7", State: headless.Running, Created: now, Started: &now}
	s.setReviews([]headless.Record{round}, now)
	goTo(t, s, "restart")
	if row, a, _ := press(s, "j"); row != "restart r4" || a != Show || s.Shown().Round != "r4" {
		t.Fatalf("j: action %v, shows %+v", a, s.Shown())
	}
	s.Showed()
	if a := s.Key("enter"); a != ShowAndFocus {
		t.Errorf("enter: action %v", a)
	}
	for _, key := range strings.Split("x X S C > < R N m * d o [ ] s", " ") {
		if row, a, notice := press(s, key); row != "restart r4" || a != None || notice != roundRowNotice {
			t.Errorf("%q: on %q, action %v, notice %q", key, row, a, notice)
		}
	}
	for _, key := range []string{"f12", "m", "q"} {
		s.Key(key)
	}
	if len(s.Marks()) != 0 {
		t.Errorf("a round's row was marked: %v", s.Marks())
	}
	round.State, round.Ended = headless.Done, &now
	s.setReviews([]headless.Record{round}, now)
	if got := s.Current().Name; got != "restart r4" || s.ShowsOther() != "" {
		t.Errorf("after the round ended: on %q, right side shows %q", got, s.ShowsOther())
	}
	// A round that leaves the list takes the cursor to its item when the
	// list starts again.
	s = NewSidebar(tree())
	if !s.ReturnTo("restart r4") || s.Current().Name != "restart" {
		t.Errorf("returned to %q", s.Current().Name)
	}
}

func TestBayRowOfNamesTheRowThatShowsTheBaysWindow(t *testing.T) {
	sites := []Site{{Kind: "bay", Ref: "loom/b1"}, {Kind: "bay", Ref: "loom/b2"}}
	for _, c := range []struct{ name, kind, bay, want string }{
		{"restart", "", "loom/b2", "restart loom/b2"},
		{"people", "area", "loom/b1", "people"},
		{"people", "area", "loom/b2", ""},
		{RootItem, "", "loom/b1", ""},
	} {
		if got := bayRowOf(Item{Name: c.name, Kind: c.kind, Sites: sites}, c.bay); got != c.want {
			t.Errorf("%s, bay %s: %q, want %q", c.name, c.bay, got, c.want)
		}
	}
}

func TestTheRowThatCountsMoreRoundsIsPassedOver(t *testing.T) {
	s := NewSidebar(tree())
	now := time.Now()
	var records []headless.Record
	for n := 1; n <= maxReviewRows+1; n++ {
		records = append(records, headless.Record{Number: n, Dock: "loom", BayID: "b7", State: headless.Waiting, Created: now})
	}
	s.setReviews(records, now)
	goTo(t, s, "restart r2")
	if row, _, _ := press(s, "j"); row != "tooling" {
		t.Errorf("j from the last round shown: on %q", row)
	}
}

func TestCursorStaysInTheListWhenItsItemLeaves(t *testing.T) {
	items := tree()
	s := NewSidebar(items)
	now := time.Now()
	s.setReviews([]headless.Record{{Number: 1, Dock: "loom", BayID: "b7", State: headless.Waiting, Created: now}}, now)
	s.ReturnTo("sidebar")
	delete(items, "sidebar")
	delete(items, "tooling")
	s.SetItems(items)
	if got := s.Current().Name; got != "restart r1" {
		t.Errorf("cursor on %q after reload, want the last row, restart r1", got)
	}
}

func TestReviewReadErrorLeavesTheRestOfTheListAsBefore(t *testing.T) {
	stateDir := t.TempDir()
	itemDir := filepath.Join(stateDir, "items", "restart")
	if err := os.MkdirAll(itemDir, 0o755); err != nil {
		t.Fatal(err)
	}
	item := `{"name":"restart","kind":"goal","status":"open","sites":[{"kind":"bay","ref":"loom/b7"}]}`
	if err := os.WriteFile(filepath.Join(itemDir, "item.json"), []byte(item), 0o644); err != nil {
		t.Fatal(err)
	}
	bayDir := t.TempDir()
	manifestPath := filepath.Join(bayDir, "manifest.json")
	if err := manifesttest.Save(manifestPath, &manifest.Manifest{Version: manifest.CurrentVersion, Docks: []manifest.Dock{
		{Name: "loom", Bays: []manifest.Bay{{ID: "b2", Item: "restart"}}},
	}}); err != nil {
		t.Fatal(err)
	}
	items, err := LoadItemsWithBays(stateDir, manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	s := NewSidebar(items)
	s.ReturnTo("restart")
	before := slices.Clone(s.Rows())
	reviewDir := filepath.Join(bayDir, "headless", "reviews", "r1")
	if err := os.MkdirAll(reviewDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ended := time.Now()
	data, err := json.Marshal(headless.Record{Number: 1, Dock: "loom", BayID: "b2", State: headless.Done, Ended: &ended})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(reviewDir, "record.json")
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if !s.RefreshReviews(manifestPath) || len(reviewTexts(s)) != 1 {
		t.Fatalf("did not load the review next to the manifest: %q", reviewTexts(s))
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !s.RefreshReviews(manifestPath) || !reflect.DeepEqual(s.Rows(), before) || s.Current().Name != "restart" {
		t.Errorf("after the read error: rows %+v, cursor on %q", s.Rows(), s.Current().Name)
	}
	if s.RefreshReviews(manifestPath) {
		t.Error("a second read error reported a change")
	}
}

func TestReviewRowsFollowBayRowsThatShowTheirRole(t *testing.T) {
	items := tree()
	sidebar := items["sidebar"]
	sidebar.Roles = map[string]string{"bay/b8": "", "loom/b19": "review"}
	items[sidebar.Name] = sidebar
	s := NewSidebar(items)
	now := time.Now()
	s.setReviews([]headless.Record{
		{Number: 3, Dock: "loom", BayID: "b19", State: headless.Waiting, Created: now},
	}, now)
	lines, _ := s.RenderLines(60, 15)
	at := s.rowNamed("sidebar")
	if at < 0 {
		t.Fatal("sidebar is missing")
	}
	var got []string
	for _, line := range lines[at+1 : at+4] {
		got = append(got, strings.TrimSpace(line.String()))
	}
	want := []string{"↳ ● primary", "↳ ○ review", "r3 review waiting 0s"}
	if !slices.Equal(got, want) {
		t.Errorf("rows below sidebar = %q, want %q", got, want)
	}
}

func TestFoldedAreaCountLeavesOutReviews(t *testing.T) {
	s := NewSidebar(tree())
	if !s.ReturnTo("tooling") {
		t.Fatal("tooling is missing")
	}
	s.Key(" ")
	inside := func() int {
		for _, r := range s.Rows() {
			if r.Name == "tooling" && r.Area {
				return r.Inside
			}
		}
		t.Fatal("tooling row is missing")
		return 0
	}
	before := inside()
	now := time.Now()
	s.setReviews([]headless.Record{
		{Number: 1, Dock: "bay", BayID: "b8", State: headless.Waiting, Created: now},
	}, now)
	if got := inside(); got != before {
		t.Errorf("folded count with a review = %d, without = %d", got, before)
	}
}
