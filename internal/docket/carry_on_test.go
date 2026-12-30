package docket

import "testing"

// C names the first session out of quota in the row's bay, or in all of an
// item's bays on the item's row, and says so when there is none.
func TestSidebar_CarryOn(t *testing.T) {
	s := NewSidebar(map[string]Item{"work": {Name: "work", Kind: "goal", Status: "open", Level: "front",
		Sites: []Site{{Kind: "bay", Ref: "labs/b3"}, {Kind: "bay", Ref: "labs/b4"}}}})
	place(t, s, "work")
	if got := s.Key("C"); got != None || s.notice == "" {
		t.Errorf("with no session out of quota: action %v, notice %q", got, s.notice)
	}
	s.SetPanes(map[string][]PaneFacts{
		"labs/b3": {{Name: "agent"}},
		"labs/b4": {{Name: "review"}, {Name: "agent", OutOfQuota: "until 3pm (weekly limit)"}},
	})
	if got := s.Key("C"); got != CarryOn {
		t.Fatalf("action = %v, want CarryOn", got)
	}
	if got, want := s.CarryOnRequest(), (PaneRef{Bay: "labs/b4", Pane: "agent"}); got != want {
		t.Errorf("request = %+v, want %+v", got, want)
	}
}
