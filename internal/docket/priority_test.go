package docket

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func priorityItems() map[string]Item {
	up := func(name string) *string { return &name }
	share := func(n float64) *float64 { return &n }
	items := map[string]Item{}
	for _, i := range []Item{
		{ID: "i1", Name: "tooling", Kind: "area", Place: "a", Share: share(20)},
		{ID: "i2", Name: "people", Kind: "area", Place: "b"},
		{ID: "i3", Name: "docket", Kind: "area", Place: "a", Parent: up("tooling")},
		{ID: "i4", Name: "done", Place: "a", Parent: up("docket"), Status: "closed"},
		{ID: "i5", Name: "first", Place: "b", Parent: up("docket")},
		{ID: "i6", Name: "second", Place: "c", Parent: up("docket"), Level: "paused", Aliases: []string{"before"}},
		{ID: "i7", Name: "own", Place: "d", Parent: up("docket"), Share: share(0)},
	} {
		if i.Status == "" {
			i.Status = "open"
		}
		if i.Level == "" {
			i.Level = "front"
		}
		items[i.Name] = i
	}
	return items
}

func TestPriorityGivesLevelPlaceShareAndParents(t *testing.T) {
	items := priorityItems()
	for _, name := range []string{"second", "before", "i6"} {
		p, err := PriorityOf(items, nil, name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if p.Item != "second" || p.ID != "i6" || p.Level != "paused" || p.Place != 2 || p.Siblings != 3 {
			t.Errorf("%s: %+v", name, p)
		}
		if p.Share == nil || *p.Share != 20 || p.ShareFrom != "tooling" {
			t.Errorf("%s: share %v from %q", name, p.Share, p.ShareFrom)
		}
		if !slices.Equal(p.Parents, []string{"docket", "tooling"}) {
			t.Errorf("%s: parents %v", name, p.Parents)
		}
	}
}

func TestPriorityUsesTheNearestShareAndNoneWhenNothingHasOne(t *testing.T) {
	items := priorityItems()
	if p, err := PriorityOf(items, nil, "own"); err != nil || p.Share == nil || *p.Share != 0 || p.ShareFrom != "own" {
		t.Errorf("an own share of 0: %+v, %v", p, err)
	}
	if p, err := PriorityOf(items, nil, "people"); err != nil || p.Share != nil || p.ShareFrom != "" || p.Place != 2 || p.Parents == nil {
		t.Errorf("no share: %+v, %v", p, err)
	}
}

func TestPriorityOfAClosedItemHasNoPlace(t *testing.T) {
	if p, err := PriorityOf(priorityItems(), nil, "done"); err != nil || p.Place != 0 || p.Siblings != 3 || p.Status != "closed" {
		t.Errorf("%+v, %v", p, err)
	}
}

func TestPriorityRefusesAnUnknownNameAMissingParentAndALoop(t *testing.T) {
	items := priorityItems()
	lost, loop := "lost", "second"
	items["orphan"] = Item{Name: "orphan", Status: "open", Parent: &lost}
	d := items["docket"]
	d.Parent = &loop
	items["docket"] = d
	for name, want := range map[string]string{"nothing": "no item named", "": "no item named", "orphan": "cannot be found", "second": "lead back"} {
		if _, err := PriorityOf(items, nil, name); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", name, err)
		}
	}
}

func TestNewItemsComeLastInPriorityTheOldestFirst(t *testing.T) {
	area := "area"
	items := map[string]Item{area: {Name: area, Kind: "area", Status: "open", Level: "front"}}
	for _, i := range []Item{
		{Name: "newer", Place: "1", Level: "front", Unplaced: before(1)},
		{Name: "older", Place: "2", Level: "front", Unplaced: before(5)},
		{Name: "first", Place: "3", Level: "front"},
		{Name: "idea", Place: "4", Level: "idea", Unplaced: before(9)},
		{Name: "last", Place: "5", Level: "front"},
	} {
		i.Parent, i.Status = &area, "open"
		items[i.Name] = i
	}
	names := func(list []Item) (out []string) {
		for _, i := range list {
			out = append(out, i.Name)
		}
		return out
	}
	if got := names(Children(items, nil, area)); !slices.Equal(got, []string{"newer", "older", "first", "idea", "last"}) {
		t.Errorf("the list: %v", got)
	}
	if got := names(ByPriority(items, nil, area)); !slices.Equal(got, []string{"first", "idea", "last", "older", "newer"}) {
		t.Errorf("by priority: %v", got)
	}
	for name, want := range map[string]Priority{"newer": {Place: 5, New: true}, "first": {Place: 1}, "idea": {Place: 2}} {
		if p, err := PriorityOf(items, nil, name); err != nil || p.Place != want.Place || p.New != want.New || p.Siblings != 5 {
			t.Errorf("%s: %+v, %v", name, p, err)
		}
	}
}

