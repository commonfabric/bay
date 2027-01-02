package docket

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const summaryOfWorks = "For: the works.\nNow: a leak threatens the cellar.\nNext: a new roof.\nDecisions:\n1. leak q2 stops the water.\n2. pump t1, then pipe q1."

// summaryTree is a tree of areas with records: the root, works beneath it
// with the goals leak (and pump beneath that) and roof, and the area pipes
// beneath works with the goal pipe.
func summaryTree(t *testing.T) PageSource {
	t.Helper()
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.Local)
	dir := t.TempDir()
	under := func(name string) *string { return &name }
	goal := func(name, parent string, questions ...Question) Item {
		return Item{ID: "id-" + name, Folder: "id-" + name, Name: name, Title: "The " + name, Kind: "goal", Status: "open",
			Level: "front", Parent: under(parent), Questions: questions}
	}
	area := func(name string, parent *string) Item {
		return Item{ID: "id-" + name, Folder: "id-" + name, Name: name, Title: "The " + name, Kind: "area", Status: "open", Level: "front", Parent: parent}
	}
	root := area(RootItem, nil)
	items := map[string]Item{
		RootItem: root,
		"works":  area("works", nil),
		"pipes":  area("pipes", under("works")),
		"leak":   goal("leak", "works", Question{ID: "q1", Text: "Paint it?"}, Question{ID: "q2", Text: "Close the tap?"}),
		"pump":   goal("pump", "leak", Question{ID: "t1", Kind: KindTrial, Text: "Try the pump."}),
		"roof":   goal("roof", "works", Question{ID: "d1", Kind: KindDecision, Weight: "major", Text: "Slates."}),
		"pipe":   goal("pipe", "pipes", Question{ID: "q1", Text: "Copper?"}, Question{ID: "q2", Text: "Lead?"}),
	}
	src := PageSource{StateDir: dir, Items: items, Now: now}
	for name := range items {
		writeRecord(t, src, name, "## State\n\nstate of "+name+"\n")
	}
	return src
}

func writeRecord(t *testing.T, src PageSource, name, text string) {
	t.Helper()
	dir := ItemDir(src.StateDir, src.Items[name])
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "record.md"), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// summarize gives the area a summary written from the facts as they are now,
// and confirmed the given time ago.
func summarize(t *testing.T, src PageSource, area, text string, ago time.Duration) {
	t.Helper()
	facts, err := SummaryFactsOf(src.StateDir, src.Items, nil, area)
	if err != nil {
		t.Fatal(err)
	}
	at := src.Now.Add(-ago).Format(time.RFC3339)
	item := src.Items[area]
	item.Summary = &Summary{Written: at, Confirmed: at, Saw: facts}
	item.PointsTo = PointersIn(text, src.Items)
	src.Items[area] = item
	writeRecord(t, src, area, "## Summary\n\n"+text+"\n\n## State\n\nstate of "+area+"\n")
}

func change(src PageSource, name string, edit func(*Item)) {
	item := src.Items[name]
	item.Questions = slices.Clone(item.Questions)
	edit(&item)
	src.Items[name] = item
}

func changesOf(t *testing.T, src PageSource, area string) (changes, newer []string) {
	t.Helper()
	changes, newer, err := SummaryChanges(src.StateDir, src.Items, nil, area)
	if err != nil {
		t.Fatal(err)
	}
	return changes, newer
}

