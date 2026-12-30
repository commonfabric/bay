package docket

import (
	"strings"
	"testing"
)

// The marks name the pane when a bay has several agent panes, and read as
// before when it has one.
func TestStandNamesThePane(t *testing.T) {
	bay := []Site{{"bay", "bay/b1"}}
	two := []Site{{"bay", "bay/b1"}, {"bay", "bay/b2"}}
	panes := func(p ...PaneFacts) map[string][]PaneFacts { return map[string][]PaneFacts{"bay/b1": p} }
	for _, c := range []struct {
		name  string
		item  Item
		facts Facts
		mark  Mark
		words string
	}{
		{"one agent pane that stopped", Item{Work: "running", Sites: bay},
			Facts{Waiting: map[string]bool{"bay/b1": true}, Panes: panes(PaneFacts{Name: "agent", Waiting: true})},
			MarkNeedsYou, "needs you: its session stopped and waits for input"},
		{"two agent panes, one stopped", Item{Work: "running", Sites: bay},
			Facts{States: map[string]string{"bay/b1": "building"}, Waiting: map[string]bool{"bay/b1": true},
				Panes: panes(PaneFacts{Name: "agent", State: "building"}, PaneFacts{Name: "review", Waiting: true})},
			MarkNeedsYou, "needs you: the session in pane review stopped and waits for input"},
		{"two agent panes, one judging", Item{Work: "running", Sites: bay},
			Facts{States: map[string]string{"bay/b1": "judging"},
				Panes: panes(PaneFacts{Name: "agent", State: "building"}, PaneFacts{Name: "review", State: "judging"})},
			MarkNeedsYou, "needs you: the session in pane review is 🐤 waiting for the person to judge the result"},
		{"a pane of one of two bays", Item{Work: "running", Sites: two},
			Facts{Waiting: map[string]bool{"bay/b1": true},
				Panes: panes(PaneFacts{Name: "agent"}, PaneFacts{Name: "review", Waiting: true})},
			MarkNeedsYou, "needs you: the session in bay/b1/review stopped and waits for input"},
		{"out of quota, in place of waiting", Item{Work: "running", Sites: bay},
			Facts{Waiting: map[string]bool{"bay/b1": true},
				Panes: panes(PaneFacts{Name: "agent", Waiting: true, OutOfQuota: "until 3pm (weekly limit)"})},
			MarkNeedsYou, "needs you: its session is out of quota until 3pm (weekly limit)"},
		{"out of quota, with no waiting mark", Item{Work: "running", Sites: bay},
			Facts{States: map[string]string{"bay/b1": "building"},
				Panes: panes(PaneFacts{Name: "agent", State: "building"}, PaneFacts{Name: "review", State: "building", OutOfQuota: "until 3pm (weekly limit)"})},
			MarkNeedsYou, "needs you: the session in pane review is out of quota until 3pm (weekly limit)"},
		{"a bell no pane is known to have rung", Item{Work: "running", Sites: bay},
			Facts{Waiting: map[string]bool{"bay/b1": true}, Panes: panes(PaneFacts{Name: "agent"}, PaneFacts{Name: "review"})},
			MarkNeedsYou, "needs you: its session stopped and waits for input"},
		{"a state set on the bay, with panes that set none", Item{Work: "running", Sites: bay},
			Facts{States: map[string]string{"bay/b1": "trying"}, Panes: panes(PaneFacts{Name: "agent"}, PaneFacts{Name: "review"})},
			MarkNeedsYou, "needs you: its session is ✋ waiting for the person to try something by hand"},
		// As on main: with one agent pane or none, a state that waits for
		// the person takes the place of "stopped and waits for input".
		{"a state set on the bay while its one agent pane waits", Item{Work: "running", Sites: bay},
			Facts{States: map[string]string{"bay/b1": "trying"}, Waiting: map[string]bool{"bay/b1": true},
				Panes: panes(PaneFacts{Name: "agent", Waiting: true})},
			MarkNeedsYou, "needs you: its session is ✋ waiting for the person to try something by hand"},
		{"the one pane trying, and a bell from another window", Item{Work: "running", Sites: bay},
			Facts{States: map[string]string{"bay/b1": "trying"}, Waiting: map[string]bool{"bay/b1": true},
				Panes: panes(PaneFacts{Name: "agent", State: "trying"})},
			MarkNeedsYou, "needs you: its session is ✋ waiting for the person to try something by hand"},
		{"no agent pane, a state and a waiting mark", Item{Work: "running", Sites: bay},
			Facts{States: map[string]string{"bay/b1": "trying"}, Waiting: map[string]bool{"bay/b1": true}},
			MarkNeedsYou, "needs you: its session is ✋ waiting for the person to try something by hand"},
		{"working, in a named pane", Item{Work: "running", Sites: bay},
			Facts{States: map[string]string{"bay/b1": "building"},
				Panes: panes(PaneFacts{Name: "agent", State: "pr"}, PaneFacts{Name: "review", State: "building"})},
			MarkWorking, "an agent is working: 🧱 building, in pane review"},
		{"a busy pane of two, the other in a PR", Item{Work: "running", Sites: bay},
			Facts{States: map[string]string{"bay/b1": "pr"}, Busy: map[string]bool{"bay/b1": true},
				Panes: panes(PaneFacts{Name: "agent", State: "pr"}, PaneFacts{Name: "review", Busy: true})},
			MarkWorking, "an agent is working: the agent in pane review is in the middle of a turn"},
		{"a busy pane of two in a PR", Item{Work: "running", Sites: bay},
			Facts{States: map[string]string{"bay/b1": "pr"}, Busy: map[string]bool{"bay/b1": true},
				Panes: panes(PaneFacts{Name: "agent", State: "pr", Busy: true}, PaneFacts{Name: "review"})},
			MarkWorking, "an agent is working: the agent in pane agent is in the middle of a turn; the pane's state is 🦚 looking after an open PR"},
		{"a busy pane of one of two bays", Item{Work: "running", Sites: two},
			Facts{States: map[string]string{"bay/b1": "pr"}, Busy: map[string]bool{"bay/b1": true},
				Panes: panes(PaneFacts{Name: "agent", State: "pr"}, PaneFacts{Name: "review", Busy: true})},
			MarkWorking, "an agent is working: the agent in bay/b1/review is in the middle of a turn"},
		{"a busy window that is no agent pane", Item{Work: "running", Sites: bay},
			Facts{States: map[string]string{"bay/b1": "pr"}, Busy: map[string]bool{"bay/b1": true},
				Panes: panes(PaneFacts{Name: "agent", State: "pr"}, PaneFacts{Name: "review"})},
			MarkWorking, "an agent is working: its agent is in the middle of a turn; the bay's state is 🦚 looking after an open PR"},
		{"working, in the only agent pane", Item{Work: "running", Sites: bay},
			Facts{States: map[string]string{"bay/b1": "building"}, Panes: panes(PaneFacts{Name: "agent", State: "building"})},
			MarkWorking, "an agent is working: 🧱 building"},
	} {
		got := Stand(c.item, c.facts)
		if got.Mark != c.mark || got.Words() != c.words {
			t.Errorf("%s: mark %v, %q\nwant mark %v, %q", c.name, got.Mark, got.Words(), c.mark, c.words)
		}
	}
}

