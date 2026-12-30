package docket

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

var movesNow = time.Date(2026, 12, 30, 15, 0, 0, 0, time.Local)

// before is a time that many hours before movesNow, as docket writes it.
func before(hours int) string {
	return movesNow.Add(-time.Duration(hours) * time.Hour).Format(time.RFC3339)
}

func TestMoverIsAnAgentThePersonTheLeadOrAHold(t *testing.T) {
	bay := []Site{{Kind: "bay", Ref: "bay/b1"}}
	items := map[string]Item{
		"open":   {Name: "open", Status: "open", Aliases: []string{"was-open"}},
		"closed": {Name: "closed", Status: "closed", ClosedAt: before(1)},
	}
	day := func(days int) string { return movesNow.AddDate(0, 0, days).Format(time.DateOnly) }
	answered := before(5)
	for name, c := range map[string]struct {
		item  Item
		facts MoveFacts
		want  Mover
	}{
		"nothing":             {Item{Sites: bay}, MoveFacts{}, MoverNone},
		"work running":        {Item{Sites: bay, Work: "running"}, MoveFacts{}, MoverNone},
		"busy":                {Item{Sites: bay}, MoveFacts{Busy: map[string]bool{"bay/b1": true}}, MoverAgent},
		"another bay busy":    {Item{Sites: bay}, MoveFacts{Busy: map[string]bool{"bay/b2": true}}, MoverNone},
		"question":            {Item{Questions: []Question{{ID: "q1"}}}, MoveFacts{}, MoverPerson},
		"trial":               {Item{Questions: []Question{{ID: "t1", Kind: KindTrial}}}, MoveFacts{}, MoverPerson},
		"answered question":   {Item{Questions: []Question{{ID: "q1", Answered: &answered}}}, MoveFacts{}, MoverNone},
		"decision":            {Item{Questions: []Question{{ID: "d1", Kind: KindDecision}}}, MoveFacts{}, MoverNone},
		"report":              {Item{}, MoveFacts{Reports: map[string]SentReports{"it": {Waiting: true}}}, MoverLead},
		"handled report":      {Item{}, MoveFacts{Reports: map[string]SentReports{"it": {Handled: movesNow}}}, MoverNone},
		"hold on open item":   {Item{Holds: []Hold{{Item: "open", Added: before(24 * 30)}}}, MoveFacts{}, MoverOutside},
		"hold by old name":    {Item{Holds: []Hold{{Item: "was-open", Added: before(24 * 30)}}}, MoveFacts{}, MoverOutside},
		"hold on closed item": {Item{Holds: []Hold{{Item: "closed", Until: day(3), Added: before(2)}}}, MoveFacts{}, MoverNone},
		"later date":          {Item{Holds: []Hold{{Until: day(1), Added: before(24 * 30)}}}, MoveFacts{}, MoverOutside},
		"date come":           {Item{Holds: []Hold{{Until: day(0), Item: "open", Added: before(1)}}}, MoveFacts{}, MoverNone},
		"plain hold":          {Item{Holds: []Hold{{Added: before(24*7 - 1)}}}, MoveFacts{}, MoverOutside},
		"old plain hold":      {Item{Holds: []Hold{{Added: before(24*7 + 1)}}}, MoveFacts{}, MoverNone},
		"one of two holds":    {Item{Holds: []Hold{{Added: before(24 * 9)}, {Added: before(1)}}}, MoveFacts{}, MoverOutside},
		"hold on lost item":   {Item{Holds: []Hold{{Item: "lost", Added: before(24 * 8)}}}, MoveFacts{}, MoverNone},
	} {
		c.item.Name = "it"
		if got := MoverOf(c.item, items, c.facts, movesNow); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestUnattendedItemsAreOpenGoalsInFront(t *testing.T) {
	items := map[string]Item{RootItem: {Name: RootItem, Status: "open", Kind: "area", Level: "front"}}
	for name, i := range map[string]Item{
		"b-goal": {Kind: "goal", Level: "front", Status: "open"},
		"a-goal": {Kind: "goal", Level: "front", Status: "open"},
		"area":   {Kind: "area", Level: "front", Status: "open"},
		"paused": {Kind: "goal", Level: "paused", Status: "open"},
		"closed": {Kind: "goal", Level: "front", Status: "closed"},
	} {
		i.Name = name
		items[name] = i
	}
	got := UnattendedItems(items, MoveFacts{}, movesNow)
	if len(got) != 2 || got[0].Item != "a-goal" || got[1].Item != "b-goal" {
		t.Errorf("%+v", got)
	}
}

func TestAnUnattendedItemIsDueOnceUntilSomethingHappensOnIt(t *testing.T) {
	at := func(hours int) time.Time { return movesNow.Add(-time.Duration(hours) * time.Hour) }
	for name, c := range map[string]struct {
		updated string
		touch   Touch
		reports SentReports
		holds   []Hold
		since   time.Time
		due     bool
	}{
		"quiet for five hours":      {updated: before(5), since: at(5), due: true},
		"quiet for three hours":     {updated: before(3), since: at(3)},
		"an agent worked":           {updated: before(9), touch: Touch{Agent: at(2)}, since: at(2)},
		"the person typed":          {updated: before(9), touch: Touch{Person: at(1)}, since: at(1)},
		"a hold ran out":            {updated: before(24 * 9), holds: []Hold{{Added: before(24*7 + 1)}}, since: movesNow.AddDate(0, 0, -7).Add(-time.Hour).AddDate(0, 0, 7)},
		"a report was handled":      {updated: before(9), reports: SentReports{Handled: at(3)}, since: at(3)},
		"told, and only handled":    {updated: before(20), reports: SentReports{Unattended: at(15), Handled: at(10)}, since: at(10)},
		"told, then changed":        {updated: before(12), reports: SentReports{Unattended: at(15), Handled: at(10)}, since: at(10), due: true},
		"told, then changed lately": {updated: before(1), reports: SentReports{Unattended: at(15), Handled: at(10)}, since: at(1)},
	} {
		items := map[string]Item{"it": {Name: "it", Status: "open", Level: "front", Kind: "goal", Updated: c.updated,
			Holds: c.holds, Sites: []Site{{Kind: "bay", Ref: "bay/b1"}}}}
		got := UnattendedItems(items, MoveFacts{Touches: map[string]Touch{"bay/b1": c.touch},
			Reports: map[string]SentReports{"it": c.reports}}, movesNow)
		if len(got) != 1 || !got[0].Since.Equal(c.since) || got[0].Due(movesNow) != c.due {
			t.Errorf("%s: %+v, want since %s, due %v", name, got, c.since, c.due)
		}
	}
}

func TestSentReportsAreReadWithWhatBecameOfThem(t *testing.T) {
	state := t.TempDir()
	items := map[string]Item{}
	for _, i := range []Item{{ID: "aa", Name: "area"}, {ID: "cc", Name: "shut", Status: "closed"}, {ID: "g1", Name: "waits"}, {ID: "g2", Name: "told"}, {ID: "g3", Name: "to-shut"}, {ID: "g4", Name: "none"}} {
		if i.Status == "" {
			i.Status = "open"
		}
		i.Folder = i.ID
		items[i.Name] = i
	}
	for path, text := range map[string]string{
		"g1/sent-reports.jsonl": `{"event":"report","id":"r1","to":"aa","at":100}` + "\n" + `{"event":"report","id":"r2","to":"aa","at":200}` + "\n",
		"g2/sent-reports.jsonl": `{"event":"report","id":"r1","to":"aa","at":150,"unattended":true}` + "\n",
		"g3/sent-reports.jsonl": `{"event":"report","id":"r1","to":"cc","at":150}` + "\n",
		"aa/reports.jsonl":      `{"event":"handled","id":"r1","item":"g1","at":300}` + "\n" + `{"event":"handled","id":"r1","item":"g2","at":400}` + "\n",
	} {
		file := filepath.Join(state, "items", path)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := LoadSentReports(state, items)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]SentReports{
		"waits":   {Waiting: true, Handled: time.Unix(300, 0)},
		"told":    {Handled: time.Unix(400, 0), Unattended: time.Unix(150, 0)},
		"to-shut": {}, "none": {},
	} {
		if got[name] != want {
			t.Errorf("%s: %+v, want %+v", name, got[name], want)
		}
	}
}

func TestReportsGoToTheNearestOpenAreaAbove(t *testing.T) {
	up := func(name string) *string { return &name }
	items := map[string]Item{
		"top":    {Name: "top", Kind: "area", Status: "open"},
		"shut":   {Name: "shut", Kind: "area", Status: "closed", Parent: up("top")},
		"goal":   {Name: "goal", Kind: "goal", Status: "open", Parent: up("shut")},
		"deep":   {Name: "deep", Kind: "goal", Status: "open", Parent: up("goal")},
		"loose":  {Name: "loose", Kind: "goal", Status: "open"},
		"loop":   {Name: "loop", Kind: "goal", Status: "open", Parent: up("looped")},
		"looped": {Name: "looped", Kind: "goal", Status: "open", Parent: up("loop")},
	}
	for name, want := range map[string]string{"deep": "top", "goal": "top", "top": RootItem, "loose": RootItem, "loop": RootItem} {
		if got := ReportArea(items, name); got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
}
