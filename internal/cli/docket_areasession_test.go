package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/docket"
)

// fakeTeller records what an areaTeller did.
type fakeTeller struct {
	calls    []string
	notQuiet string // why quiet refuses, or "" when it allows closing
	noRecord bool   // record fails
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
		quiet: func(areaSession) (bool, string) {
			return f.notQuiet == "", f.notQuiet
		},
		record: func(area string, s areaSession, event string) error {
			if f.noRecord {
				return errors.New("docket refused")
			}
			f.calls = append(f.calls, "record "+area+" "+s.Conversation+" "+event)
			return nil
		},
		closeDesk: func() error {
			f.calls = append(f.calls, "closeDesk")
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
		{"waiting, old: recorded, new agent first, then the old one closed", areaSession{Ref: "bay/b9", Surface: "agent", Pane: "%1", Active: now.Add(-2 * time.Hour), Conversation: "c1"},
			[]string{"startIn bay/b9 " + prompt, "record tooling c1 end", "close bay/b9 agent"}, "last active 2h ago and is closed"},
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
	note, _ := f.teller(areaSession{Pane: "%7", Active: now.Add(-3 * time.Hour), Conversation: "d1"}, now, true).tellArea(docket.RootItem, "hello")
	if strings.Join(f.calls, "|") != "closeDesk|record _root d1 end|startDesk "+prompt || !strings.Contains(note, "new desk session") {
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

func TestTellAreaKeepsAnOldSessionThatIsNotQuiet(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.Local)
	old := areaSession{Ref: "bay/b9", Surface: "agent", Pane: "%1", Active: now.Add(-2 * time.Hour), Conversation: "c1"}

	f := &fakeTeller{notQuiet: "its footer shows background work (2 shells)"}
	note, err := f.teller(old, now, true).tellArea("tooling", "hello")
	if err != nil || strings.Join(f.calls, "|") != "tell %1 hello" {
		t.Errorf("not quiet: %v, %q", err, f.calls)
	}
	if !strings.Contains(note, "was not replaced: its footer shows background work (2 shells)") {
		t.Errorf("note = %q", note)
	}

	// A conversation that cannot be recorded is not closed. The new
	// session runs beside it, and the note says so.
	f = &fakeTeller{noRecord: true}
	note, _ = f.teller(old, now, true).tellArea("tooling", "hello")
	if strings.Join(f.calls, "|") != "startIn bay/b9 "+areaPrompt("tooling", "hello") || !strings.Contains(note, "left running") {
		t.Errorf("no record: %q, %q", f.calls, note)
	}

	// A surface that cannot be closed is recorded as running again.
	f = &fakeTeller{}
	te := f.teller(old, now, true)
	te.closeSurface = func(string, string) error { return errors.New("tmux gone") }
	note, _ = te.tellArea("tooling", "hello")
	want := "startIn bay/b9 " + areaPrompt("tooling", "hello") + "|record tooling c1 end|record tooling c1 start"
	if strings.Join(f.calls, "|") != want || !strings.Contains(note, "could not be closed") {
		t.Errorf("close failed: %q, %q", f.calls, note)
	}

	// The desk's window that cannot be closed keeps the desk, which is told.
	f = &fakeTeller{}
	te = f.teller(areaSession{Pane: "%7", Active: now.Add(-3 * time.Hour), Conversation: "d1"}, now, true)
	te.closeDesk = func() error { return errors.New("no such window") }
	note, _ = te.tellArea(docket.RootItem, "hello")
	if strings.Join(f.calls, "|") != "tell %7 hello" || !strings.Contains(note, "window could not be closed") {
		t.Errorf("desk close failed: %q, %q", f.calls, note)
	}
}

// screen draws a Claude Code screen: the input box holding input, drawn
// dim when dim is set, then the footer lines.
func screen(input string, dim bool, footer ...string) string {
	rule := strings.Repeat("─", 40)
	if dim {
		input = "\x1b[2m" + input + "\x1b[0m"
	}
	return strings.Join(append([]string{"⏺ Done.", "", rule, "❯ " + input, rule}, footer...), "\n") + "\n"
}

func TestScreenQuiet(t *testing.T) {
	plainFooter := "  -- INSERT -- ⏵⏵ auto mode on (shift+tab to cycle) · PR #417 · ← 5 agents"
	cases := []struct {
		name   string
		screen string
		quiet  bool
		why    string
	}{
		{"empty box, plain footer", screen("", false, plainFooter), true, ""},
		{"a dim suggestion is empty", screen("go ahead", true, plainFooter), true, ""},
		{"typed text", screen("half a thought", false, plainFooter), false, "holds typed text"},
		{"a prompt, no box", "Do you want to proceed?\n❯ 1. Yes\n  2. No\n", false, "no input box"},
		{"no footer", screen("", false), false, "footer cannot be read"},
		{"background shells", screen("", false, "  -- INSERT -- ⏵⏵ auto mode on · 2 shells · ← 5 agents"), false, "2 shells"},
		{"one shell", screen("", false, "  ⏵⏵ auto mode on · PR #411 · 1 shell · ← 5 agents"), false, "1 shell"},
		{"background tasks", screen("", false, "  ⏵⏵ auto mode on · 4 background tasks · ← 5 agents"), false, "4 background tasks"},
		{"a running subagent", screen("", false, plainFooter, "", "  ⏺ main", "  ◯ general-purpose  waiting on 1 shell · since 10:31 AM"), false, "background work"},
	}
	for _, c := range cases {
		quiet, why := screenQuiet(c.screen)
		if quiet != c.quiet || !strings.Contains(why, c.why) {
			t.Errorf("%s: %v, %q", c.name, quiet, why)
		}
	}
}

func TestQuietSessionRefusesWhatItCannotRead(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	base := areaSession{Ref: "bay/b9", Pane: "%1", Login: "/x/.claude", Conversation: "c1"}
	for _, state := range []string{"judging", "trying"} {
		s := base
		s.State = state
		if ok, why := quietSession(s); ok || !strings.Contains(why, state) {
			t.Errorf("%s: %v, %q", state, ok, why)
		}
	}
	s := base
	s.Conversation = ""
	if ok, why := quietSession(s); ok || !strings.Contains(why, "conversation is not known") {
		t.Errorf("no conversation: %v, %q", ok, why)
	}
	if ok, why := quietSession(base); ok || !strings.Contains(why, "process status cannot be read") {
		t.Errorf("no process file: %v, %q", ok, why)
	}
}

func TestProcessOf(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	write := func(login, pid, body string) {
		dir := filepath.Join(home, login, "sessions")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, pid+".json"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".claude", "1", `{"tmux":"bay:@1.%1","status":"shell","sessionId":"c1"}`)
	write(".claude2", "2", `{"tmux":"bay:@2.%12","status":"idle","sessionId":"c2"}`)
	write(".claude2", "3", `not json`)
	if p, err := processOf("%1"); err != nil || p.Status != "shell" || p.Conversation != "c1" || p.Login != filepath.Join(home, ".claude") {
		t.Errorf("%%1: %+v, %v", p, err)
	}
	// %1 is not %12's suffix: the pane is matched after its dot.
	if p, err := processOf("%12"); err != nil || p.Status != "idle" || p.Login != filepath.Join(home, ".claude2") {
		t.Errorf("%%12: %+v, %v", p, err)
	}
	if _, err := processOf("%9"); err == nil {
		t.Error("found a process for a pane no file names")
	}
	write(".claude", "4", `{"tmux":"other:@5.%1","status":"idle","sessionId":"c4"}`)
	if _, err := processOf("%1"); err == nil || !strings.Contains(err.Error(), "more than one") {
		t.Errorf("two files: %v", err)
	}
	write(".claude", "5", `{"tmux":"bay:@3.%3","sessionId":"c5"}`)
	if _, err := processOf("%3"); err == nil || !strings.Contains(err.Error(), "no status") {
		t.Errorf("no status: %v", err)
	}
}