// An item's page has a line for each agent pane of a bay that has several,
// and says on the bay's line when its only agent is out of quota.
func TestStatusPageNamesThePanes(t *testing.T) {
	src := statusState(t)
	src.Facts.Panes = map[string][]PaneFacts{"loom/b7": {
		{Name: "agent", State: "pr"},
		{Name: "review", Waiting: true},
		{Name: "helper", State: "building", OutOfQuota: "until Nov 6 at 2am (weekly limit)"},
	}}
	src.Facts.Waiting["loom/b7"] = true
	page, err := StatusPage(src, "restart", 200)
	if err != nil {
		t.Fatal(err)
	}
	want := `   loom/b7: 🦚 pr, looking after an open PR
     loom/b7/agent: 🦚 pr, looking after an open PR
     loom/b7/review: its agent has set no state; stopped and waits for input
     loom/b7/helper: 🧱 building, building; out of quota until Nov 6 at 2am (weekly limit)
`
	if text := pageText(page); !strings.Contains(text, want) {
		t.Errorf("the page lacks:\n%s\npage:\n%s", want, text)
	}

	// A busy pane says so on its own line, and the bay's line does not.
	src.Facts.Busy = map[string]bool{"loom/b7": true}
	src.Facts.Panes = map[string][]PaneFacts{"loom/b7": {{Name: "agent", State: "pr"}, {Name: "review", Busy: true}}}
	page, _ = StatusPage(src, "restart", 200)
	if text := pageText(page); strings.Contains(text, "looking after an open PR; its agent is in the middle of a turn") ||
		!strings.Contains(text, "     loom/b7/review: its agent has set no state; in the middle of a turn\n") {
		t.Errorf("a busy pane:\n%s", text)
	}
	src.Facts.Busy = nil

	// A bell that no pane is known to have rung is said of the bay.
	src.Facts.Panes = map[string][]PaneFacts{"loom/b7": {{Name: "agent"}, {Name: "review"}}}
	page, _ = StatusPage(src, "restart", 200)
	if text := pageText(page); !strings.Contains(text, "   loom/b7: 🦚 pr, looking after an open PR; its session stopped and waits for input\n") {
		t.Errorf("a bell no pane rang:\n%s", text)
	}

	src.Facts.Panes = map[string][]PaneFacts{"loom/b7": {{Name: "agent", Waiting: true, OutOfQuota: "until 3pm (weekly limit)"}}}
	page, _ = StatusPage(src, "restart", 200)
	if text := pageText(page); !strings.Contains(text, "   loom/b7: 🦚 pr, looking after an open PR; its session is out of quota until 3pm (weekly limit)\n") ||
		strings.Contains(text, "loom/b7/agent") {
		t.Errorf("one agent pane:\n%s", text)
	}
}

// An area's page says which pane of a child's bay waits, and that an
// agent is out of quota.
func TestAreaPageNamesThePane(t *testing.T) {
	src := statusState(t)
	sidebar := src.Items["sidebar"]
	sidebar.Questions = nil
	src.Items["sidebar"] = sidebar
	src.Facts.States["bay/b8"] = "trying"
	src.Facts.Panes = map[string][]PaneFacts{"bay/b8": {
		{Name: "agent", State: "trying"},
		{Name: "review", OutOfQuota: "until 3pm (weekly limit)"},
	}}
	page, _ := StatusPage(src, "tooling", 200)
	want := "▶ sidebar: its session is waiting for the person to try something by hand in bay/b8/agent and out of quota until 3pm (weekly limit) in bay/b8/review"
	if text := pageText(page); !strings.Contains(text, want) {
		t.Errorf("the page lacks %q:\n%s", want, text)
	}
}
