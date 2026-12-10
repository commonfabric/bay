package activity

import (
	"maps"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Typing follows which bays' windows the person types in. A terminal's
// last activity is a key pressed there, or a click; keys another program
// sends to a pane do not change it.
type Typing struct {
	mu    sync.Mutex
	from  time.Time // the first sample
	last  time.Time // the last sample
	times map[string][]time.Time
	shown map[string]time.Time // each bay, and the last sample when a terminal showed its window
}

// Keys pressed up to typedBefore before a prompt, or typedAfter after it,
// show that the person typed it. Samples are at most maxGap apart; a
// longer gap, as when the machine sleeps, starts over.
const (
	typedBefore = time.Minute
	typedAfter  = 5 * time.Second
	maxGap      = 20 * time.Second
	keptTimes   = 20 * time.Minute
)

// ClientFormat is the tmux format of the lines Sample reads, for
// list-clients.
const ClientFormat = "#{client_activity}\t#{window_id}"

// Sample records the terminals' last activity. refs maps a window's id to
// its bay, as dock/bay.
func (t *Typing) Sample(clients string, refs map[string]string, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.times == nil || now.Sub(t.last) > maxGap {
		t.from = now
	}
	if t.times == nil {
		t.times = map[string][]time.Time{}
		t.shown = map[string]time.Time{}
	}
	t.last = now
	for _, line := range strings.Split(clients, "\n") {
		stamp, window, _ := strings.Cut(strings.TrimSpace(line), "\t")
		sec, err := strconv.ParseInt(stamp, 10, 64)
		ref := refs[window]
		if ref != "" {
			t.shown[ref] = now
		}
		if err != nil || ref == "" {
			continue
		}
		at := time.Unix(sec, 0)
		kept := t.times[ref]
		if n := len(kept); n > 0 && kept[n-1].Equal(at) {
			continue
		}
		for len(kept) > 0 && now.Sub(kept[0]) > keptTimes {
			kept = kept[1:]
		}
		t.times[ref] = append(kept, at)
	}
}

// Typed reports whether the person was typing in the bay's window at a
// time. known is false when the window was not being followed then.
func (t *Typing) Typed(ref string, at time.Time) (typed, known bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	known = !t.from.IsZero() && at.Add(-typedBefore).After(t.from) &&
		!at.After(t.last) && t.last.Sub(at) < keptTimes
	for _, k := range t.times[ref] {
		if !k.Before(at.Add(-typedBefore)) && !k.After(at.Add(typedAfter)) {
			return true, known
		}
	}
	return false, known
}

// Shown returns each bay, as dock/bay, whose window a terminal showed
// while the samples were taken, and the last time one did.
func (t *Typing) Shown() map[string]time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	return maps.Clone(t.shown)
}
