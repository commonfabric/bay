package docket

import (
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/manifest"
)

func startTree() (map[string]Item, StartFacts) {
	at := func(s string) *string { return &s }
	item := func(name, kind, parent string, sites ...Site) Item {
		i := Item{Name: name, Title: name, Kind: kind, Status: "open", Level: "front", Sites: sites}
		if parent != "" {
			i.Parent = at(parent)
		}
		return i
	}
	bay := func(ref string) Site { return Site{Kind: "bay", Ref: ref} }
	items := map[string]Item{}
	for _, i := range []Item{
		item("people", "area", ""),
		item("speed", "area", "people"),
		item("cache", "goal", "speed"),
		item("rules", "goal", "people", bay("loom/b1")),
		item("recommended", "goal", "people", Site{Kind: DockSite, Ref: "labs"}, Site{Kind: DockSite, Ref: "gone"}, Site{Kind: DockSite, Ref: "bay"}),
		item("again", "goal", "people", Site{Kind: DockSite, Ref: "labs"}),
		item("helped", "goal", "people", bay("loom/b2")),
		item("mixed", "area", ""),
		item("m1", "goal", "mixed", bay("loom/b3")),
		item("m2", "goal", "mixed", bay("labs/b1")),
		item("m3", "goal", "mixed"),
		item("loose", "area", ""),
		item("stray", "goal", "loose"),
	} {
		items[i.Name] = i
	}
	shut := item("shut", "goal", "people")
	shut.Status = "closed"
	items["shut"] = shut
	helped := items["helped"]
	helped.Helpers = map[string]bool{"loom/b2": true}
	items["helped"] = helped
	again := items["again"]
	again.Aliases = []string{"before"}
	items["again"] = again
	return items, StartFacts{
		Docks: []string{"loom", "labs", "bay"},
		Last:  map[string]ClosedBay{"before": {Dock: "bay", Branch: "left", used: 1}},
	}
}

func TestStartDocks(t *testing.T) {
	items, f := startTree()
	for name, want := range map[string]string{
		"cache":       "loom,labs,bay offered", // speed holds no bay; people's are in loom
		"speed":       "loom,labs,bay offered",
		"recommended": "labs,bay,loom offered", // a dock bay does not have is left out
		"again":       "bay,labs,loom offered", // the closed bay, under an old name, then the recommendation
		"m3":          "loom,labs,bay",
		"stray":       "loom,labs,bay",
	} {
		docks, offered := StartDocks(items, name, f)
		got := strings.Join(docks, ",")
		if offered {
			got += " offered"
		}
		if got != want {
			t.Errorf("%s: %s, want %s", name, got, want)
		}
	}
}

func TestStartFactsAreReadFromTheManifestAndTheArchive(t *testing.T) {
	closed := func(id, item, role, branch string, used int64) manifest.Bay {
		return manifest.Bay{ID: id, Item: item, Role: role, LastActive: used, Worktree: &manifest.WorktreeAttrs{Branch: branch}}
	}
	f := StartFactsFrom(
		&manifest.Manifest{Docks: []manifest.Dock{{Name: "loom", Path: "/x"}, {Name: "plain"}}},
		&manifest.Manifest{Docks: []manifest.Dock{
			{Name: "loom", Bays: []manifest.Bay{closed("b1", "a", "", "new", 9), closed("b2", "a", "review", "role", 10)}},
			{Name: "labs", Bays: []manifest.Bay{closed("b1", "a", "", "old", 3), closed("b2", "", "", "none", 20)}},
		}})
	if strings.Join(f.Docks, ",") != "loom" || len(f.Last) != 1 || f.Last["a"].Dock != "loom" || f.Last["a"].Branch != "new" {
		t.Errorf("facts = %+v", f)
	}
}

