package docket

import (
	"reflect"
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
	helped.Roles = map[string]string{"loom/b2": "helper"}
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

func TestAnAreasUsualRepositoryAndAgentHoldBeneathIt(t *testing.T) {
	above := func(name string) *string { return &name }
	items := map[string]Item{
		"tools":  {Name: "tools", Kind: "area", Repo: "labs", Agent: "codex"},
		"view":   {Name: "view", Kind: "area", Parent: above("tools"), Agent: "opus"},
		"search": {Name: "search", Kind: "goal", Parent: above("view"), Sites: []Site{{Kind: "bay", Ref: "loom/b1"}}},
		"alone":  {Name: "alone", Kind: "goal"},
		"shut":   {Name: "shut", Kind: "area", Parent: above("tools"), Status: "closed", Repo: "loom", Agent: "opus"},
		"inside": {Name: "inside", Kind: "goal", Parent: above("shut")},
	}
	for name, want := range map[string][2]string{
		"tools": {"labs", "codex"}, "view": {"labs", "opus"}, "search": {"labs", "opus"}, "inside": {"labs", "codex"}, "alone": {"", ""}, "": {"", ""},
	} {
		agent, _ := UsualAgent(items, name)
		if got := [2]string{AreaDock(items, name), agent}; got != want {
			t.Errorf("%q: %v, want %v", name, got, want)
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
		"rules": "already has a bay, loom/b1", "shut": "R in the list reopens it",
		RootItem: "only an item", "nothing": "only an item",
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
	if a := s.Key("y"); a != StartSession || s.StartRequest() != (StartRequest{Item: "cache", Dock: "labs", Branch: ""}) {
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

func TestSGoesToTheLeadOfAnItemWithABay(t *testing.T) {
	s := startList(t, "rules")
	if a := s.Key("S"); a != StartSession || s.StartRequest() != (StartRequest{Item: "rules"}) {
		t.Errorf("S: %v, %+v", a, s.StartRequest())
	}
	if _, asks := s.keyPrompt(); asks {
		t.Error("S asks a question")
	}
	// A bay with a role holds no lead.
	s = startList(t, "helped")
	s.Key("S")
	if _, asks := s.keyPrompt(); !asks {
		t.Error("S does not ask in which dock to start the lead")
	}
	// The desk's session starts when it is shown, also when ! shows its page.
	s = startList(t, "rules")
	s.Key("!")
	if a := s.Key("S"); a != Window || s.AtWholeTree() {
		t.Errorf("S on the desk: %v", a)
	}
}

func TestSOnAClosedItemNamesTheKeyThatReopensIt(t *testing.T) {
	s := startList(t, "rules")
	shut := s.items["rules"]
	shut.Status = "closed"
	s.items["rules"] = shut
	s.rebuild()
	goTo(t, s, "rules")
	if a := s.Key("S"); a != None || !strings.Contains(s.Notice(), "R in the list reopens it") {
		t.Errorf("%v, %q", a, s.Notice())
	}
}

func TestGoToBay(t *testing.T) {
	s := startList(t, "rules")
	rules := s.items["rules"]
	rules.Sites = append(rules.Sites, Site{Kind: "bay", Ref: "loom/b9"})
	s.items["rules"] = rules
	s.rebuild()
	if !s.GoToBay("rules", "loom/b9") || s.Current().Name != "rules" || s.Shown().Bays[0] != "loom/b9" {
		t.Errorf("at %+v", s.Current())
	}
	// The cursor stays in the hotlist, also when the item's own row is hidden.
	s.SetHotlist([]string{"rules"})
	s.Key("1")
	s.folded["people"] = true
	s.rebuild()
	if !s.Current().HotRow || !s.GoToBay("rules", "loom/b1") || !s.Current().HotRow || s.Shown().Bays[0] != "loom/b1" {
		t.Errorf("in the hotlist: at %+v, shows %v", s.Current(), s.Shown().Bays)
	}
	s.GoToBay("rules", "loom/b9")
	if s.GoToBay("rules", "loom/b8") || s.Shown().Bays[0] != "loom/b9" {
		t.Errorf("a bay the item does not list changed what is shown to %+v", s.Shown())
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
	if a := s.Key("b"); a != StartSession || s.StartRequest() != (StartRequest{Item: "again", Dock: "bay", Branch: "left"}) {
		t.Errorf("b: %v, %+v", a, s.StartRequest())
	}
	s = ask()
	s.BranchChecked(s.StartAsk(), true)
	if a := s.Key("m"); a != StartSession || s.StartRequest() != (StartRequest{Item: "again", Dock: "bay", Branch: ""}) {
		t.Errorf("m: %v, %+v", a, s.StartRequest())
	}
	// In another dock the branch cannot be chosen.
	s = ask()
	s.BranchChecked(s.StartAsk(), true)
	s.Key("tab")
	if a := s.Key("y"); a != StartSession || s.StartRequest() != (StartRequest{Item: "again", Dock: "labs", Branch: ""}) {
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

func TestAStatusPageSaysWhenSInTheListStartsASession(t *testing.T) {
	items, f := startTree()
	src := PageSource{StateDir: t.TempDir(), Items: items, Start: f}
	for name, want := range map[string]string{
		"cache": "S in the list starts a session for it.",
		"speed": "S in the list starts one.",
		"rules": "",
		"shut":  "",
	} {
		page, err := StatusPage(src, name, 80)
		if err != nil {
			t.Fatal(err)
		}
		text := strings.Join(strings.Fields(pageText(page)), " ")
		if want == "" && strings.Contains(text, "S in the list") || !strings.Contains(text, want) {
			t.Errorf("%s: %s", name, text)
		}
		v := NewPageView(name)
		v.SetPage(page)
		v.Render(80, 10)
		was := *v
		if a := v.Key("S"); a != PageNone || !reflect.DeepEqual(*v, was) {
			t.Errorf("S on the page of %s: %v, %+v", name, a, *v)
		}
	}
}

// Neither a started session nor the prompt of S comes over what is being
// typed or asked.
func TestAStartWaitsForNoPrompt(t *testing.T) {
	for name, busy := range map[string]func(s *Sidebar){
		"a follow-up":     func(s *Sidebar) { s.following = "cache" },
		"a close":         func(s *Sidebar) { s.pending, s.closing = "x", "cache" },
		"a finished look": func(s *Sidebar) { s.AskFinish(Finish{Item: "cache", Bays: []FinishBay{{Ref: "labs/b1"}}}) },
	} {
		s := startList(t, "cache")
		s.startAsk = StartAsk{Item: "cache", Docks: []string{"labs"}, Offered: true}
		busy(s)
		pending := s.pending
		s.BranchChecked(s.startAsk, true)
		if s.CanShowStarted("cache") || s.starting != nil || s.pending != pending {
			t.Errorf("%s: %v %q", name, s.starting, s.pending)
		}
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
