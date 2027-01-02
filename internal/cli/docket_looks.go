package cli

import (
	"strconv"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/docketwrite"
)

const (
	// lookAfter is how long the right side shows an area before the person
	// has looked at it.
	lookAfter = 5 * time.Second
	// lookLeeway is how long before the right side shows an area the key
	// that asked for it can have been pressed.
	lookLeeway = 10 * time.Second
	// lookPause is how long without a key ends a look. The next key begins
	// another one.
	lookPause = time.Minute
	// looksSaveEvery is how often the time of a look that goes on is saved.
	looksSaveEvery = 10 * time.Second
	// looksEndWait is how long a list that ends waits for docket's lock to
	// save its looks.
	looksEndWait = time.Second
)

// lookWatch follows when the person last looked at each area. A look counts
// once the right side has shown the area for lookAfter. Each key pressed
// after that moves its time forward. A key after a pause of lookPause
// begins a new look, which counts once the area has been shown for
// lookAfter again. What changes while the person is away from the keyboard
// is therefore later than the look, also when the first key after the pause
// leads to another area.
type lookWatch struct {
	stateDir string
	looks    docket.Looks
	key      string    // the item the right side shows, as docket.LookKey; "" when it shows none to follow
	before   time.Time // when the person had last looked at it as the right side began to show it
	since    time.Time // when the look at it began
	last     time.Time // the last key pressed during the look
	counted  bool      // the look at it counts
	unsaved  bool
	saved    time.Time // when the looks were last saved
}

func newLookWatch(stateDir string) *lookWatch {
	return &lookWatch{stateDir: stateDir, looks: loadLooks(stateDir)}
}

// shows tells what the right side shows now, and saves the look that ends.
func (w *lookWatch) shows(key string, now time.Time) error {
	if key == w.key {
		return nil
	}
	before := w.lookedBefore(key, now)
	w.key, w.before, w.since, w.last, w.counted = key, before, now, now, false
	return w.save(now, 0)
}

// lookedBefore is the time from which a page of the item names what
// changed: when the person last looked at the item before the right side
// began to show it. It stays the same until the right side shows something
// else. For an item never looked at it is the time the showing began.
func (w *lookWatch) lookedBefore(key string, now time.Time) time.Time {
	if key != "" && key == w.key {
		return w.before
	}
	w.merge()
	if at := w.looks[key]; !at.IsZero() {
		return at
	}
	return now
}

// merge takes over the later looks that another view has written.
func (w *lookWatch) merge() {
	for key, at := range loadLooks(w.stateDir) {
		if at.After(w.looks[key]) {
			w.looks[key] = at
		}
	}
}

// end saves the looks as the list ends.
func (w *lookWatch) end(now time.Time) error { return w.save(now, looksEndWait) }

// pressed tells that the person last pressed a key at a time, as known
// now. It reports whether that made or moved a look, so that a dot can go.
func (w *lookWatch) pressed(at, now time.Time) bool {
	if w.key == "" {
		return false
	}
	if at.Sub(w.last) >= lookPause {
		w.since, w.counted = at, false
	}
	if at.After(w.last) {
		w.last = at
	}
	if !w.counted {
		if now.Sub(w.since) < lookAfter || at.Before(w.since.Add(-lookLeeway)) {
			return false
		}
		w.counted = true
		if at.Before(w.since) {
			at = w.since
		}
	}
	if !at.After(w.looks[w.key]) {
		return false
	}
	w.looks[w.key], w.unsaved = at, true
	return true
}

// saveDue saves the looks when the last save was looksSaveEvery ago.
func (w *lookWatch) saveDue(now time.Time) error {
	if now.Sub(w.saved) < looksSaveEvery {
		return nil
	}
	return w.save(now, 0)
}

// save writes the looks, when they changed, with the later looks that
// another view has written since. It holds docket's lock from the read to the
// write, and waits at most wait for it. Looks that are not written stay
// unsaved, and the next save writes them.
func (w *lookWatch) save(now time.Time, wait time.Duration) error {
	if !w.unsaved {
		return nil
	}
	err := docketwrite.WithLock(w.stateDir, wait, func() error {
		w.merge()
		return saveViewData(w.stateDir, looksName, "", w.looks)
	})
	if err == nil {
		w.unsaved, w.saved = false, now
	}
	return err
}

// loadLooks reads when the person last looked at each area.
func loadLooks(stateDir string) docket.Looks {
	looks := docket.Looks{}
	loadViewData(stateDir, looksName, "", &looks)
	if looks == nil {
		looks = docket.Looks{}
	}
	return looks
}

// lastPressed returns when the person last pressed a key or a mouse button
// in a terminal that shows the docket view, on either side of it, or the
// zero time when no terminal does.
func lastPressed(tmux docket.Tmux) time.Time {
	out, err := tmux("list-clients", "-t", "="+docket.ViewSession, "-F", "#{client_activity}")
	if err != nil {
		return time.Time{}
	}
	var last int64
	for _, line := range strings.Fields(out) {
		if sec, err := strconv.ParseInt(line, 10, 64); err == nil {
			last = max(last, sec)
		}
	}
	if last == 0 {
		return time.Time{}
	}
	return time.Unix(last, 0)
}
