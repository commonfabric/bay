package docket

import (
	"slices"
	"strings"
	"testing"
)

// headerText is the header as it looks: the shown tab in brackets, and the
// right end at the last column.
func headerText(h Header, width int) string {
	left, right := h.layout(width)
	var b strings.Builder
	for _, p := range left {
		if strings.HasPrefix(p.style, headerShown) {
			b.WriteString("[" + p.text + "]")
		} else {
			b.WriteString(p.text)
		}
	}
	if right != "" {
		b.WriteString(strings.Repeat(" ", width-partsWidth(left)-TextWidth(right)) + right)
	}
	return strings.TrimRight(b.String(), " ")
}

func TestTheHeaderGivesUpItsPartsInOrder(t *testing.T) {
	h := Header{Item: "collection-naming", Branch: "fix-names", PR: "494", Tabs: []HeaderTab{
		{Name: "labs", Shown: true}, {Name: "labs-reviewer", Waits: true}, {Name: "notes"}}}
	for _, c := range []struct {
		width int
		want  string
	}{
		{70, " collection-naming [ labs ] labs-reviewer ▶  notes      fix-names  #494"},
		{60, " collection-naming [ labs ] labs-reviewer ▶  notes       #494"},
		{50, " collection-naming [ labs ] labs-re… ▶  notes  #494"},
		{41, " collection-naming [ labs ] lab… ▶  not…"},
		{30, " collection-… [ labs ] lab… ▶ ›"},
		{22, " collection-… [ labs ]›"},
	} {
		if got := headerText(h, c.width); got != c.want {
			t.Errorf("width %d:\n got %q\nwant %q", c.width, got, c.want)
		}
	}
	// With the last tab shown, the first ones are left out.
	h.Tabs[0].Shown, h.Tabs[2].Shown = false, true
	if got, want := headerText(h, 24), " collection-… ‹[ notes ]"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	for width := range 100 {
		if left, right := h.layout(width); width > 22 && partsWidth(left)+TextWidth(right) > width {
			t.Errorf("width %d: the header is wider: %v %q", width, left, right)
		}
	}
}

func TestTheHeaderIsATmuxFormat(t *testing.T) {
	h := Header{Item: "a#b", PR: "7", Tabs: []HeaderTab{{Name: "50%", Shown: true}}}
	got := h.Format(60)
	for _, want := range []string{"a####b", "#[range=user|a]", " 50%%#[norange] ", "#[align=right]####7"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %q", want, got)
		}
	}
}

func TestTabsAreNamedByTheirWork(t *testing.T) {
	item := Item{Name: "x", Sites: []Site{{"bay", "labs/b1"}, {"bay", "labs/b2"}, {"bay", "loom/b3"}, {"bay", "bay/b4"}},
		Roles: map[string]string{"labs/b1": "", "labs/b2": "review", "loom/b3": "review", "bay/b4": ""}}
	if got, want := tabNames(item, nil), []string{"labs", "review", "review-2", "bay"}; !slices.Equal(got, want) {
		t.Errorf("names %v, want %v", got, want)
	}
	facts := map[string]TabFacts{"labs/b1": {Name: "fix-names"}, "labs/b2": {Name: "fix-names"}, "bay/b4": {Name: "keys"}}
	if got, want := tabNames(item, facts), []string{"fix-names", "fix-names-2", "review", "keys"}; !slices.Equal(got, want) {
		t.Errorf("names %v, want %v", got, want)
	}
}

func TestTheBranchIsShownWhenTheTabHasAnotherName(t *testing.T) {
	s := NewSidebar(tree())
	place(t, s, "sidebar")
	s.Showed()
	facts := map[string]TabFacts{"bay/b8": {Name: "fix", Branch: "fix", PR: "3"}, "loom/b19": {Name: "fix", Branch: "mike/fix"}}
	if h := s.Header("bay/b8", facts); h.Branch != "" || h.PR != "3" {
		t.Errorf("header %+v", h)
	}
	if h := s.Header("loom/b19", facts); h.Branch != "mike/fix" {
		t.Errorf("header %+v", h)
	}
}

func TestATabThatClosesLeavesItsItem(t *testing.T) {
	items := tree()
	before := len(items["sidebar"].BayRefs())
	left := WithoutBay(items, "bay/b8")
	if got := left["sidebar"].BayRefs(); !slices.Equal(got, []string{"loom/b19"}) {
		t.Errorf("tabs left: %v", got)
	}
	if got := len(items["sidebar"].BayRefs()); got != before {
		t.Errorf("the items given were changed: %d tabs, want %d", got, before)
	}
	s := NewSidebar(items)
	s.Key("f12")
	if a := s.Key("X"); a != TabClosing {
		t.Errorf("F12 X asks for %v, want TabClosing", a)
	}
}

func TestAClickOnATabShowsIt(t *testing.T) {
	s := NewSidebar(tree())
	facts := map[string]TabFacts{"loom/b19": {Branch: "fix", PR: "12"}}
	place(t, s, "sidebar")
	s.Showed()
	h := s.Header("bay/b8", facts)
	if h.Item != "sidebar" || len(h.Tabs) != 2 || !h.Tabs[0].Shown || h.Tabs[1].Shown || h.Branch != "" {
		t.Fatalf("header %+v", h)
	}
	// The click acts on the item shown, also when the cursor has moved on.
	place(t, s, "restart")
	s.Key("f12")
	s.Key("T")
	if a := s.Key("b"); a != ShowTab {
		t.Fatalf("the click asks for %v, want ShowTab", a)
	}
	if got := s.Shown(); got.Name != "sidebar" || !slices.Equal(got.Bays, []string{"loom/b19"}) {
		t.Errorf("the click shows %q %v", got.Name, got.Bays)
	}
	s.Showed()
	if h := s.Header("loom/b19", facts); !h.Tabs[1].Shown || h.Branch != "fix" || h.PR != "12" {
		t.Errorf("header %+v", h)
	}
	if got := s.Tabs()["sidebar"]; got != "loom/b19" {
		t.Errorf("the tab kept is %q", got)
	}
	// A letter with no tab does nothing.
	s.Key("f12")
	s.Key("T")
	if a := s.Key("c"); a != None {
		t.Errorf("a click past the tabs asks for %v", a)
	}
}