func TestASummaryIsOutOfDateWhenWhatItsWriterReadDiffers(t *testing.T) {
	closedAt := "2027-01-02T11:00:00-08:00"
	for _, c := range []struct {
		name    string
		edit    func(src PageSource)
		changes []string
		newer   []string
	}{
		{"nothing", func(PageSource) {}, nil, nil},
		{"a question, a trial and a major decision", func(src PageSource) {
			change(src, "roof", func(i *Item) {
				i.Questions = append(i.Questions, Question{ID: "q3"}, Question{ID: "t4", Kind: KindTrial}, Question{ID: "d5", Kind: KindDecision, Weight: "major"},
					Question{ID: "d6", Kind: KindDecision}, Question{ID: "d7", Kind: KindDecision, Weight: "minor"})
			})
		}, []string{"roof asks q3", "roof asks for the trial t4", "roof made the major decision d5"}, nil},
		{"an answer, and one of a goal beneath a goal", func(src PageSource) {
			change(src, "leak", func(i *Item) { i.Questions[1].Answered = &closedAt })
			change(src, "pump", func(i *Item) { i.Questions[0].Answered, i.Questions[0].Withdrawn = &closedAt, true })
		}, []string{"leak q2 was answered", "pump t1 was withdrawn"}, nil},
		{"a question asked and withdrawn", func(src PageSource) {
			change(src, "roof", func(i *Item) {
				i.Questions = append(i.Questions, Question{ID: "q3", Answered: &closedAt, Withdrawn: true})
			})
		}, nil, nil},
		{"closed, moved, new, paused and renamed items", func(src PageSource) {
			change(src, "roof", func(i *Item) { i.Status = "closed" })
			change(src, "pump", func(i *Item) { i.Parent = nil })
			change(src, "leak", func(i *Item) { i.Level = "paused" })
			src.Items["door"] = Item{ID: "id-door", Name: "door", Kind: "goal", Status: "open", Level: "front", Parent: src.Items["leak"].Parent}
			pipes := src.Items["pipes"]
			delete(src.Items, "pipes")
			pipes.Name = "tubes"
			src.Items["tubes"] = pipes
			change(src, "pipe", func(i *Item) { name := "tubes"; i.Parent = &name })
		}, []string{"door is new here", "leak is now at paused", "pump moved away", "roof closed"}, nil},
		{"a newer State, what is left, and a hold", func(src PageSource) {
			writeRecord(t, src, "roof", "## State\n\nslates are here, and more of them\n")
			left := "one wall"
			change(src, "leak", func(i *Item) { i.Remaining = &left })
			change(src, "pump", func(i *Item) { i.Holds = []Hold{{On: "a part"}} })
		}, nil, []string{"leak", "pump", "roof"}},
		{"an item beneath an area beneath", func(src PageSource) {
			change(src, "pipe", func(i *Item) { i.Questions = append(i.Questions, Question{ID: "q9"}) })
			writeRecord(t, src, "pipe", "## State\n\nsomething quite different\n")
		}, nil, nil},
		{"a first summary beneath", func(src PageSource) {
			summarize(t, src, "pipes", "For: pipes.\nNow: fine.\nNext: more.\nDecisions: none", 0)
		}, []string{"pipes has a new summary"}, nil},
	} {
		src := summaryTree(t)
		summarize(t, src, "works", summaryOfWorks, time.Hour)
		c.edit(src)
		changes, newer := changesOf(t, src, "works")
		if !slices.Equal(changes, c.changes) || !slices.Equal(newer, c.newer) {
			t.Errorf("%s: changes %q, newer %q\nwant %q, %q", c.name, changes, newer, c.changes, c.newer)
		}
	}
}

func TestOnlyNewWordsInASummaryBeneathMakeOneOutOfDate(t *testing.T) {
	src := summaryTree(t)
	const text = "For: pipes.\nNow: fine.\nNext: more.\nDecisions: none"
	summarize(t, src, "pipes", text, 5*time.Hour)
	summarize(t, src, "works", summaryOfWorks, time.Hour)
	change(src, "pipe", func(i *Item) { i.Questions = nil })
	summarize(t, src, "pipes", text, 0) // confirmed with the same words
	if changes, newer := changesOf(t, src, "works"); len(changes)+len(newer) > 0 {
		t.Errorf("the same words: %q, %q", changes, newer)
	}
	summarize(t, src, "pipes", strings.Replace(text, "fine", "bursting", 1), 0)
	if changes, _ := changesOf(t, src, "works"); !slices.Equal(changes, []string{"pipes has a new summary"}) {
		t.Errorf("new words: %q", changes)
	}
}

