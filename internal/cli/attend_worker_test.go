package cli

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/docket"
)

func TestAttend(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.Local)
	at := func(hours int) time.Time { return now.Add(-time.Duration(hours) * time.Hour) }
	all := []docket.Unattended{
		{Item: "a-late", Area: "docket", Since: at(6)},
		{Item: "b-oldest", Area: "loom", Since: at(30)},
		{Item: "c-late", Area: "loom", Since: at(5)},
		{Item: "d-recent", Area: "loom", Since: at(3)},
		{Item: "e-told", Area: "loom", Since: at(90), Told: true},
	}
	loom := []string{"end-holds", "report b-oldest --unattended", "report c-late --unattended"}
	loomTold := append(slices.Clone(loom), "tell-area loom")
	docketTold := []string{"end-holds", "report a-late --unattended", "tell-area docket"}
	held := errors.New("held")
	for _, c := range []struct {
		name     string
		live     []string // the areas with a session
		quiet    string
		liveErr  string // the area whose session cannot be looked up
		quietErr string // the area whose setting cannot be read
		started  map[string]time.Time
		heldFor  time.Duration // how long loom has waited for room
		noUntil  time.Time     // no session is started before
		saveErr  error
		noStart  error
		off      bool
		fail     string // the docket command that fails, with failErr
		failErr  error
		findErr  error
		unplaced []string // the items that are new for too long
		newErr   error
		want     []string
		after    []string // the areas recorded as started
		waits    []string // the areas recorded as waiting for room
		wantErr  string
	}{
		{name: "the oldest area's session is started", want: loomTold, after: []string{"loom"}},
		{name: "a running session is told", live: []string{"loom"}, noStart: held, want: loomTold},
		{name: "no room to start one: the next running one is told", live: []string{"docket"}, noStart: held, want: docketTold, waits: []string{"loom"}, wantErr: "held"},
		{name: "no room to start any: nothing is reported", noStart: held, want: []string{"end-holds"}, waits: []string{"docket", "loom"}, wantErr: "held"},
		{name: "loom has waited nearly long enough", noStart: held, heldFor: attendHeldBack - time.Minute, want: []string{"end-holds"}, waits: []string{"docket", "loom"}, wantErr: "held"},
		{name: "loom has waited long enough: it is reported without a start", noStart: held, heldFor: attendHeldBack, want: loom, waits: []string{"docket"}, wantErr: "held"},
		{name: "there is room again after a wait", heldFor: attendHeldBack, want: loomTold, after: []string{"loom"}},
		{name: "loom's session cannot be looked up: the next area's is started", liveErr: "loom", want: docketTold, after: []string{"docket"}, waits: []string{"loom"}, wantErr: "lookup"},
		{name: "it could not be looked up for nearly long enough", liveErr: "loom", heldFor: attendHeldBack - time.Minute, want: docketTold, after: []string{"docket"}, waits: []string{"loom"}, wantErr: "lookup"},
		{name: "it could not be looked up for long enough: loom is reported without a start", liveErr: "loom", heldFor: attendHeldBack, want: append(slices.Clone(loom), docketTold[1:]...), after: []string{"docket"}, wantErr: "lookup"},
		{name: "loom's setting cannot be read", quietErr: "loom", want: docketTold, after: []string{"docket"}, waits: []string{"loom"}, wantErr: "setting"},
		{name: "the setting could not be read for long enough", quietErr: "loom", heldFor: attendHeldBack, want: append(slices.Clone(loom), docketTold[1:]...), after: []string{"docket"}, wantErr: "setting"},
		{name: "the file was damaged lately", noUntil: now.Add(time.Minute), want: []string{"end-holds"}, waits: []string{"docket", "loom"}, wantErr: "damaged"},
		{name: "the file was damaged long ago", noUntil: now, want: loomTold, after: []string{"loom"}},
		{name: "the state cannot be saved", saveErr: held, want: []string{"end-holds"}, wantErr: "held"},
		{name: "a quiet area is reported and not started", quiet: "loom", want: append(slices.Clone(loom), docketTold[1:]...), after: []string{"docket"}},
		{name: "a quiet area with a session is told", quiet: "loom", live: []string{"loom"}, want: loomTold},
		{name: "too many started ones run", live: []string{"x", "y", "z"}, started: map[string]time.Time{"x": at(1), "y": at(2), "z": at(3)}, want: []string{"end-holds"}, after: []string{"x", "y", "z"}, waits: []string{"docket", "loom"}, wantErr: "still run"},
		{name: "one of the started ones has ended", live: []string{"x", "y"}, started: map[string]time.Time{"x": at(1), "y": at(2), "z": at(3)}, want: loomTold, after: []string{"loom", "x", "y"}},
		{name: "one was started too long ago to count", live: []string{"x", "y", "z"}, started: map[string]time.Time{"x": at(1), "y": at(2), "z": at(4)}, want: loomTold, after: []string{"loom", "x", "y"}},
		{name: "turned off", off: true, want: []string{"end-holds"}},
		{name: "one report fails", fail: "report b-oldest", failErr: held, want: loomTold, after: []string{"loom"}, wantErr: "b-oldest"},
		{name: "end-holds fails", fail: "end-holds", failErr: held, want: loomTold, after: []string{"loom"}, wantErr: "end-holds"},
		{name: "docket has no end-holds", fail: "end-holds", failErr: errOldDocket, want: []string{"end-holds"}, wantErr: "too old"},
		{name: "docket has no --unattended", fail: "report", failErr: errOldDocket, want: loom[:2], wantErr: "too old"},
		{name: "new items are reported, and no session is started for them", unplaced: []string{"n", "o"}, noStart: held, want: []string{"end-holds", "report n --unplaced", "report o --unplaced"}, waits: []string{"docket", "loom"}, wantErr: "held"},
		{name: "new items are not reported when the reports are off", unplaced: []string{"n"}, off: true, want: []string{"end-holds"}},
		{name: "one report of a new item fails", unplaced: []string{"n", "o"}, fail: "report n", failErr: held, want: append([]string{"end-holds", "report n --unplaced", "report o --unplaced"}, loomTold[1:]...), after: []string{"loom"}, wantErr: "docket report n"},
		{name: "docket has no --unplaced: the other reports go on", unplaced: []string{"n", "o"}, fail: "report n", failErr: errOldDocket, want: append([]string{"end-holds", "report n --unplaced"}, loomTold[1:]...), after: []string{"loom"}, wantErr: "too old"},
		{name: "the new items cannot be read", newErr: held, want: loomTold, after: []string{"loom"}, wantErr: "held"},
		{name: "the facts cannot be read", findErr: held, want: []string{"end-holds"}, wantErr: "held"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var ran []string
			state := attendState{Started: c.started, NoStartsUntil: c.noUntil}
			if c.heldFor > 0 {
				state.Held = map[string]time.Time{"loom": now.Add(-c.heldFor), "gone": at(9)}
			}
			asked := 0
			err := attender{
				now: now, report: !c.off,
				find:     func(time.Time) ([]docket.Unattended, error) { return all, c.findErr },
				unplaced: func(time.Time) ([]string, error) { return c.unplaced, c.newErr },
				run: func(_ time.Duration, args ...string) (string, error) {
					line := strings.Join(args[:min(len(args), 3)], " ")
					ran = append(ran, line)
					if c.fail != "" && strings.HasPrefix(line, c.fail) {
						return "", c.failErr
					}
					return "", nil
				},
				live: func(area string) (bool, error) {
					if area == c.liveErr {
						return false, errors.New("lookup failed")
					}
					return slices.Contains(c.live, area), nil
				},
				quiet: func(area string) (bool, error) {
					if area == c.quietErr {
						return false, errors.New("setting unreadable")
					}
					return area == c.quiet, nil
				},
				mayStart: func() error { asked++; return c.noStart },
				state:    &state, save: func(attendState) error { return c.saveErr },
			}.attend()
			if (err != nil) != (c.wantErr != "") || err != nil && !strings.Contains(err.Error(), c.wantErr) {
				t.Errorf("error %v, want one with %q", err, c.wantErr)
			}
			if !slices.Equal(ran, c.want) {
				t.Errorf("ran %q, want %q", ran, c.want)
			}
			if got := slices.Sorted(maps.Keys(state.Started)); !slices.Equal(got, c.after) {
				t.Errorf("started %q, want %q", got, c.after)
			}
			if got := slices.Sorted(maps.Keys(state.Held)); !slices.Equal(got, c.waits) {
				t.Errorf("waiting %q, want %q", got, c.waits)
			}
			if asked > 1 {
				t.Errorf("asked %d times whether there is room", asked)
			}
		})
	}
}