func TestANewItemIsReportedOnceAfterADay(t *testing.T) {
	front := func(unplaced string) Item { return Item{Status: "open", Level: "front", Unplaced: unplaced} }
	items := map[string]Item{
		"b-due": front(before(24)), "a-due": front(before(90)), "recent": front(before(23)), "placed": front(""),
		"told": front(before(50)), "new-again": front(before(30)),
		"idea": {Status: "open", Level: "idea", Unplaced: before(90)}, "closed": {Status: "closed", Level: "front", Unplaced: before(90)},
	}
	reports := map[string]SentReports{
		"told":      {Unplaced: movesNow.Add(-20 * time.Hour)},
		"new-again": {Unplaced: movesNow.Add(-40 * time.Hour)},
		"a-due":     {Unattended: movesNow},
	}
	if got := UnplacedDue(items, reports, movesNow); !slices.Equal(got, []string{"a-due", "b-due", "new-again"}) {
		t.Errorf("due: %v", got)
	}
}

// A report of an item's missing place says nothing of who moves the item.
func TestAReportOfAPlaceDoesNotCountAsMovingTheItem(t *testing.T) {
	dir := t.TempDir()
	items := map[string]Item{
		"area": {ID: "a1", Name: "area", Folder: "a1", Status: "open", Kind: "area"},
		"it":   {ID: "i1", Name: "it", Folder: "i1", Status: "open"},
	}
	write := func(folder, file, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, "items", folder), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "items", folder, file), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("i1", "sent-reports.jsonl", `{"event":"report","id":"r1","to":"a1","at":100,"unplaced":true}`+"\n")
	for _, handled := range []string{"", `{"event":"handled","id":"r1","item":"i1","at":200}` + "\n"} {
		write("a1", "reports.jsonl", handled)
		got, err := LoadSentReports(dir, items)
		if want := (SentReports{Unplaced: time.Unix(100, 0)}); err != nil || got["it"] != want {
			t.Errorf("handled %q: %+v, %v", handled, got["it"], err)
		}
	}
}

func TestBracketKeysPlaceANewItem(t *testing.T) {
	area := "area"
	items := map[string]Item{area: {Name: area, Kind: "area", Status: "open", Level: "front"}}
	for name, place := range map[string]string{"fresh": "1", "placed": "2"} {
		items[name] = Item{Name: name, Kind: "goal", Parent: &area, Status: "open", Level: "front", Place: place}
	}
	fresh := items["fresh"]
	fresh.Unplaced = before(1)
	items["fresh"] = fresh
	s := NewSidebar(items)
	on := func(name string) {
		t.Helper()
		if s.cursor = s.rowNamed(name); s.cursor < 0 {
			t.Fatalf("no row %s", name)
		}
	}
	for _, c := range []struct {
		row           string
		down          bool
		flag, sibling string
	}{
		{"fresh", false, "--first", ""},
		{"fresh", true, "--after", "placed"},
		{"placed", false, "--before", "fresh"},
	} {
		on(c.row)
		if got := s.reorder(c.down); got != MoveSibling {
			t.Fatalf("%s down %v: action %v", c.row, c.down, got)
		}
		if item, flag, sibling := s.SiblingRequest(); item != c.row || flag != c.flag || sibling != c.sibling {
			t.Errorf("%s down %v: %s %s %s", c.row, c.down, item, flag, sibling)
		}
	}
	on("placed")
	if got := s.reorder(true); got != None {
		t.Errorf("a placed item at the end: %v", got)
	}
	text := func(name string) (out string) {
		on(name)
		for _, span := range rowSpans(s.rows[s.cursor]) {
			out += span.Text
		}
		return out
	}
	if got := text("fresh"); !strings.HasSuffix(got, " fresh new") {
		t.Errorf("the row of a new item: %q", got)
	}
	if got := text("placed"); strings.Contains(got, "new") {
		t.Errorf("the row of a placed item: %q", got)
	}
}