func TestSummariesDue(t *testing.T) {
	const text = "For: a.\nNow: b.\nNext: c.\nDecisions: none"
	asks := func(name string) func(PageSource) {
		return func(src PageSource) {
			change(src, name, func(i *Item) { i.Questions = append(i.Questions, Question{ID: "q9"}) })
		}
	}
	newState := func(src PageSource) { writeRecord(t, src, "roof", "## State\n\nanother, and a longer one\n") }
	set := func(name string, edit func(*Item)) func(PageSource) {
		return func(src PageSource) { change(src, name, edit) }
	}
	for _, c := range []struct {
		name  string
		age   time.Duration // of every summary; 0 for none
		edit  func(PageSource)
		asked map[string]time.Duration // how long ago
		want  []string
	}{
		{name: "none has a summary: the lowest first", want: []string{"pipes", "works", RootItem}},
		{name: "all are current", age: 48 * time.Hour},
		{name: "a question, and the summary is old enough", age: SummaryEvery, edit: asks("roof"), want: []string{"works"}},
		{name: "a question, and the summary is newer", age: SummaryEvery - time.Minute, edit: asks("roof")},
		{name: "a question, and the session was asked lately", age: 9 * time.Hour, edit: asks("roof"), asked: map[string]time.Duration{"works": SummaryEvery - time.Minute}},
		{name: "a question, and the session was asked long ago", age: 9 * time.Hour, edit: asks("roof"), asked: map[string]time.Duration{"works": SummaryEvery}, want: []string{"works"}},
		{name: "only a newer State, on a summary of some hours", age: 23 * time.Hour, edit: newState},
		{name: "only a newer State, on a summary of a day", age: SummaryQuietAfter, edit: newState, want: []string{"works"}},
		{name: "a question beneath an area beneath reaches that area alone", age: 9 * time.Hour, edit: asks("pipe"), want: []string{"pipes"}},
		{name: "an area waits for one beneath that was asked", age: 9 * time.Hour, edit: asks("roof"), asked: map[string]time.Duration{"pipes": SummaryWaitsBelow - time.Minute}},
		{name: "but not for more than an hour", age: 9 * time.Hour, edit: asks("roof"), asked: map[string]time.Duration{"pipes": SummaryWaitsBelow}, want: []string{"works"}},
		{name: "turned off", edit: set("works", func(i *Item) { i.SummaryOff = true }), want: []string{"pipes", RootItem}},
		{name: "not at the front, and what is beneath it", edit: set("works", func(i *Item) { i.Level = "back" }), want: []string{RootItem}},
		{name: "nothing open beneath", edit: set("pipe", func(i *Item) { i.Status = "closed" }), want: []string{"works", RootItem}},
	} {
		src := summaryTree(t)
		if c.age > 0 {
			for _, area := range []string{"pipes", "works", RootItem} {
				summarize(t, src, area, text, c.age)
			}
		}
		if c.edit != nil {
			c.edit(src)
		}
		asked := map[string]time.Time{}
		for area, ago := range c.asked {
			asked[area] = src.Now.Add(-ago)
		}
		due, err := SummariesDue(src.StateDir, src.Items, nil, asked, src.Now)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		var got []string
		for _, d := range due {
			got = append(got, d.Area)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: due %q, want %q", c.name, got, c.want)
		}
	}
}

func TestAnAreasPageBeginsWithItsSummaryAndShowsWhatThatRaises(t *testing.T) {
	src := summaryTree(t)
	change(src, "works", func(i *Item) { i.Questions = []Question{{ID: "q7", Text: "Who pays?"}} })
	summarize(t, src, "works", summaryOfWorks, 3*time.Hour)
	change(src, "roof", func(i *Item) { i.Questions = append(i.Questions, Question{ID: "q8", Text: "Chimney?"}) })
	page, err := StatusPage(src, "works", 160)
	if err != nil {
		t.Fatal(err)
	}
	text := pageText(page)
	if got, want := entryNames(page), "leak q2,pipe q1,works q7,pump t1"; got != want {
		t.Errorf("entries %q, want %q", got, want)
	}
	at := 0
	for _, want := range []string{"Summary, written 3h ago", "Now: a leak threatens the cellar.", "leak q2 [open] stops the water",
		"Out of date: roof asks q8.", "u asks for a new one now.", "Decide", "Close the tap?", "Try", "Not shown here",
		"Opened since the summary was written: roof q8.",
		"Not raised by this area's session: a question in leak; a question in pipes; a major decision in roof.",
		"From below", "State, whole", "state of works"} {
		i := strings.Index(text[at:], want)
		if i < 0 {
			t.Fatalf("no %q after what comes before it in:\n%s", want, text)
		}
		at += i
	}
	if strings.Contains(text, "Where this stands") || strings.Contains(text, "Paint it?") {
		t.Errorf("the page shows the State first, or an entry that is not raised:\n%s", text)
	}
	if !page.Area {
		t.Error("the page is not one of an area")
	}
}

func TestASummaryThatRaisesNothingDoesNotHideThatEntriesWait(t *testing.T) {
	src := summaryTree(t)
	summarize(t, src, "works", "For: a.\nNow: b.\nNext: c.\nDecisions: none", time.Hour)
	page, err := StatusPage(src, "works", 160)
	if err != nil {
		t.Fatal(err)
	}
	text := pageText(page)
	for _, want := range []string{`The summary raises no question. "Not shown here" counts 4.`,
		`The summary raises no major decision. "Not shown here" counts 1.`, `The summary raises no trial. "Not shown here" counts 1.`} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in:\n%s", want, text)
		}
	}
	for _, not := range []string{"No question waits", "Nothing decided without", "Nothing waits for you to try"} {
		if strings.Contains(text, not) {
			t.Errorf("%q is in:\n%s", not, text)
		}
	}
}

