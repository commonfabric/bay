package docket

import (
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/headless"
)

func runsOnlyList() *Sidebar {
	bay := func(ref string) []Site { return []Site{{Kind: "bay", Ref: ref}} }
	s := NewSidebar(map[string]Item{
		"tools":  {Name: "tools", Kind: "area", Status: "open"},
		"quiet":  {Name: "quiet", Kind: "area", Status: "open"},
		"leads":  {Name: "leads", Kind: "area", Status: "open", Sites: bay("labs/b9")},
		"works":  {Name: "works", Parent: ptr("tools"), Status: "open", Level: "front", Sites: bay("labs/b1")},
		"rounds": {Name: "rounds", Parent: ptr("tools"), Status: "open", Level: "front", Sites: bay("labs/b2")},
		"rests":  {Name: "rests", Parent: ptr("tools"), Status: "open", Level: "front", Sites: bay("labs/b3")},
		"later":  {Name: "later", Parent: ptr("tools"), Status: "open", Level: LevelPaused, Sites: bay("labs/b4")},
		"still":  {Name: "still", Parent: ptr("quiet"), Status: "open", Level: "front"},
	})
	s.SetRunning(map[string]bool{"labs/b1": true, "labs/b4": true, "labs/b9": true})
	now := time.Now()
	s.setReviews([]headless.Record{
		{Number: 1, Dock: "labs", BayID: "b2", State: headless.Waiting, Created: now},
		{Number: 2, Dock: "labs", BayID: "b3", State: headless.Done, Created: now, Ended: &now},
	}, now)
	return s
}

func listed(s *Sidebar, name string) bool { return s.rowNamed(name) >= 0 }

func TestWListsOnlyWhatRuns(t *testing.T) {
	s := runsOnlyList()
	s.folded["tools"] = true
	s.rebuild()
	pressKeys(s, "w")
	for _, name := range []string{"tools", "leads", "works", "rounds", "later"} {
		if !listed(s, name) {
			t.Errorf("%s is not listed: %s", name, names(s))
		}
	}
	for _, name := range []string{"quiet", "still", "rests"} {
		if listed(s, name) {
			t.Errorf("%s is listed: %s", name, names(s))
		}
	}
	if !strings.Contains(screen(t, s, 40, 20), "(running)") {
		t.Error("the foot does not say the mode")
	}
	// A busy agent counts before the list of what runs names it.
	s.SetBusy(map[string]bool{"labs/b3": true})
	if !listed(s, "rests") {
		t.Error("a busy item is not listed")
	}
	pressKeys(s, "a")
	if s.levels != 0 || s.Notice() == "" {
		t.Error("a changed the levels, which are not in use")
	}
	pressKeys(s, "w")
	if !listed(s, "quiet") || listed(s, "works") || listed(s, "later") {
		t.Errorf("w again does not bring the list back: %s", names(s))
	}
}

func TestWWithNothingRunningSaysSo(t *testing.T) {
	s := NewSidebar(map[string]Item{"one": {Name: "one", Status: "open"}})
	pressKeys(s, "w")
	if names(s) != DeskRow || !strings.Contains(s.Notice(), "no item") {
		t.Errorf("%s, %q", names(s), s.Notice())
	}
}

// The next key acts on the row the person sees the cursor on.
func TestWKeepsTheCursorsItemUntilTheCursorLeaves(t *testing.T) {
	s := runsOnlyList()
	pressKeys(s, "w")
	goTo(t, s, "works")
	s.SetRunning(map[string]bool{"labs/b4": true, "labs/b9": true})
	s.SetProblems(1)
	if s.Current().Name != "works" {
		t.Fatalf("the cursor went to %s", s.Current().Name)
	}
	pressKeys(s, "k")
	if listed(s, "works") || s.Current().Name == "works" {
		t.Errorf("works is still listed: %s", names(s))
	}
	// An item that does not run does not stay when w is pressed on it.
	pressKeys(s, "w")
	goTo(t, s, "works")
	pressKeys(s, "w")
	if listed(s, "works") {
		t.Errorf("works is listed: %s", names(s))
	}
}

func TestWAndTheHotlist(t *testing.T) {
	s := runsOnlyList()
	s.SetHotlist([]string{"rests", "works"})
	pressKeys(s, "w")
	if s.hotRowAt(1) >= 0 || s.hotRowAt(2) < 0 {
		t.Fatalf("the hotlist: %s", names(s))
	}
	pressKeys(s, "1")
	if s.Current().Name != "rests" || s.runsOnly {
		t.Errorf("1 went to %s", s.Current().Name)
	}
}

func TestAJumpToWhatDoesNotRunListsAll(t *testing.T) {
	s := runsOnlyList()
	s.SetMarks(map[string]string{"q": "still"})
	pressKeys(s, "w", "'", "q")
	if s.Current().Name != "still" || s.runsOnly || s.levels != 0 {
		t.Errorf("%s, %v, %d", s.Current().Name, s.runsOnly, s.levels)
	}
}
