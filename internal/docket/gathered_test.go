package docket

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// waiting makes the named item of closedTree one that closed with n
// decisions that wait, after any it has.
func waiting(items map[string]Item, name string, n int) {
	item := items[name]
	item.Status, item.Decisions = "closed", "wait"
	item.Questions = nil
	for k := range n {
		item.Questions = append(item.Questions, Question{ID: fmt.Sprintf("d%d", k+1), Kind: KindDecision,
			Text: fmt.Sprintf("chose %d of %s", k+1, name), Added: fmt.Sprintf("2026-11-2%dT10:00:00Z", k)})
	}
	items[name] = item
}

func rowText(t *testing.T, s *Sidebar, name string) (string, string) {
	t.Helper()
	goTo(t, s, name)
	text, style := "", ""
	for _, span := range rowSpans(s.Current()) {
		text += span.Text
		if strings.HasPrefix(span.Text, " +") {
			style = span.Style
		}
	}
	return text, style
}

func TestAClosedItemStaysListedUntilItsDecisionsAreDismissed(t *testing.T) {
	items := closedTree()
	waiting(items, "long", 2)
	waiting(items, "half", 1)
	s := NewSidebar(items)
	s.now = closedList().now
	if text, style := rowText(t, s, "long"); !strings.HasSuffix(text, "■ long  11-14 finished +2") || style != "ready" {
		t.Errorf("row %q, style %q", text, style)
	}
	if text, style := rowText(t, s, "half"); !strings.Contains(text, "⊡ half  closing") || !strings.HasSuffix(text, " +1") || style != "ready" {
		t.Errorf("row %q, style %q", text, style)
	}
	// "lately" closed with a decision before docket marked such items.
	if s.rowNamed("lately") >= 0 {
		t.Error("an item without the mark is listed")
	}
	if Stand(items["long"], Facts{}).Mark == MarkNeedsYou {
		t.Error("the item needs the person")
	}
	goTo(t, s, "long")
	if s.Key("x"); !strings.Contains(s.notice, "D on its page") {
		t.Errorf("x says %q", s.notice)
	}
	// c lists it among those closed lately, and it is dim there.
	s.Key("c")
	if _, style := rowText(t, s, "lately"); style != "dim" {
		t.Errorf("style %q", style)
	}
	s.Key("c")
	now := "2026-11-29T12:00:00Z"
	long := items["long"]
	long.Questions = slices.Clone(long.Questions)
	long.Questions[0].Answered, long.Questions[1].Answered = &now, &now
	items["long"] = long
	s.SetItems(items)
	if s.rowNamed("long") >= 0 {
		t.Error("the row stays when every decision is dismissed")
	}
}

func gatheredSource(t *testing.T) PageSource {
	t.Helper()
	items := closedTree()
	waiting(items, "long", 3)
	long := items["long"]
	long.Questions[1].Weight = "major"
	items["long"] = long
	restart := items["restart"]
	restart.Questions = []Question{{ID: "d7", Kind: KindDecision, Text: "Kept the name"}, {ID: "d8", Kind: KindDecision, Text: "small", Weight: "minor"}}
	items["restart"] = restart
	items[RootItem] = Item{Name: RootItem, Title: "Everything", Kind: "area", Status: "open",
		Questions: []Question{{ID: "d1", Kind: KindDecision, Text: "Of the root"}}}
	return PageSource{StateDir: t.TempDir(), Items: items, Now: testNow}
}

func TestThePageForTheWholeTreeGathersTheDecisionsOfEveryItem(t *testing.T) {
	src := gatheredSource(t)
	page, err := StatusPage(src, RootItem, 200)
	if err != nil {
		t.Fatal(err)
	}
	text := pageText(page)
	for _, want := range []string{
		"   4 decisions, not major, in 3 items, at the end of this page. A goes to the first.",
		"   Not counted here: 1 decision never dismissed, on 1 closed item that left the list",
		" Decided without you, in every item\n   ■ long (closed 11-14 finished): Long ago. 2 decisions.\n   long d1  decided without you",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in:\n%s", want, text)
		}
	}
	var got []string
	for _, e := range page.Entries {
		if e.Gathered {
			got = append(got, e.Item+" "+e.ID)
		}
	}
	if s := strings.Join(got, ","); s != "long d1,long d3,_root d1,restart d7" {
		t.Errorf("gathered %s", s)
	}
	// The major decision of the closed item is under Acknowledge, and no
	// entry is on the page twice.
	all := strings.Split(entryNames(page), ",")
	if !slices.Contains(all, "long d2") || strings.Index(text, "long d2") > strings.Index(text, "Decided without you, in every item") {
		t.Errorf("long d2 is not under Acknowledge:\n%s", text)
	}
	slices.Sort(all)
	if len(slices.Compact(slices.Clone(all))) != len(all) {
		t.Errorf("an entry is there twice: %v", all)
	}
	if lines := keysWithoutEntry(page); len(lines) > 0 {
		t.Errorf("keys without an entry: %v", lines)
	}
	// The page of an area does not gather them.
	area, err := StatusPage(src, "tooling", 200)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(pageText(area), "in every item") {
		t.Error("an area's page gathers the decisions")
	}
}

