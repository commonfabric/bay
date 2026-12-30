package docket

import (
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/manifest"
)

func typeKeys(s *Sidebar, text string) {
	for _, r := range text {
		s.Key(string(r))
	}
}

func TestSOnAnItemWithAPrimaryBayAsksForASecondSession(t *testing.T) {
	s := startList(t, "rules")
	if a := s.Key("S"); a != None || s.second == nil {
		t.Fatalf("S: %v, %q", a, s.Notice())
	}
	s.Key("enter") // an empty role is not taken
	if s.second == nil || s.second.chosen {
		t.Fatal("an empty role was taken")
	}
	typeKeys(s, "-Re view")
	if s.second.role != "eview" {
		t.Errorf("role = %q", s.second.role)
	}
	for range 5 {
		s.Key("backspace")
	}
	s.Key("tab")
	s.Key("enter")
	q, _ := s.keyPrompt()
	if text := strings.Join(q.keys, " "); !strings.Contains(text, "starts implementer in loom, default opening") {
		t.Errorf("prompt = %s", text)
	}
	s.Key("tab")
	if a := s.Key("y"); a != StartSession || s.StartRequest() != (StartRequest{Item: "rules", Dock: "labs", Role: "implementer"}) {
		t.Errorf("y: %v, %+v", a, s.StartRequest())
	}
	if s.second != nil {
		t.Error("the prompt still waits")
	}
}

func TestSecondSessionNamesTheBaysThatHaveItsRole(t *testing.T) {
	items, f := startTree()
	rules := items["rules"]
	rules.Sites = append(rules.Sites, Site{Kind: "bay", Ref: "loom/b9"}, Site{Kind: "bay", Ref: "labs/b8"})
	rules.Roles = map[string]string{"loom/b9": "review", "labs/b8": "review"}
	items["rules"] = rules
	// loom/b7 has the role on another item.
	f.Roles = map[string]string{"loom/b9": "review", "labs/b8": "review", "loom/b7": "review"}
	for role, want := range map[string]string{"review": "already review: labs/b8, loom/b9;", "helper": ""} {
		p := newSecondPrompt(items, "rules", f)
		for _, r := range role {
			p.key(string(r))
		}
		p.key("enter")
		text := strings.Join(p.question().keys, " ")
		if !strings.Contains(text, "starts "+role+" in loom") || !strings.Contains(text, want) ||
			strings.Contains(text, "already") != (want != "") {
			t.Errorf("%s: prompt = %s", role, text)
		}
	}
}

func TestStartFactsHoldTheRolesOfBays(t *testing.T) {
	m := &manifest.Manifest{Docks: []manifest.Dock{{Name: "loom", Path: "/r", Bays: []manifest.Bay{{ID: "b1"}, {ID: "b9", Role: "review"}}}}}
	f := StartFactsFrom(m, nil)
	if len(f.Roles) != 1 || f.Roles["loom/b9"] != "review" {
		t.Errorf("roles = %v", f.Roles)
	}
}

func TestSecondSessionIsGivenUp(t *testing.T) {
	for _, keys := range [][]string{{"esc"}, {"tab", "enter", "esc"}, {"tab", "enter", "k"}, {"f6"}, {"f12", "@", "esc"}, {"tab", "enter", "e", "esc"}} {
		s := startList(t, "rules")
		s.Key("S")
		for _, k := range keys {
			if a := s.Key(k); a == StartSession {
				t.Errorf("%v started a session", keys)
			}
		}
		if s.second != nil {
			t.Errorf("%v: the prompt still waits", keys)
		}
	}
}

func TestSecondSessionsOpeningIsEdited(t *testing.T) {
	ask := func() (*Sidebar, StartRequest) {
		s := startList(t, "rules")
		s.Key("S")
		typeKeys(s, "review")
		s.Key("enter")
		if a := s.Key("e"); a != EditOpening {
			t.Fatalf("e: %v", a)
		}
		return s, s.EditRequest()
	}
	s, r := ask()
	if a := s.Key("y"); a != None || s.second == nil {
		t.Errorf("y while the opening is edited: %v", a)
	}
	if !s.OpeningEdited(r, "/tmp/o", true) {
		t.Fatal("the opening was not used")
	}
	if a := s.Key("y"); a != StartSession || s.StartRequest().Opening != "/tmp/o" {
		t.Errorf("y: %v, %+v", a, s.StartRequest())
	}
	s, r = ask()
	if s.OpeningEdited(r, "", false) || s.second != nil {
		t.Error("a given-up edit did not give the prompt up")
	}
	s, r = ask()
	s.Key("esc")
	if s.OpeningEdited(r, "/tmp/o", true) {
		t.Error("an opening was used after the prompt was given up")
	}
}

func TestSecondSessionIsNotOfferedWithoutAPrimaryBay(t *testing.T) {
	items, f := startTree()
	for _, name := range []string{"helped", "cache", "shut", RootItem, "nothing"} {
		if newSecondPrompt(items, name, f) != nil {
			t.Errorf("offered for %s", name)
		}
	}
	if newSecondPrompt(items, "rules", StartFacts{}) != nil {
		t.Error("offered with no dock")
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
	if s.GoToBay("rules", "loom/b8") || s.Shown().Bays[0] != "loom/b9" {
		t.Errorf("a bay the item does not list changed what is shown to %+v", s.Shown())
	}
}

func TestSecondSessionIsNotOfferedOnAClosedItemOrTheDesk(t *testing.T) {
	items, f := startTree()
	shut := items["shut"]
	shut.Sites = []Site{{Kind: "bay", Ref: "loom/b4"}}
	items["shut"] = shut
	root := Item{Name: RootItem, Kind: "area", Status: "open", Sites: []Site{{Kind: "bay", Ref: "loom/b5"}}}
	items[RootItem] = root
	for _, name := range []string{"shut", RootItem} {
		if newSecondPrompt(items, name, f) != nil {
			t.Errorf("offered for %s", name)
		}
	}
}
