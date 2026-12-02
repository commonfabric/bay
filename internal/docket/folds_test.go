package docket

import (
	"reflect"
	"testing"
)

func TestFoldsAreReadAndPutBack(t *testing.T) {
	s := NewSidebar(tree())
	if got := s.Folds(); len(got) != 0 {
		t.Fatalf("a new list has folds %v", got)
	}
	putCursor(t, s, "people")
	s.Key(" ")
	if got := s.Folds(); !reflect.DeepEqual(got, []string{"people"}) {
		t.Fatalf("after folding people: %v", got)
	}

	again := NewSidebar(tree())
	again.SetFolds(append(s.Folds(), "no-such-area"))
	putCursor(t, again, "people")
	if !again.Current().Folded {
		t.Errorf("people is not folded in the list that starts again")
	}
	for _, r := range again.Rows() {
		if r.Name == "restart" && !r.HotRow {
			t.Errorf("restart is listed under a folded area")
		}
	}
	putCursor(t, again, "tooling")
	if again.Current().Folded {
		t.Errorf("tooling is folded")
	}
}

func putCursor(t *testing.T, s *Sidebar, name string) {
	t.Helper()
	for k, r := range s.rows {
		if r.Name == name && !r.HotRow {
			s.cursor = k
			return
		}
	}
	t.Fatalf("no row %q", name)
}
