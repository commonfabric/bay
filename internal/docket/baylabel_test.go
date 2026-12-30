package docket

import (
	"strings"
	"testing"
)

func TestABaysRowShowsItsRole(t *testing.T) {
	items := tree()
	ApplyBayLinks(items, []BayLink{
		{Ref: "bay/b8", Item: "sidebar"},
		{Ref: "loom/b19", Item: "sidebar", Role: "review"},
		{Ref: "loom/b20", Item: "sidebar", Role: "client"},
		{Ref: "loom/b21", Item: "sidebar", Role: "client"},
	})
	s := NewSidebar(items)
	s.SetHotlist([]string{"sidebar loom/b19", "sidebar bay/b8"})
	want := map[string]string{
		"sidebar bay/b8":   "↳ ● primary",
		"sidebar loom/b19": "↳ ○ review",
		"sidebar loom/b20": "↳ ○ client loom/b20",
		"sidebar loom/b21": "↳ ○ client loom/b21",
	}
	hot := map[string]string{
		"sidebar bay/b8":   "↳ ● sidebar · primary",
		"sidebar loom/b19": "↳ ○ sidebar · review",
	}
	seen := 0
	for _, r := range s.Rows() {
		text := Line{Spans: rowSpans(r)}.String()
		w := want[r.Name]
		if r.HotRow {
			w = hot[r.Name]
		}
		if w == "" {
			continue
		}
		seen++
		if !strings.HasSuffix(strings.TrimSpace(text), w) && !strings.Contains(text, w+" ") || (!r.HotRow && strings.Contains(text, "·")) {
			t.Errorf("row %s (hotlist %v) drawn as %q, want %q", r.Name, r.HotRow, text, w)
		}
	}
	if seen != len(want)+len(hot) {
		t.Errorf("%d bay rows drawn, want %d", seen, len(want)+len(hot))
	}
}

func TestABayWithNoKnownRoleIsNamedByItsDockAndBay(t *testing.T) {
	item := Item{Name: "sidebar", Sites: []Site{{"bay", "bay/b8"}}}
	if got := item.BayLabel("bay/b8"); got != "bay/b8" {
		t.Errorf("label with no roles read: %q", got)
	}
	item.Roles = map[string]string{"bay/b8": ""}
	if got := item.BayLabel("loom/b19"); got != "loom/b19" {
		t.Errorf("label of a bay that is not in the roles: %q", got)
	}
	if got := item.BayLabel("bay/b8"); got != PrimaryRole {
		t.Errorf("label of the primary bay: %q", got)
	}
}