func TestAPageSaysThatASummaryWasAskedForUntilItIsThere(t *testing.T) {
	src := summaryTree(t)
	text := func() string {
		page, err := StatusPage(src, "works", 120)
		if err != nil {
			t.Fatal(err)
		}
		return pageText(page)
	}
	if got := text(); !strings.Contains(got, "No summary is written yet; u asks") || !strings.Contains(got, "Where this stands") {
		t.Errorf("without a summary:\n%s", got)
	}
	src.SummaryAsked = src.Now.Add(-10 * time.Minute)
	if got := text(); !strings.Contains(got, "asked for a new one at 11:50") {
		t.Errorf("asked, with none yet:\n%s", got)
	}
	summarize(t, src, "works", summaryOfWorks, time.Hour)
	if got := text(); !strings.Contains(got, "asked for a new one at 11:50") {
		t.Errorf("asked after the last one:\n%s", got)
	}
	summarize(t, src, "works", summaryOfWorks, time.Minute)
	if got := text(); strings.Contains(got, "asked for a new one") || strings.Contains(got, "Out of date") {
		t.Errorf("the new one is there:\n%s", got)
	}
}

func TestTheDesksPageCountsTheAlertsAboveItsSummary(t *testing.T) {
	src := summaryTree(t)
	summarize(t, src, "works", summaryOfWorks, time.Hour)
	change(src, RootItem, func(i *Item) { i.Questions = []Question{{ID: "a1", Kind: KindAlert, Text: "main fails"}} })
	summarize(t, src, RootItem, "For: all.\nNow: well.\nNext: more.\nDecisions: none", time.Hour)
	change(src, "roof", func(i *Item) { i.Questions = nil })
	page, err := StatusPage(src, RootItem, 120)
	if err != nil {
		t.Fatal(err)
	}
	text, at := pageText(page), 0
	for _, want := range []string{"1 alert is open", "Summary, written", "Now: well.", "Out of date beneath: the summary of works.", "Alerts", "main fails", "works: ", "a leak threatens the cellar"} {
		i := strings.Index(text[at:], want)
		if i < 0 {
			t.Fatalf("no %q after what comes before it in:\n%s", want, text)
		}
		at += i
	}
}

func TestASummaryReadingGivesNothingFurtherDown(t *testing.T) {
	src := summaryTree(t)
	writeRecord(t, src, "works", "## Purpose\n\nkeep it dry\n\n## State\n\nx\n")
	change(src, "roof", func(i *Item) { i.Level = "paused" })
	read := func() string {
		text, err := SummaryReading(src.StateDir, src.Items, nil, "works")
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	text := read()
	for _, want := range []string{"keep it dry", "It has none yet.", "### pipes: The pipes\nIt has no summary yet.\nState: state of pipes",
		"### leak: The leak\nState: state of leak", "- leak q2 (question): Close the tap?", "- pump t1 (trial): Try the pump.", "### roof (paused)", "- roof d1"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in:\n%s", want, text)
		}
	}
	summarize(t, src, "pipes", "For: pipes.\nNow: fine.\nNext: more.\nDecisions: pipe q1", 0)
	summarize(t, src, "works", summaryOfWorks, time.Hour)
	change(src, "leak", func(i *Item) { i.Level = "paused" })
	text = read()
	for _, want := range []string{"a new roof", "Changed since: leak is now at paused.", "Now: fine.", "pipe q1 [open]"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in:\n%s", want, text)
		}
	}
	for _, not := range []string{"Copper?", "Lead?", "state of pipe", "state of roof"} {
		if strings.Contains(text, not) {
			t.Errorf("%q is in:\n%s", not, text)
		}
	}
}

func TestUAsksForASummaryOnAnAreasPageAlone(t *testing.T) {
	v := NewPageView("works")
	v.SetPage(Page{Lines: []Line{{}}, Area: true})
	if got := v.Key("u"); got != PageSummary {
		t.Errorf("u on an area's page: %v", got)
	}
	v.SetPage(Page{Lines: []Line{{}}})
	if got := v.Key("u"); got != PageNone {
		t.Errorf("u on a goal's page: %v", got)
	}
}
