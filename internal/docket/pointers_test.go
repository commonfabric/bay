package docket

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAMarkShowsThePointedEntryAsItIsNow(t *testing.T) {
	answered := "2026-12-14T10:00:00-08:00"
	long := strings.Repeat("word ", 30)
	items := map[string]Item{
		"portraits": {Name: "portraits", Aliases: []string{"images"}, Questions: []Question{
			{ID: "q1", Text: "Which size?"},
			{ID: "q2", Text: "Keep it?", Answered: &answered, Answer: "keep it for now",
				Chosen: &Option{Label: "a", Words: "keep it"}},
			{ID: "q3", Text: "Old?", Answered: &answered, Answer: "settled", Withdrawn: true},
			{ID: "q4", Text: "Long?", Answered: &answered, Answer: long},
		}},
	}
	from := Item{Name: "restart", PointsTo: []Pointer{
		{Item: "portraits", ID: "q1"}, {Item: "images", ID: "q2"}, {Item: "portraits", ID: "q3"},
		{Item: "portraits", ID: "q4"}}}
	names := itemNames(items)
	for _, tc := range []struct{ text, want string }{
		{"Waits on portraits q1.", "Waits on portraits q1 [open]."},
		{"See images q2", "See images q2 [answered 2026-12-14: (a) keep it]"},
		{"portraits q3 and portraits q1", "portraits q3 [withdrawn 2026-12-14: settled] and portraits q1 [open]"},
		// A name docket listed under the old name is marked under the name now too.
		{"images q2 is portraits q2", "images q2 [answered 2026-12-14: (a) keep it] is portraits q2 [answered 2026-12-14: (a) keep it]"},
		{"portraits\n  q1 and portraits  q1", "portraits\n  q1 [open] and portraits  q1 [open]"},
		// Only a pointer the item lists is marked, and only one that stands alone.
		{"portraits q9, xportraits q1, portraits q1-q2, portraits q10, portraits\n\nq1",
			"portraits q9, xportraits q1, portraits q1-q2, portraits q10, portraits\n\nq1"},
		{"portraits q4", "portraits q4 [answered 2026-12-14: " + strings.TrimSpace(long)[:79] + "…]"},
	} {
		if got := MarkPointers(tc.text, from, names); got != tc.want {
			t.Errorf("MarkPointers(%q)\n got %q\nwant %q", tc.text, got, tc.want)
		}
	}
	if got := MarkPointers("portraits q1", Item{Name: "other"}, names); got != "portraits q1" {
		t.Errorf("an item that points to nothing has its text marked: %q", got)
	}
}

func TestAStatusPageMarksThePointersInTheStateAndInAnEntry(t *testing.T) {
	dir := t.TempDir()
	answered := "2026-12-14T10:00:00-08:00"
	items := map[string]Item{
		"people": {Name: "people", Title: "People", Kind: "area", Status: "open", Level: "front",
			Order: []string{"restart"}},
		"images": {Name: "images", Title: "Images", Kind: "goal", Status: "open", Level: "front",
			Parent: ptr("people"), Questions: []Question{
				{ID: "q1", Text: "Which size?", Added: answered, Answered: &answered, Answer: "large"}}},
		"restart": {Name: "restart", Title: "Restart", Kind: "goal", Status: "open", Level: "front",
			Parent: ptr("people"), Work: "ready", PointsTo: []Pointer{{Item: "images", ID: "q1"}},
			Questions: []Question{{ID: "q1", Text: "Go on now that images q1 is settled?", Added: answered}}},
	}
	path := filepath.Join(dir, "items", "restart")
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	record := "# Restart\n\n## State\n\n2026-12-14: waits on images q1.\n"
	if err := os.WriteFile(filepath.Join(path, "record.md"), []byte(record), 0o644); err != nil {
		t.Fatal(err)
	}
	src := PageSource{StateDir: dir, Items: items, Now: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)}
	page, err := StatusPage(src, "restart", 200)
	if err != nil {
		t.Fatal(err)
	}
	text := pageText(page)
	for _, want := range []string{
		"waits on images q1 [answered 2026-12-14: large].",
		"Go on now that images q1 [answered 2026-12-14: large] is settled?",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the page lacks %q:\n%s", want, text)
		}
	}
	area, err := StatusPage(src, "people", 200)
	if err != nil {
		t.Fatal(err)
	}
	if want := "waits on images q1 [answered 2026-12-14: large]."; !strings.Contains(pageText(area), want) {
		t.Errorf("the area's line for restart lacks %q:\n%s", want, pageText(area))
	}
}