func TestAnItemUnderAClosedOneOrUnderNoneIsGathered(t *testing.T) {
	src := gatheredSource(t)
	q := []Question{{ID: "d1", Kind: KindDecision, Text: "x"}}
	src.Items["inner"] = Item{Name: "inner", Title: "Inner", Kind: "goal", Parent: ptr("lately"), Status: "open", Level: "back", Questions: q}
	src.Items["lost"] = Item{Name: "lost", Title: "Lost", Kind: "goal", Parent: ptr("nowhere"), Status: "open", Questions: q}
	page, err := StatusPage(src, RootItem, 80)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"inner d1", "lost d1"} {
		if n := strings.Count(","+entryNames(page)+",", ","+want+","); n != 1 {
			t.Errorf("%s is there %d times", want, n)
		}
	}
}

func TestThePageOfAClosedItemSaysWhatKeepsItListed(t *testing.T) {
	src := gatheredSource(t)
	waiting(src.Items, "half", 1)
	for name, want := range map[string]string{
		"long":   " Closed\n   It stays in the list until its 3 decisions are dismissed or reversed. Each is further down.",
		"half":   "It stays in the list until its decision is dismissed or reversed.",
		"lately": "Nothing of it is left",
	} {
		page, err := StatusPage(src, name, 200)
		if err != nil {
			t.Fatal(err)
		}
		if text := pageText(page); !strings.Contains(text, want) {
			t.Errorf("%s has no %q:\n%s", name, want, text)
		}
	}
}

func TestDDismissesTheDecisionsOfOneItemThatThePageShows(t *testing.T) {
	src := gatheredSource(t)
	page, err := StatusPage(src, RootItem, 80)
	if err != nil {
		t.Fatal(err)
	}
	v := NewPageView(RootItem)
	v.SetPage(page)
	v.Render(80, 20)
	v.Key("A")
	if e, _ := v.entry(); e.Item+" "+e.ID != "long d1" {
		t.Fatalf("A chose %s %s", e.Item, e.ID)
	}
	v.Key("j")
	if v.Key("D") != PageRun {
		t.Fatal("D runs nothing")
	}
	if args := strings.Join(v.Request().Args, " "); args != "dismiss long d1 d3" {
		t.Errorf("docket %s", args)
	}
	if done := v.Request().Done; done != "dismissed 2 decisions of long; 1 major left, d on each: d1, d3" {
		t.Errorf("notice %q", done)
	}
	// The next item's first decision is chosen when they have gone.
	now := "2026-11-29T12:00:00Z"
	long := src.Items["long"]
	long.Questions = slices.Clone(long.Questions)
	long.Questions[0].Answered, long.Questions[2].Answered = &now, &now
	src.Items["long"] = long
	if page, err = StatusPage(src, RootItem, 80); err != nil {
		t.Fatal(err)
	}
	v.SetPage(page)
	if e, _ := v.entry(); e.Item+" "+e.ID != "_root d1" {
		t.Errorf("then %s %s is chosen", e.Item, e.ID)
	}
	// On a major decision with no other, and with none chosen, D does nothing.
	for k, e := range page.Entries {
		if e.Major {
			v.show(k)
		}
	}
	if v.Key("D") != PageNone || !strings.Contains(v.notice, "only major") {
		t.Errorf("D on a major decision says %q", v.notice)
	}
	empty := NewPageView("restart")
	if empty.Key("D") != PageNone || empty.Key("A") != PageNone || !strings.Contains(empty.notice, "whole tree") {
		t.Errorf("A on an item's page says %q", empty.notice)
	}
}