func TestStartRefusal(t *testing.T) {
	items, f := startTree()
	for name, want := range map[string]string{
		"cache": "", "people": "", "helped": "", "again": "",
		"rules": "already has a bay, loom/b1", "shut": "reopen it first",
		RootItem: "for an item", "nothing": "for an item",
	} {
		if got := StartRefusal(items, name, f); (want == "") != (got == "") || !strings.Contains(got, want) {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	if StartRefusal(items, "cache", StartFacts{}) == "" {
		t.Error("no dock was not refused")
	}
}

func startList(t *testing.T, name string) *Sidebar {
	t.Helper()
	items, f := startTree()
	s := NewSidebar(items)
	s.SetStartFacts(f)
	for k, r := range s.Rows() {
		if r.Name == name {
			s.cursor = k
			return s
		}
	}
	t.Fatalf("no row %s", name)
	return nil
}

func TestSAsksInWhichDockToStart(t *testing.T) {
	s := startList(t, "cache")
	if a := s.Key("S"); a != None {
		t.Fatalf("S: %v", a)
	}
	if q, ok := s.keyPrompt(); !ok || !strings.Contains(q.keys[1], "starts in loom") {
		t.Fatalf("prompt = %+v, %v", q, ok)
	}
	s.Key("tab")
	if a := s.Key("y"); a != StartSession || s.StartRequest() != (StartRequest{"cache", "labs", ""}) {
		t.Errorf("y: %v, %+v", a, s.StartRequest())
	}
	// With no dock to offer, y waits until Tab chooses one.
	s = startList(t, "stray")
	s.Key("S")
	if a := s.Key("y"); a != None {
		t.Errorf("y with no dock: %v", a)
	}
	s.Key("tab")
	if a := s.Key("y"); a != StartSession || s.StartRequest().Dock != "loom" {
		t.Errorf("y: %v, %+v", a, s.StartRequest())
	}
	// Any other key gives up, and does nothing else. So does a key that
	// the right side sends, which then acts.
	s = startList(t, "cache")
	was := s.cursor
	s.Key("S")
	if a := s.Key("k"); a != None || s.cursor != was {
		t.Errorf("k: %v", a)
	}
	s.Key("S")
	if a := s.Key("f6"); a != Show || s.cursor == was {
		t.Errorf("f6: %v", a)
	}
	if a := s.Key("y"); a != None {
		t.Errorf("y after the question was given up: %v", a)
	}
}

func TestSSaysWhyNothingCanBeStarted(t *testing.T) {
	s := startList(t, "rules")
	if a := s.Key("S"); a != None || !strings.Contains(s.Notice(), "already has a bay") || s.pending != "" {
		t.Errorf("%v, %q", a, s.Notice())
	}
	s.cursor = 0
	s.Key("S")
	if !strings.Contains(s.Notice(), "for an item") {
		t.Errorf("the desk: %q", s.Notice())
	}
}

func TestAClosedBaysBranchIsOfferedInItsDock(t *testing.T) {
	ask := func() *Sidebar {
		s := startList(t, "again")
		if a := s.Key("S"); a != CheckBranch || s.StartAsk().Branch != "left" || s.StartAsk().BranchDock != "bay" {
			t.Fatalf("S: %v, %+v", a, s.StartAsk())
		}
		return s
	}
	s := ask()
	s.BranchChecked(s.StartAsk(), true)
	q, _ := s.keyPrompt()
	if text := strings.Join(q.keys, " "); !strings.Contains(text, "m starts in bay on main b on left (not merged)") {
		t.Errorf("prompt = %s", text)
	}
	if a := s.Key("y"); a != None || s.pending != "S" {
		t.Errorf("y: %v", a)
	}
	if a := s.Key("b"); a != StartSession || s.StartRequest() != (StartRequest{"again", "bay", "left"}) {
		t.Errorf("b: %v, %+v", a, s.StartRequest())
	}
	s = ask()
	s.BranchChecked(s.StartAsk(), true)
	if a := s.Key("m"); a != StartSession || s.StartRequest() != (StartRequest{"again", "bay", ""}) {
		t.Errorf("m: %v, %+v", a, s.StartRequest())
	}
	// In another dock the branch cannot be chosen.
	s = ask()
	s.BranchChecked(s.StartAsk(), true)
	s.Key("tab")
	if a := s.Key("y"); a != StartSession || s.StartRequest() != (StartRequest{"again", "labs", ""}) {
		t.Errorf("y in another dock: %v, %+v", a, s.StartRequest())
	}
	// A merged branch is not offered.
	s = ask()
	s.BranchChecked(s.StartAsk(), false)
	if a := s.Key("y"); a != StartSession || s.StartRequest().Branch != "" {
		t.Errorf("merged: %v, %+v", a, s.StartRequest())
	}
	// A key pressed while the branch is checked gives the question up.
	s = ask()
	a := s.StartAsk()
	s.Key("k")
	s.Key("j")
	s.BranchChecked(a, true)
	if _, ok := s.keyPrompt(); ok {
		t.Error("the prompt opened after other keys")
	}
}

func TestAStatusPageStartsASessionThroughTheList(t *testing.T) {
	items, f := startTree()
	v := NewPageView("cache")
	v.SetPage(Page{Start: NewStartAsk(items, "cache", f)})
	v.Key("S")
	lines, _ := v.Render(100, 5)
	if bar := lines[4].String(); !strings.Contains(bar, "start a session for cache?") || !strings.Contains(bar, "starts in loom") {
		t.Errorf("bar = %q", bar)
	}
	v.SetPage(Page{Start: NewStartAsk(items, "cache", f)}) // the page is built again every two seconds
	if a := v.Key("y"); a != PageStart || v.Request().Start != (StartRequest{"cache", "loom", ""}) {
		t.Errorf("y: %v, %+v", a, v.Request())
	}
	v.SetPage(Page{NoStart: "rules already has a bay"})
	if a := v.Key("S"); a != PageNone || v.notice == "" {
		t.Errorf("refused: %v, %q", a, v.notice)
	}
	// With a branch, the page checks it first.
	v.SetPage(Page{Start: NewStartAsk(items, "again", f)})
	if a := v.Key("S"); a != PageCheck {
		t.Fatalf("S: %v", a)
	}
	v.BranchChecked(v.StartAsk(), true)
	if a := v.Key("b"); a != PageStart || v.Request().Start.Branch != "left" {
		t.Errorf("b: %v, %+v", a, v.Request())
	}
	// What the page sends is the list's to act on, even while it filters.
	s := startList(t, "cache")
	s.Key("F")
	send := func(words string) Action {
		s.Key("f12")
		s.Key("+")
		for _, r := range words {
			s.Key(string(r))
		}
		return s.Key("enter")
	}
	if a := send("again bay left"); a != StartSession || s.StartRequest() != (StartRequest{"again", "bay", "left"}) {
		t.Errorf("sent: %v, %+v", a, s.StartRequest())
	}
	if a := send("rules loom"); a != None || !strings.Contains(s.Notice(), "already has a bay") {
		t.Errorf("sent for an item with a bay: %v, %q", a, s.Notice())
	}
	if a := send("cache"); a != None || s.Notice() == "" {
		t.Errorf("sent without a dock: %v, %q", a, s.Notice())
	}
}

func TestTheKeysOfAStartPromptAndOfAnAnswerAreKeptApart(t *testing.T) {
	items, f := startTree()
	page := Page{
		Start:   NewStartAsk(items, "cache", f),
		Entries: []PageEntry{{Item: "cache", ID: "q1", Kind: KindQuestion, Recommended: "Use A"}},
	}
	v := NewPageView("cache")
	v.SetPage(page)
	v.Key("S")
	if a := v.Key("y"); a != PageStart || v.Request().Args != nil || v.Request().Tell {
		t.Errorf("y while S asks: %v, %+v", a, v.Request())
	}
	if a := v.Key("y"); a != PageRun || !v.Request().Tell || v.Request().Start != (StartRequest{}) {
		t.Errorf("y with no prompt: %v, %+v", a, v.Request())
	}
	v.Key("a")
	if a := v.Key("S"); a != PageNone || v.typed != "S" || v.starting != nil {
		t.Errorf("S in an answer: %v, %q", a, v.typed)
	}
	// An answer begun while a branch is checked gives the check up.
	v.Key("esc")
	page.Start.Branch = "left"
	v.SetPage(page)
	if a := v.Key("S"); a != PageCheck {
		t.Fatalf("S: %v", a)
	}
	v.Key("a")
	v.BranchChecked(v.StartAsk(), true)
	if v.typing != "answer" || v.starting != nil {
		t.Errorf("after the check: typing %q, prompt %v", v.typing, v.starting)
	}
}

func TestASessionIsShownOnlyWhileTheCursorIsOnItsRow(t *testing.T) {
	s := startList(t, "cache")
	if !s.CanShowStarted("cache") || s.CanShowStarted("rules") {
		t.Error("the cursor's row decides")
	}
	s.Key("m")
	if s.CanShowStarted("cache") {
		t.Error("shown while a prompt waits")
	}
}
