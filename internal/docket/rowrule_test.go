package docket

import (
	"strings"
	"testing"
)

func TestEachBayRowHasItsOwnMarkAndTheQuestionsItAsked(t *testing.T) {
	items := tree()
	sidebar := items["sidebar"]
	sidebar.Questions = []Question{{}, {Bay: "loom/b19"}, {Kind: KindTrial, Bay: "loom/b19"}}
	items["sidebar"] = sidebar
	s := NewSidebar(items)
	s.SetStates(map[string]string{"bay/b8": "building"})
	drawn := map[string]string{}
	for _, r := range s.Rows() {
		drawn[r.Name] = strings.TrimSpace(Line{Spans: rowSpans(r)}.String())
	}
	for name, want := range map[string]string{
		// The item's row counts every question and trial of the item.
		"sidebar":          "▶ sidebar ?2 " + TrialMark,
		"sidebar bay/b8":   "↳ ● bay/b8",
		"sidebar loom/b19": "↳ ▶ loom/b19 ?1 " + TrialMark,
	} {
		if drawn[name] != want {
			t.Errorf("row %s drawn as %q, want %q", name, drawn[name], want)
		}
	}
	for _, r := range s.Rows() {
		if r.Bay != "" && r.Waiting != (r.Bay == "loom/b19") {
			t.Errorf("bay row %s: Waiting = %v", r.Bay, r.Waiting)
		}
	}
}

func TestABayRowMarksFollowTheBaysOwnState(t *testing.T) {
	item := Item{Name: "x", Status: "open", Sites: []Site{{"bay", "d/b1"}}}
	for state, want := range map[string]Mark{
		"":         MarkIdle,
		"building": MarkWorking,
		"stacked":  MarkOutside,
		"review":   MarkOutside,
		"pr":       MarkLanding,
		"judging":  MarkNeedsYou,
	} {
		if got := StandBay(item, "d/b1", Facts{States: map[string]string{"d/b1": state}}); got.Mark != want {
			t.Errorf("state %q: mark %v, want %v", state, got.Mark, want)
		}
	}
	if got := StandBay(item, "d/b1", Facts{Waiting: map[string]bool{"d/b1": true}}); got.Mark != MarkNeedsYou {
		t.Errorf("a waiting session: mark %v", got.Mark)
	}
	for _, state := range []string{"", "pr", "ci", "merged", "review", "stacked"} {
		got := StandBay(item, "d/b1", Facts{States: map[string]string{"d/b1": state}, Busy: map[string]bool{"d/b1": true}})
		if got.Mark != MarkWorking || !strings.HasPrefix(got.Why, "its agent is in the middle of a turn") {
			t.Errorf("a busy agent in state %q: mark %v, %q", state, got.Mark, got.Why)
		}
	}
	busy := Facts{States: map[string]string{"d/b1": "building"}, Busy: map[string]bool{"d/b1": true}}
	if got := StandBay(item, "d/b1", busy); got.Why != stateMeaning("building") {
		t.Errorf("a busy agent that is building: %q", got.Why)
	}
	busy = Facts{States: map[string]string{"d/b1": "judging"}, Busy: map[string]bool{"d/b1": true}}
	if got := StandBay(item, "d/b1", busy); got.Mark != MarkNeedsYou {
		t.Errorf("a busy agent that is judging: mark %v", got.Mark)
	}
}

func TestABayRowOfAClosedItemShowsNoMark(t *testing.T) {
	r := Row{Name: "x d/b1", Bay: "d/b1", Label: "primary", Depth: 1}
	if got := strings.TrimSpace(Line{Spans: rowSpans(r)}.String()); got != "↳ primary" {
		t.Errorf("drawn as %q", got)
	}
}

func TestTheReminderIsDrawnWithWhatTheRowAsksBeforeTheAgeAndTheQualifiers(t *testing.T) {
	age, _ := AgeMark(1)
	r := Row{Name: "x", Mark: MarkIdle, Open: 1, Decisions: 2, Remind: 1, Wait: "3h", Age: 1, Level: "back"}
	want := "○ x ?1 +2 " + RemindMark + "3h " + age + " (back)"
	if got := (Line{Spans: rowSpans(r)}).String(); got != want {
		t.Errorf("drawn as %q, want %q", got, want)
	}
	area := Row{Name: "a", Area: true, Remind: 2, Wait: "5h"}
	if got := (Line{Spans: rowSpans(area)}).String(); got != FoldOpen+" a "+RemindMark+"5h" {
		t.Errorf("area drawn as %q", got)
	}
}

// The list redraws an item's row when the agent in its bay begins or ends
// a turn.
func TestTheListMarksAnItemWorkingWhileItsAgentIsBusy(t *testing.T) {
	s := NewSidebar(map[string]Item{"work": {Name: "work", Kind: "goal", Status: "open", Level: "front",
		Sites: []Site{{Kind: "bay", Ref: "labs/b3"}}}})
	s.SetStates(map[string]string{"labs/b3": "pr"})
	mark := func() Mark {
		t.Helper()
		for _, r := range s.Rows() {
			if r.Name == "work" {
				return r.Mark
			}
		}
		t.Fatalf("no row for the item in %+v", s.Rows())
		return MarkNoBay
	}
	if got := mark(); got != MarkLanding {
		t.Fatalf("in pr, with no busy agent: mark %v", got)
	}
	if !s.SetBusy(map[string]bool{"labs/b3": true}) || mark() != MarkWorking {
		t.Errorf("in pr, with a busy agent: mark %v", mark())
	}
	if s.SetBusy(map[string]bool{"labs/b3": true}) {
		t.Error("the same busy bays changed the list")
	}
	if !s.SetBusy(nil) || mark() != MarkLanding {
		t.Errorf("after the turn ends: mark %v", mark())
	}
}
