package docket

import (
	"slices"
	"strings"
	"testing"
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
