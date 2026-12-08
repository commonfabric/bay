package cli

import (
	"os"
	"strings"
	"sync"
	"time"

	"github.com/commonfabric/bay/internal/activity"
	"github.com/commonfabric/bay/internal/docket"
)

const (
	scanEvery   = 15 * time.Second
	sampleEvery = 2 * time.Second
)

// ageWatch follows when each bay of an open item was last worked in, and
// which bays' windows a terminal shows. One goroutine runs it; the list
// reads what it found.
type ageWatch struct {
	stateDir string
	scanner  activity.Scanner
	typing   activity.Typing
	scanned  chan struct{} // sent to after each scan

	mu      sync.Mutex
	items   map[string]docket.Item
	touches map[string]docket.Touch
	bays    []activity.Bay
	windows map[string]string // each window's id, and its bay
}

func newAgeWatch(stateDir string) *ageWatch {
	home, _ := os.UserHomeDir()
	w := &ageWatch{stateDir: stateDir, scanned: make(chan struct{}, 1)}
	path := bayPaths().DocketActivity
	if saved := activity.Load(path); saved.Scanned() {
		w.touches = saved.Bays
	}
	w.scanner = activity.Scanner{Home: home, Path: path, Typed: w.typing.Typed}
	return w
}

// follow sets the items to follow: every open item, the root included,
// since an item's reminder can depend on the bay of the session that made
// it.
func (w *ageWatch) follow(items map[string]docket.Item, missing map[string]bool) {
	var bays []activity.Bay
	windows := map[string]string{}
	file := bayPaths().ManifestFile
	for _, item := range items {
		if item.Status != "open" {
			continue
		}
		for _, ref := range item.BayRefs() {
			if missing[ref] {
				continue
			}
			bay := lookupBay(file, ref)
			if bay == nil || bay.Path == "" {
				continue
			}
			bays = append(bays, activity.Bay{Ref: ref, Path: bay.Path})
			for _, s := range bay.Surfaces {
				if s.Tmux != nil && s.Tmux.WindowID != "" {
					windows[s.Tmux.WindowID] = ref
				}
			}
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.items, w.bays, w.windows = items, bays, windows
}

// ages works out the ages and the reminders at a time from what the last
// scan found, or none before the first scan has ended. dismissed gives,
// for each item, when the person last dismissed its reminder.
func (w *ageWatch) ages(now time.Time, dismissed map[string]time.Time) (map[string]docket.Age, []docket.Reminder) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.touches == nil {
		return nil, nil
	}
	events := docket.LoadEvents(w.stateDir)
	return docket.Ages(w.items, w.touches, events, now),
		docket.Reminders(w.items, w.touches, events, w.typing.Shown(), dismissed, now)
}

// run scans and samples until the program ends. The samples are taken
// while a scan is under way too.
func (w *ageWatch) run() {
	go func() {
		for {
			if out, err := realTmux("list-clients", "-F", activity.ClientFormat); err == nil {
				w.mu.Lock()
				windows := w.windows
				w.mu.Unlock()
				w.typing.Sample(strings.TrimSpace(out), windows, time.Now())
			}
			time.Sleep(sampleEvery)
		}
	}()
	for {
		w.mu.Lock()
		bays := w.bays
		w.mu.Unlock()
		// A failure to save keeps what was found in memory.
		touches, _ := w.scanner.Scan(bays, time.Now())
		w.mu.Lock()
		w.touches = touches
		w.mu.Unlock()
		select {
		case w.scanned <- struct{}{}:
		default:
		}
		time.Sleep(scanEvery)
	}
}
