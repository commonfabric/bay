package cli

import (
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/engine"
)

func orderItem(name, parent, kind, level string) docket.Item {
	it := docket.Item{Name: name, Kind: kind, Status: "open", Level: level}
	if parent != "" {
		it.Parent = &parent
	}
	return it
}

// Recovery starts the docket area's session, then the other areas'
// sessions in tree order, the hotlist's items in hotlist order, the
// conversations that were working, the front items in tree order, the
// other items, and last the panes of bays with no item.
func TestStartOrder(t *testing.T) {
	items := map[string]docket.Item{}
	for _, it := range []docket.Item{
		orderItem("tooling", "", "area", "front"),
		orderItem("docket", "tooling", "area", "front"),
		orderItem("people", "", "area", "front"),
		orderItem("front-a", "people", "goal", "front"),
		orderItem("front-b", "tooling", "goal", "front"),
		orderItem("hot-1", "people", "goal", "front"),
		orderItem("hot-2", "people", "goal", "paused"),
		orderItem("idea", "people", "goal", "idea"),
		orderItem("busy", "people", "goal", "idea"),
	} {
		items[it.Name] = it
	}
	renamed := orderItem("front-c", "people", "goal", "front")
	renamed.Aliases = []string{"old-c"}
	items[renamed.Name] = renamed
	o := orderOf(items, []string{"tooling", "people"}, []string{"hot-2 bay/b3", "hot-1"})

	starts := []engine.Start{
		{Bay: "none"},
		{Bay: "none-busy", Working: true},
		{Bay: "idea", Item: "idea"},
		{Bay: "front-c", Item: "old-c"},
		{Bay: "front-a", Item: "front-a"},
		{Bay: "front-b", Item: "front-b"},
		{Bay: "busy", Item: "busy", Working: true},
		{Bay: "hot-1", Item: "hot-1"},
		{Bay: "hot-2", Item: "hot-2"},
		{Bay: "people", Item: "people"},
		{Bay: "tooling", Item: "tooling"},
		{Bay: "docket", Item: "docket"},
		{Bay: "gone", Item: "gone"},
	}
	o.sort(starts)
	var got []string
	for _, s := range starts {
		got = append(got, s.Bay)
	}
	want := "docket tooling people hot-2 hot-1 busy none-busy front-b front-a front-c idea gone none"
	if strings.Join(got, " ") != want {
		t.Errorf("order:\n got %s\nwant %s", strings.Join(got, " "), want)
	}
}

// A new item is at the top of the list, but nobody has said that it is the
// most important, so its agent starts after those of the placed items.
func TestStartOrderPutsNewItemsLast(t *testing.T) {
	fresh := orderItem("fresh", "area", "goal", "front")
	fresh.Place, fresh.Unplaced = "1", "2027-01-01T10:00:00+01:00"
	placed := orderItem("placed", "area", "goal", "front")
	placed.Place = "5"
	o := orderOf(map[string]docket.Item{"area": orderItem("area", "", "area", "front"), "fresh": fresh, "placed": placed}, nil, nil)
	starts := []engine.Start{{Item: "fresh"}, {Item: "placed"}}
	o.sort(starts)
	if starts[0].Item != "placed" {
		t.Errorf("order = %v", starts)
	}
}
