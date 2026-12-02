package docket

import "testing"

func TestOnlyCapitalQLeavesTheView(t *testing.T) {
	s := NewSidebar(map[string]Item{"a": {Name: "a", Kind: "goal", Status: "open", Level: "front"}})
	if got := s.Key("q"); got == Quit {
		t.Error("q left the view")
	}
	if s.Notice() == "" {
		t.Error("q said nothing")
	}
	if got := s.Key("Q"); got != Quit {
		t.Errorf("Q returned %v, not Quit", got)
	}
}
