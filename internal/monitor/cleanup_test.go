package monitor

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/panes"
)

func TestCleanupRunsOneAtATimeAndNotTooOften(t *testing.T) {
	m := New(panes.Tmux(nil), "", "", "", 1)
	now := time.Now()
	m.dispatchCleanup(now) // none is set
	var runs atomic.Int32
	release, done := make(chan bool), make(chan bool)
	m.SetCleanup(func() { runs.Add(1); <-release; done <- true })
	m.dispatchCleanup(now)
	m.dispatchCleanup(now.Add(2 * CleanupInterval)) // the first still runs
	release <- true
	<-done
	for m.cleaning.Load() {
		time.Sleep(time.Millisecond)
	}
	m.dispatchCleanup(now.Add(CleanupInterval / 2)) // too soon
	m.dispatchCleanup(now.Add(CleanupInterval))
	release <- true
	<-done
	if runs.Load() != 2 {
		t.Errorf("%d runs", runs.Load())
	}
}
