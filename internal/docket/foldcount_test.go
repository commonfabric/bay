package docket

import (
	"strings"
	"testing"
)

func TestAFoldedAreaShowsHowManyItemsItHides(t *testing.T) {
	s := NewSidebar(tree())
	text := func(name string) string {
		for _, r := range s.Rows() {
			if r.Name == name {
				return Line{Spans: rowSpans(r)}.String()
			}
		}
		t.Fatalf("no row %s", name)
		return ""
	}
	if got := text("tooling"); strings.Contains(got, "(") {
		t.Errorf("an unfolded area drawn as %q", got)
	}
	s.folded["tooling"], s.folded["people"] = true, true
	s.rebuild()
	// tooling holds one open item, with two bay rows that are not counted.
	if got := text("tooling"); !strings.Contains(got, "› tooling (1)") {
		t.Errorf("folded tooling drawn as %q", got)
	}
	// people holds one item at the front; the one at the back is not shown.
	if got := text("people"); !strings.Contains(got, "› people (1)") {
		t.Errorf("folded people drawn as %q", got)
	}
}