func TestReadAttendState(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	path := filepath.Join(t.TempDir(), "attend.json")
	if s, err := readAttendState(path, now); err != nil || !s.NoStartsUntil.IsZero() {
		t.Errorf("no file: %+v, %v", s, err)
	}
	for text, damaged := range map[string]bool{
		`{"last_run":"2026-12-30T11:00:00Z","started":{"loom":"2026-12-30T11:00:00Z"}}`: false,
		`{"last_run":"2026-12-30T11:59:00Z","started":["loom"]}`:                        true,
		`{"last_run":`: true,
		``:             true,
	} {
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		s, err := readAttendState(path, now)
		if (err != nil) != damaged || s.NoStartsUntil.Equal(now.Add(attendCounts)) != damaged || s.LastRun.IsZero() != damaged {
			t.Errorf("%s: %+v, %v", text, s, err)
		}
	}
}

func TestDocketResultKnowsAnOldDocket(t *testing.T) {
	for _, c := range []struct {
		script string
		old    bool
	}{
		{"echo \"docket: error: argument cmd: invalid choice: 'end-holds'\" >&2; exit 2", true},
		{"echo 'docket: error: unrecognized arguments: --unattended' >&2; exit 2", true},
		{"echo 'docket: no item' >&2; exit 2", false},
		{"echo 'invalid choice'; exit 1", false},
	} {
		out, err := boundedCommand(time.Minute, "sh", "-c", c.script)
		if _, err = docketResult(string(out), err); err == nil || errors.Is(err, errOldDocket) != c.old {
			t.Errorf("%s: %v", c.script, err)
		}
	}
	if out, err := docketResult("fine\n", nil); out != "fine" || err != nil {
		t.Errorf("%q, %v", out, err)
	}
}

func TestUnattendedTextSaysSinceWhen(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.Local)
	got := unattendedText(docket.Unattended{Since: now.Add(-16 * time.Hour)}, now)
	if !strings.HasPrefix(got, "Nobody has moved this item for 16h, since 2026-12-29 20:00: ") || strings.ContainsAny(got, "\n") {
		t.Errorf("%q", got)
	}
}
