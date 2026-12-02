package cli

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/docket"
)

// fakeTeller records what an areaTeller did.
type fakeTeller struct {
	calls []string
}

func (f *fakeTeller) teller(s areaSession, now time.Time, role bool) areaTeller {
	return areaTeller{
		now:     func() time.Time { return now },
		hasRole: func() bool { return role },
		find:    func(string) (areaSession, error) { return s, nil },
		tell: func(s areaSession, line string) string {
			f.calls = append(f.calls, "tell "+s.Pane+" "+line)
			return "told " + s.name()
		},
		startIn: func(ref, prompt string) error {
			f.calls = append(f.calls, "startIn "+ref+" "+prompt)
			return nil
		},
		closeSurface: func(ref, surface string) error {
			f.calls = append(f.calls, "close "+ref+" "+surface)
			return nil
		},
		startBay: func(area, prompt string) (string, error) {
			f.calls = append(f.calls, "startBay "+area+" "+prompt)
			return "bay/b2000", nil
		},
		startDesk: func(prompt string) error {
			f.calls = append(f.calls, "startDesk "+prompt)
			return nil
		},
	}
}

func TestTellAreaChoosesTellOrStart(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.Local)
	prompt := areaPrompt("tooling", "what is stalled?")
	cases := []struct {
		name string
		s    areaSession
		want []string
		note string
	}{
		{"working, however old", areaSession{Ref: "bay/b9", Surface: "agent", Pane: "%1", Working: true, Active: now.Add(-5 * time.Hour)},
			[]string{"tell %1 what is stalled?"}, "told the session in bay/b9"},
		{"waiting, recent", areaSession{Ref: "bay/b9", Surface: "agent", Pane: "%1", Active: now.Add(-59 * time.Minute)},
			[]string{"tell %1 what is stalled?"}, "told"},
		{"waiting, activity unknown", areaSession{Ref: "bay/b9", Surface: "agent", Pane: "%1"},
			[]string{"tell %1 what is stalled?"}, "told"},
		{"waiting, old: new agent first, then the old one closed", areaSession{Ref: "bay/b9", Surface: "agent", Pane: "%1", Active: now.Add(-2 * time.Hour)},
			[]string{"startIn bay/b9 " + prompt, "close bay/b9 agent"}, "last active 2h ago and is closed"},
		{"a bay with no agent", areaSession{Ref: "bay/b9"},
			[]string{"startIn bay/b9 " + prompt}, "started a session in bay/b9"},
		{"no bay", areaSession{},
			[]string{"startBay tooling " + prompt}, "started a session in bay/b2000"},
	}
	for _, c := range cases {
		f := &fakeTeller{}
		note, err := f.teller(c.s, now, true).tellArea("tooling", "  what is stalled?  ")
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if strings.Join(f.calls, "|") != strings.Join(c.want, "|") {
			t.Errorf("%s: calls = %q, want %q", c.name, f.calls, c.want)
		}
		if !strings.Contains(note, c.note) {
			t.Errorf("%s: note = %q, want it to contain %q", c.name, note, c.note)
		}
	}
}

func TestTellAreaTheDesk(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.Local)
	prompt := areaPrompt(docket.RootItem, "hello")
	f := &fakeTeller{}
	if _, err := f.teller(areaSession{Pane: "%7", Active: now.Add(-time.Minute)}, now, true).tellArea(docket.RootItem, "hello"); err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.calls, "|") != "tell %7 hello" {
		t.Errorf("recent desk: %q", f.calls)
	}
	f = &fakeTeller{}
	note, _ := f.teller(areaSession{Pane: "%7", Active: now.Add(-3 * time.Hour)}, now, true).tellArea(docket.RootItem, "hello")
	if strings.Join(f.calls, "|") != "startDesk "+prompt || !strings.Contains(note, "new desk session") {
		t.Errorf("old desk: %q, %q", f.calls, note)
	}
	f = &fakeTeller{}
	note, _ = f.teller(areaSession{}, now, true).tellArea(docket.RootItem, "hello")
	if strings.Join(f.calls, "|") != "startDesk "+prompt || note != "started the desk" {
		t.Errorf("no desk: %q, %q", f.calls, note)
	}
}

func TestTellAreaRefuses(t *testing.T) {
	now := time.Now()
	f := &fakeTeller{}
	if _, err := f.teller(areaSession{}, now, false).tellArea("tooling", "hello"); err == nil || !strings.Contains(err.Error(), areaRoleFile) {
		t.Errorf("without the role file: %v", err)
	}
	if _, err := f.teller(areaSession{}, now, true).tellArea("tooling", "   "); err == nil {
		t.Error("an empty line was sent")
	}
	if len(f.calls) != 0 {
		t.Errorf("calls = %q", f.calls)
	}
	// A failure to start comes back as an error, and nothing is closed.
	te := f.teller(areaSession{Ref: "bay/b9", Surface: "agent", Pane: "%1", Active: now.Add(-2 * time.Hour)}, now, true)
	te.startIn = func(string, string) error { return errors.New("no room") }
	if _, err := te.tellArea("tooling", "hello"); err == nil || len(f.calls) != 0 {
		t.Errorf("start failed: %v, %q", err, f.calls)
	}
}

func TestAreaSessionLines(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 42, 0, 0, time.Local)
	told := now.Add(-time.Minute)
	cases := []struct {
		s       areaSession
		reports int
		told    time.Time
		want    string
	}{
		{areaSession{}, 0, time.Time{}, "no area session; t starts one"},
		{areaSession{Ref: "bay/b9"}, 0, time.Time{}, "no agent in bay/b9; t starts one"},
		{areaSession{Ref: "bay/b9", Pane: "%1", Working: true}, 0, time.Time{}, "area session: working"},
		{areaSession{Ref: "bay/b9", Pane: "%1", Active: now.Add(-4 * time.Minute)}, 0, time.Time{}, "area session: waiting, active 4m ago"},
		{areaSession{Ref: "bay/b9", Pane: "%1", Active: now.Add(-2 * time.Hour)}, 3, time.Time{}, "area session: waiting, active 2h ago; t starts a new one|3 reports"},
		{areaSession{Ref: "bay/b9", Pane: "%1", Active: now.Add(-2 * time.Minute)}, 1, told, "area session: told at 10:41, not started on it yet|1 report"},
		{areaSession{Ref: "bay/b9", Pane: "%1", Working: true, Active: now}, 0, told, "area session: told at 10:41, working"},
		{areaSession{Ref: "bay/b9", Pane: "%1", Active: now}, 0, told, "area session: told at 10:41, answered; waiting for you"},
		{areaSession{Pane: "%7", Active: now.Add(-time.Minute)}, 0, time.Time{}, "desk session: waiting, active 1m ago"},
	}
	for _, c := range cases {
		got := strings.Join(areaSessionLines(c.s, c.reports, c.told, now), "|")
		if got != c.want {
			t.Errorf("%+v: got %q, want %q", c.s, got, c.want)
		}
	}
}
