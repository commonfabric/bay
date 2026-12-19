package running

import (
	"os"
	"strings"
	"testing"
	"time"
)

// Recovery reads the newest list made before the tmux server started, or
// the newest when every list is newer.
func TestForRecovery(t *testing.T) {
	dir := t.TempDir()
	if l, err := ForRecovery(dir, t0); l != nil || err != nil {
		t.Fatalf("no lists: %+v, %v", l, err)
	}
	for i := range 3 {
		if _, err := Save(dir, listAt(t0.Add(time.Duration(i)*Interval)), Keep); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		started time.Time
		want    time.Time
	}{
		{t0.Add(Interval + time.Minute), t0.Add(Interval)},
		{t0.Add(10 * Interval), t0.Add(2 * Interval)},
		{t0.Add(-time.Minute), t0.Add(2 * Interval)},
	} {
		l, err := ForRecovery(dir, c.started)
		if err != nil || l == nil || l.Made != c.want.UTC().Format(time.RFC3339) {
			t.Errorf("started %s: %+v, %v; want the list made %s", c.started, l, err, c.want)
		}
	}
}

// A list that cannot be read is passed over for the next older one, and
// the error names it.
func TestForRecovery_PassesOverAnUnreadableList(t *testing.T) {
	dir := t.TempDir()
	for i := range 2 {
		if _, err := Save(dir, listAt(t0.Add(time.Duration(i)*Interval)), Keep); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := SavedLists(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(saved[1].Path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := ForRecovery(dir, t0.Add(time.Hour))
	if l == nil || l.Made != t0.UTC().Format(time.RFC3339) || err == nil || !strings.Contains(err.Error(), saved[1].Path) {
		t.Errorf("got %+v, %v", l, err)
	}
	if err := os.WriteFile(saved[0].Path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if l, err := ForRecovery(dir, t0.Add(time.Hour)); l != nil || err == nil {
		t.Errorf("none readable: %+v, %v", l, err)
	}
}

func TestResumeArgs(t *testing.T) {
	for program, want := range map[string]string{Claude: "--resume x", Codex: "resume x", Antigravity: "--conversation x", "vim": ""} {
		if got := strings.Join(ResumeArgs(program, "x"), " "); got != want {
			t.Errorf("%s: %q, want %q", program, got, want)
		}
	}
}

func TestFind(t *testing.T) {
	l := &List{Panes: []Pane{{Dock: "d", Bay: "b1", Surface: "a"}, {Dock: "d", Bay: "b2", Surface: "a", PaneID: "%2"}}}
	if p := l.Find("d", "b2", "a"); p == nil || p.PaneID != "%2" {
		t.Errorf("Find: %+v", p)
	}
	if p := l.Find("d", "b3", "a"); p != nil {
		t.Errorf("Find of a missing pane: %+v", p)
	}
	var none *List
	if none.Find("d", "b1", "a") != nil {
		t.Error("a nil list found a pane")
	}
}
