package manifest

import "testing"

func TestWorkState(t *testing.T) {
	bay := func(state string, panes ...Surface) *Bay { return &Bay{State: state, Surfaces: panes} }
	pane := func(id int, name, state string) Surface { return Surface{ID: id, Name: name, State: state} }
	cases := []struct {
		name          string
		bay           *Bay
		word, surface string
	}{
		{"no state", bay(""), "", ""},
		{"the bay's own state", bay("pr", pane(1, "agent", "")), "pr", ""},
		{"a pane's state takes the bay's place", bay("pr", pane(1, "agent", "done")), "done", "agent"},
		{"the person's move first", bay("", pane(1, "a", "building"), pane(2, "b", "judging")), "judging", "b"},
		{"an agent working before landing", bay("", pane(1, "a", "ci"), pane(2, "b", "main")), "main", "b"},
		{"outside before landing", bay("", pane(1, "a", "done"), pane(2, "b", "stacked")), "stacked", "b"},
		{"of equal rank, the lower surface ID", bay("", pane(7, "a", "pr"), pane(3, "b", "merged")), "merged", "b"},
	}
	for _, c := range cases {
		if word, surface := c.bay.WorkState(); word != c.word || surface != c.surface {
			t.Errorf("%s: (%q, %q), want (%q, %q)", c.name, word, surface, c.word, c.surface)
		}
	}
}

// Every state has a rank, so none is weaker than having no state.
func TestStateMarksAllRanked(t *testing.T) {
	for _, m := range StateMarks {
		if m.Rank == RankNone {
			t.Errorf("%s has no rank", m.Word)
		}
	}
}
