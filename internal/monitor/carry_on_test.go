package monitor

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/engine"
)

// A stopped pane is tried when it is first seen and again after
// carryOnRetry, and a pane that stops meanwhile is tried at once.
func TestCarryOnDue(t *testing.T) {
	m := &Monitor{}
	t0 := time.Unix(1_800_000_000, 0)
	one := engine.StoppedPane{Dock: "labs", Bay: "b1", Surface: "agent", Notice: t0}
	two := engine.StoppedPane{Dock: "labs", Bay: "b2", Surface: "agent", Notice: t0}
	for _, tc := range []struct {
		after time.Duration
		panes []engine.StoppedPane
		want  bool
	}{
		{0, nil, false},
		{0, []engine.StoppedPane{one}, true},
		{time.Minute, []engine.StoppedPane{one}, false},
		{2 * time.Minute, []engine.StoppedPane{one, two}, true},
		{3 * time.Minute, []engine.StoppedPane{one, two}, false},
		{carryOnRetry, []engine.StoppedPane{one, two}, true},
	} {
		if got := m.carryOnDue(tc.panes, t0.Add(tc.after)); got != tc.want {
			t.Errorf("after %s with %d panes: %v, want %v", tc.after, len(tc.panes), got, tc.want)
		}
	}
}

// The log says why stopped panes are not carried on when that changes.
func TestLogChange(t *testing.T) {
	var out strings.Builder
	m := &Monitor{log: &out}
	wait := errors.New("4 wait")
	for _, err := range []error{nil, wait, wait, nil, nil} {
		m.logChange(&m.carryOnHeld, "automatic carry-on", err)
	}
	if got := out.String(); strings.Count(got, "\n") != 2 || strings.Count(got, "automatic carry-on: 4 wait") != 1 || !strings.Contains(got, "works again") {
		t.Errorf("log = %q", got)
	}
}