func TestOptionHAndLGoThroughTheTabs(t *testing.T) {
	s := NewSidebar(tree())
	place(t, s, "sidebar")
	s.Showed()
	press := func(key string) (Action, string) {
		s.Key("f12")
		s.Key("T")
		a := s.Key(key)
		if a == ShowTab {
			s.Showed()
			s.SetTabShown(true)
		}
		return a, s.Tabs()["sidebar"]
	}
	// From the status page the first press shows the tab shown last.
	s.SetTabShown(false)
	for _, c := range []struct {
		key    string
		action Action
		tab    string
		notice string
	}{
		{">", ShowTab, "bay/b8", ""},
		{">", ShowTab, "loom/b19", ""},
		{">", None, "loom/b19", "this is the last tab"},
		{"<", ShowTab, "bay/b8", ""},
		{"<", None, "bay/b8", "this is the first tab"},
	} {
		if a, tab := press(c.key); a != c.action || tab != c.tab || s.Notice() != c.notice {
			t.Errorf("%s: action %v, tab %s, notice %q; want %+v", c.key, a, tab, s.Notice(), c)
		}
	}
	place(t, s, "restart")
	s.Showed()
	if a, _ := press(">"); a != None || s.Notice() != "restart has one tab" {
		t.Errorf("an item with one tab: %v %q", a, s.Notice())
	}
	place(t, s, "people")
	s.Showed()
	if a, _ := press(">"); a != None || s.Notice() != "people has no tab" {
		t.Errorf("an area with no tab: %v %q", a, s.Notice())
	}
}

func TestTheTabBesideAClosedOne(t *testing.T) {
	items := tree()
	sidebar := items["sidebar"]
	sidebar.Sites = append(sidebar.Sites, Site{"bay", "loom/b20"})
	items["sidebar"] = sidebar
	s := NewSidebar(items)
	place(t, s, "sidebar")
	s.Showed()
	for ref, want := range map[string]string{"bay/b8": "loom/b19", "loom/b19": "loom/b20", "loom/b20": "loom/b19", "loom/b7": ""} {
		if got := s.TabBeside(ref); got != want {
			t.Errorf("beside %s: %q, want %q", ref, got, want)
		}
	}
	// The item no longer lists the tab that closed.
	s.SetMissing(map[string]bool{"loom/b19": true})
	if s.HasTab("loom/b19") || !s.HasTab("loom/b20") {
		t.Error("HasTab does not follow the bays that exist")
	}
	s.SetTab("loom/b19")
	if got := s.Shown().Bays[0]; got == "loom/b19" {
		t.Errorf("shows the closed tab")
	}
	s.SetTab("loom/b20")
	if got := s.Shown().Bays[0]; got != "loom/b20" {
		t.Errorf("shows %s, want loom/b20", got)
	}
}

// A tab whose bay has no window is the tab shown, so that the keys go on from
// it and act on it.
func TestATabWithNoWindowIsShown(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{statusTarget: true}, panes: 2, clients: "/dev/ttys9\n"}
	v := newFakeView(f)
	window := ""
	v.BayWindow = func(string) (string, bool) { return window, window != "" }
	v.BayDir = func(ref string) (string, bool) { return "/w/" + ref, true }
	s := NewSidebar(tree())
	place(t, s, "sidebar")
	if _, err := v.Show(s.Shown(), false); err != nil {
		t.Fatal(err)
	}
	s.Showed()
	s.SetTabShown(v.Tab() != "")
	if v.Tab() != "bay/b8" || f.ran("set-option -g @docket-bay-dir /w/bay/b8") != 1 {
		t.Fatalf("shows %q; calls %v", v.Tab(), f.calls)
	}
	if v.TabOpened() {
		t.Error("the tab has a window")
	}
	window = "@7"
	if !v.TabOpened() {
		t.Error("the tab's new window is not seen")
	}
	s.Key("f12")
	s.Key("T")
	if a := s.Key(">"); a != ShowTab || !slices.Equal(s.Shown().Bays, []string{"loom/b19"}) {
		t.Errorf("the next tab: %v, %v", a, s.Shown().Bays)
	}
}

// A key that opens something on an item's status page has the list show the
// item's last tab. While a tab shows, the list stays as it is.
func TestOpeningOnAStatusPageShowsTheLastTab(t *testing.T) {
	s := NewSidebar(tree())
	place(t, s, "sidebar")
	s.Showed()
	s.SetTab("loom/b19")
	s.SetTabShown(true)
	s.Key("f12")
	if a := s.Key("O"); a != None {
		t.Errorf("with a tab shown it asks for %v", a)
	}
	s.SetTabShown(false)
	s.Key("f12")
	if a := s.Key("O"); a != ShowTab || !slices.Equal(s.Shown().Bays, []string{"loom/b19"}) {
		t.Errorf("it asks for %v and shows %v", a, s.Shown().Bays)
	}
}
