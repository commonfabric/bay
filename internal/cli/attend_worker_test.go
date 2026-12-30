package cli

import (
	"errors"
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
		name    string
		live    []string // the areas with a session
		quiet   string
		started []string
		noStart error
		off     bool
		fail    string // the docket command that fails, with failErr
		failErr error
		findErr error
		want    []string
		after   []string // the areas recorded as started
		wantErr string
	}{
		{name: "the oldest area's session is started", want: loomTold, after: []string{"loom"}},
		{name: "a running session is told", live: []string{"loom"}, noStart: held, want: loomTold},
		{name: "no room to start one: the next running one is told", live: []string{"docket"}, noStart: held, want: docketTold, wantErr: "held"},
		{name: "no room to start any: nothing is reported", noStart: held, want: []string{"end-holds"}, wantErr: "held"},
		{name: "a quiet area is reported and not started", quiet: "loom", want: append(slices.Clone(loom), docketTold[1:]...), after: []string{"docket"}},
		{name: "a quiet area with a session is told", quiet: "loom", live: []string{"loom"}, want: loomTold},
		{name: "too many started ones run", live: []string{"x", "y", "z"}, started: []string{"x", "y", "z"}, want: []string{"end-holds"}, after: []string{"x", "y", "z"}, wantErr: "still run"},
		{name: "one of the started ones has ended", live: []string{"x", "y"}, started: []string{"x", "y", "z"}, want: loomTold, after: []string{"x", "y", "loom"}},
		{name: "turned off", off: true, want: []string{"end-holds"}},
		{name: "one report fails", fail: "report b-oldest", failErr: held, want: loomTold, after: []string{"loom"}, wantErr: "b-oldest"},
		{name: "end-holds fails", fail: "end-holds", failErr: held, want: loomTold, after: []string{"loom"}, wantErr: "end-holds"},
		{name: "docket has no end-holds", fail: "end-holds", failErr: errOldDocket, want: []string{"end-holds"}, wantErr: "too old"},
		{name: "docket has no --unattended", fail: "report", failErr: errOldDocket, want: loom[:2], wantErr: "too old"},
		{name: "the facts cannot be read", findErr: held, want: []string{"end-holds"}, wantErr: "held"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var ran []string
			state := attendState{Started: c.started}
			asked := 0
			err := attender{
				now: now, report: !c.off,
				find: func(time.Time) ([]docket.Unattended, error) { return all, c.findErr },
				run: func(_ time.Duration, args ...string) (string, error) {
					line := strings.Join(args[:min(len(args), 3)], " ")
					ran = append(ran, line)
					if c.fail != "" && strings.HasPrefix(line, c.fail) {
						return "", c.failErr
					}
					return "", nil
				},
				live:     func(area string) (bool, error) { return slices.Contains(c.live, area), nil },
				quiet:    func(area string) (bool, error) { return area == c.quiet, nil },
				mayStart: func() error { asked++; return c.noStart },
				state:    &state, save: func(attendState) error { return nil },
			}.attend()
			if (err != nil) != (c.wantErr != "") || err != nil && !strings.Contains(err.Error(), c.wantErr) {
				t.Errorf("error %v, want one with %q", err, c.wantErr)
			}
			if !slices.Equal(ran, c.want) {
				t.Errorf("ran %q, want %q", ran, c.want)
			}
			if !slices.Equal(state.Started, c.after) {
				t.Errorf("started %q, want %q", state.Started, c.after)
			}
			if asked > 1 {
				t.Errorf("asked %d times whether there is room", asked)
			}
		})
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
