package docket

import (
	"strings"
	"testing"
)

// The tests in this file cover each way the row the list's cursor is on
// and what the right side shows could come apart.

func titleText(s *Sidebar) string {
	lines, _ := s.RenderLines(60, 20)
	return lines[len(lines)-2].String()
}

func TestAShowIsRecordedOnlyOnceTheRightSideShowsIt(t *testing.T) {
	s := NewSidebar(tree())
	toRow(s, "restart")
	// The list asks for tooling to be shown, and the caller has not yet
	// shown it: the list still knows the right side shows restart.
	if a := s.Key("j"); a != Show || s.Current().Name != "tooling" {
		t.Fatalf("j: %v on %s", a, s.Current().Name)
	}
	if s.Showing() != "restart" || s.ShowsOther() != "restart" {
		t.Errorf("before the show: showing %q, other %q", s.Showing(), s.ShowsOther())
	}
	s.Showed()
	if s.Showing() != "tooling" || s.ShowsOther() != "" {
		t.Errorf("after the show: showing %q, other %q", s.Showing(), s.ShowsOther())
	}
}

func TestTheTitleLineSaysWhenTheRightSideShowsAnotherRow(t *testing.T) {
	s := NewSidebar(tree())
	toRow(s, "restart")
	if got := titleText(s); strings.Contains(got, "right side shows") {
		t.Errorf("agreeing: %q", got)
	}
	// A filter moves the cursor and leaves the right side as it is.
	for _, key := range []string{"F", "s", "i", "d"} {
		s.Key(key)
	}
	if got := titleText(s); got != "right side shows restart" {
		t.Errorf("while a filter is typed: %q", got)
	}
	// The row the right side shows leaves the list on a reload.
	s = NewSidebar(tree())
	toRow(s, "restart")
	items := tree()
	gone := items["restart"]
	gone.Status, gone.Sites = "closed", nil
	items["restart"] = gone
	s.SetItems(items)
	if got := titleText(s); got != "right side shows restart" {
		t.Errorf("after restart left the list, on %s: %q", s.Current().Name, got)
	}
	// Showing the cursor's row ends it.
	s.Showed()
	if got := titleText(s); strings.Contains(got, "right side shows") {
		t.Errorf("after the show: %q", got)
	}
}

func TestTheHotlistsOwnRowDoesNotDisagree(t *testing.T) {
	s := NewSidebar(tree())
	s.SetHotlist([]string{"restart"})
	toRow(s, "restart")
	for !s.Current().HotHead {
		s.Key("k")
	}
	if other := s.ShowsOther(); other != "" {
		t.Errorf("on the hotlist's row: %q", other)
	}
}

func TestAFailedSwitchLeavesWhatTheViewKnowsItShows(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{recordTarget: true, "@7": true, "@9": true}, panes: 2, clients: "/dev/ttys9\n"}
	v := newFakeView(f)
	if _, err := v.Show(Row{Name: "restart", Bays: []string{"loom/b7"}}, false); err != nil {
		t.Fatal(err)
	}
	f.fail = map[string]bool{"switch-client": true}
	if _, err := v.Show(Row{Name: "other", Bays: []string{"loom/b9"}}, false); err == nil {
		t.Fatal("a failed switch gave no error")
	}
	if v.window != "@7" || v.last.row.Name != "restart" {
		t.Errorf("the view knows it shows %s %q", v.window, v.last.row.Name)
	}
}

func TestAFailureAfterTheSwitchIsANote(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{recordTarget: true, "@7": true}, panes: 2, clients: "/dev/ttys9\n"}
	v := newFakeView(f)
	f.fail = map[string]bool{"select-pane": true}
	note, err := v.Show(Row{Name: "restart", Bays: []string{"loom/b7"}}, true)
	if err != nil || !strings.Contains(note, "the keyboard stays where it is") {
		t.Errorf("note %q, err %v", note, err)
	}
	if v.window != "@7" {
		t.Errorf("the view knows it shows %q", v.window)
	}
}

func TestRestoreShowsTheRowAgainWhenTheRightSideChangedWindow(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{recordTarget: true, "@7": true}, panes: 2, clients: "/dev/ttys9\n"}
	v := newFakeView(f)
	if restored, _, _ := v.Restore(); restored {
		t.Error("restored before anything was shown")
	}
	if _, err := v.Show(Row{Name: "restart", Bays: []string{"loom/b7"}}, false); err != nil {
		t.Fatal(err)
	}
	if restored, _, err := v.Restore(); restored || err != nil {
		t.Errorf("restored while the right side shows the row: %v", err)
	}
	// The bay's window closes, and tmux shows the record window, which
	// holds another item's status page.
	f.active = "@record"
	f.calls = nil
	restored, _, err := v.Restore()
	if !restored || err != nil || f.active != "@7" {
		t.Errorf("restored %v, err %v, right side on %s: %v", restored, err, f.active, f.calls)
	}
	// The window is gone for good: the row's status page is shown.
	v.BayWindow = func(string) (string, bool) { return "", false }
	f.active = "@other"
	restored, note, err := v.Restore()
	if !restored || err != nil || f.active != "@record" || !strings.Contains(note, "has no window") {
		t.Errorf("restored %v, note %q, err %v, right side on %s", restored, note, err, f.active)
	}
	if f.ran("respawn-window -k -t "+recordTarget+" bay docket status restart") != 1 {
		t.Errorf("status page not shown: %v", f.calls)
	}
}

func TestAFailedRestoreIsReportedOnce(t *testing.T) {
	f := &fakeTmux{exists: map[string]bool{recordTarget: true, "@7": true}, panes: 2, clients: "/dev/ttys9\n"}
	v := newFakeView(f)
	if _, err := v.Show(Row{Name: "restart", Bays: []string{"loom/b7"}}, false); err != nil {
		t.Fatal(err)
	}
	f.active = "@record"
	f.fail = map[string]bool{"switch-client": true}
	if restored, _, err := v.Restore(); !restored || err == nil {
		t.Fatalf("restored %v, err %v: the failed show is not reported", restored, err)
	}
	for tick := range 3 {
		if restored, _, err := v.Restore(); restored || err != nil {
			t.Errorf("tick %d after the failure: restored %v, err %v", tick, restored, err)
		}
	}
	// A show that succeeds lets Restore act again.
	f.fail = nil
	if _, err := v.Show(Row{Name: "restart", Bays: []string{"loom/b7"}}, false); err != nil {
		t.Fatal(err)
	}
	f.active = "@record"
	if restored, _, err := v.Restore(); !restored || err != nil || f.active != "@7" {
		t.Errorf("after a new show: restored %v, err %v, right side on %s", restored, err, f.active)
	}
}
