package docket

import "testing"

// C names the first session out of quota in the row's bay, or in all of an
// item's bays on the item's row, and says so when there is none.
func TestSidebar_CarryOn(t *testing.T) {
	s := NewSidebar(map[string]Item{"work": {Name: "work", Kind: "goal", Status: "open", Level: "front",
		Sites: []Site{{Kind: "bay", Ref: "labs/b3"}, {Kind: "bay", Ref: "labs/b4"}}}})
	on := func(bay string) {
		t.Helper()
		for k, r := range s.Rows() {
			if r.Name != RootItem && !r.Desk && r.Bay == bay {
				s.cursor = k
				return
			}
		}
		t.Fatalf("no row with the bay %q in %+v", bay, s.Rows())
	}
	on("")
	if got := s.Key("C"); got != None || s.notice == "" {
		t.Errorf("with no session out of quota: action %v, notice %q", got, s.notice)
	}
	s.SetPanes(map[string][]PaneFacts{
		"labs/b3": {{Name: "agent"}},
		"labs/b4": {{Name: "review"}, {Name: "agent", OutOfQuota: "until 3pm (weekly limit)"}},
	})
	for _, bay := range []string{"", "labs/b4"} {
		on(bay)
		if got := s.Key("C"); got != CarryOn {
			t.Fatalf("on the row of %q: action = %v, want CarryOn", bay, got)
		}
		if got, want := s.CarryOnRequest(), (PaneRef{Bay: "labs/b4", Pane: "agent"}); got != want {
			t.Errorf("on the row of %q: request = %+v, want %+v", bay, got, want)
		}
	}
	on("labs/b3")
	if got := s.Key("C"); got != None {
		t.Errorf("on the row of a bay with quota: action = %v", got)
	}
}
