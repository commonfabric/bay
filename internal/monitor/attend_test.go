package monitor

import (
	"io"
	"testing"
	"time"
)

func TestAttendStartsAtOnceAndThenEachInterval(t *testing.T) {
	started := 0
	m := &Monitor{log: io.Discard}
	t0 := time.Unix(1_800_000_000, 0)
	m.dispatchAttendIfDue(t0) // nothing is set to start
	m.SetAttend(func() error { started++; return nil })
	for _, step := range []struct {
		after time.Duration
		want  int
	}{{0, 1}, {time.Minute, 1}, {AttendInterval, 2}, {AttendInterval + time.Minute, 2}} {
		if m.dispatchAttendIfDue(t0.Add(step.after)); started != step.want {
			t.Errorf("after %s: started %d times, want %d", step.after, started, step.want)
		}
	}
}
