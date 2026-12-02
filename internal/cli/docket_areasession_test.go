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

// fakeTeller acts out an areaTeller on a bay bay/b9 and records what it
// did.
type fakeTeller struct {
	calls []string
	saves []attempt
	// found is what find returns; startBay and startDesk change it.
	found areaSession
	// panes are the surfaces of bay/b9 and their panes.
	panes map[string]string
	// quietAnswers are what quiet answers, in turn, as why it refuses;
	// "" allows closing. Past the end it allows closing.
	quietAnswers []string
	noRecord     bool   // record fails
	notAlive     string // why alive fails, or ""
	notTold      string // why tell fails, or ""
	noClose      string // a surface that closeSurface fails to close
	holds        bool   // what holds answers
	// stopAt makes save panic with errStopped once it has saved the
	// attempt at that step, as if the run were killed then; "typing"
	// stops it before typing. stopped is the attempt saved last.
	stopAt  string
	stopped attempt
}

var errStopped = errors.New("stopped")

func newFake(s areaSession) *fakeTeller {
	return &fakeTeller{found: s, panes: map[string]string{"agent": "%1", "shell": "%3"}}
}

func (f *fakeTeller) teller(now time.Time, role bool) areaTeller {
	return areaTeller{
		now:     func() time.Time { return now },
		hasRole: func() bool { return role },
		find:    func(string) (areaSession, error) { return f.found, nil },
		tell: func(s areaSession, line string) (string, bool) {
			f.calls = append(f.calls, "tell "+s.Pane+" "+line)
			return f.notTold, f.notTold == ""
		},
		surfaces: func(ref string) (map[string]string, error) {
			out := map[string]string{}
			for k, v := range f.panes {
				out[k] = v
			}
			return out, nil
		},
		startIn: func(ref, prompt string) error {
			f.calls = append(f.calls, "startIn "+ref)
			f.panes["agent-2"] = "%2"
			return nil
		},
		startBay: func(area, prompt string) error {
			f.calls = append(f.calls, "startBay "+area)
			f.found = areaSession{Ref: "bay/b2000", Surface: "agent", Pane: "%5"}
			return nil
		},
		startDesk: func(prompt string) error {
			f.calls = append(f.calls, "startDesk")
			f.found = areaSession{Pane: "%8"}
			return nil
		},
		alive: func(n newSession, text string) error {
			f.calls = append(f.calls, "alive "+n.Pane)
			if f.notAlive != "" {
				return errors.New(f.notAlive)
			}
			return nil
		},
		quiet: func(areaSession) (bool, string) {
			f.calls = append(f.calls, "quiet")
			why := ""
			if len(f.quietAnswers) > 0 {
				why, f.quietAnswers = f.quietAnswers[0], f.quietAnswers[1:]
			}
			return why == "", why
		},
		conversation: func(pane string) (string, string) { return "/l", "conv" + pane },
		record: func(area string, s areaSession, event string) error {
			if f.noRecord {
				return errors.New("docket refused")
			}
			f.calls = append(f.calls, "record "+s.Conversation+" "+event)
			return nil
		},
		closeSurface: func(ref, surface, pane string) error {
			f.calls = append(f.calls, "close "+surface)
			if surface == f.noClose {
				return errors.New("its pane " + pane + " is still there")
			}
			delete(f.panes, surface)
			return nil
		},
		closeDesk: func() error {
			f.calls = append(f.calls, "closeDesk")
			f.found = areaSession{}
			return nil
		},
		rename: func(ref, from, to string) error {
			f.calls = append(f.calls, "rename "+from+" "+to)
			return nil
		},
		holds: func(pane, text string) bool { return f.holds },
		save: func(a attempt) error {
			f.saves = append(f.saves, a)
			if f.stopAt != "" && (a.Step == f.stopAt && !a.Typing || f.stopAt == "typing" && a.Typing) {
				f.stopped = a
				panic(errStopped)
			}
			return nil
		},
	}
}

var (
	now      = time.Date(2026, 12, 2, 10, 0, 0, 0, time.Local)
	oldAgent = areaSession{Ref: "bay/b9", Surface: "agent", Pane: "%1", Active: now.Add(-2 * time.Hour), Conversation: "c1"}
)

func TestTellAreaChoosesTellOrStart(t *testing.T) {
	cases := []struct {
		name string
		s    areaSession
		want string
		note string
	}{
		{"working, however old", areaSession{Ref: "bay/b9", Surface: "agent", Pane: "%1", Working: true, Active: now.Add(-5 * time.Hour)},
			"tell %1 hi", "told the session in bay/b9"},
		{"waiting, recent", areaSession{Ref: "bay/b9", Surface: "agent", Pane: "%1", Active: now.Add(-59 * time.Minute)},
			"tell %1 hi", "told"},
		{"waiting, activity unknown", areaSession{Ref: "bay/b9", Surface: "agent", Pane: "%1"},
			"tell %1 hi", "told"},
		{"old and quiet: the new one holds the message before the old one is checked again, recorded and closed", oldAgent,
			"quiet|startIn bay/b9|alive %2|quiet|record c1 end|close agent|rename agent-2 agent", "last active 2h ago and is closed"},
		{"a bay with no session", areaSession{Ref: "bay/b9"},
			"startIn bay/b9|alive %2", "started a session in bay/b9 (agent-2)"},
		{"no bay", areaSession{},
			"startBay tooling|alive %5", "started a session in bay/b2000 (agent)"},
	}
	for _, c := range cases {
		f := newFake(c.s)
		r, err := f.teller(now, true).tellArea("tooling", "  hi there  "[2:4], fromMike, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := strings.Join(f.calls, "|"); got != c.want {
			t.Errorf("%s:\n got  %q\n want %q", c.name, got, c.want)
		}
		if !r.OK || !strings.Contains(r.Note, c.note) {
			t.Errorf("%s: %+v, want OK and a note containing %q", c.name, r, c.note)
		}
	}
}

func TestTellAreaTheDeskIsNeverReplaced(t *testing.T) {
	for _, active := range []time.Duration{time.Minute, 3 * time.Hour} {
		f := newFake(areaSession{Pane: "%7", Active: now.Add(-active), Conversation: "d1"})
		r, err := f.teller(now, true).tellArea(docket.RootItem, "hello", fromMike, nil)
		if err != nil || !r.OK || strings.Join(f.calls, "|") != "tell %7 hello" {
			t.Errorf("desk active %s ago: %+v, %v, %q", active, r, err, f.calls)
		}
	}
	f := newFake(areaSession{})
	r, _ := f.teller(now, true).tellArea(docket.RootItem, "hello", fromMike, nil)
	if strings.Join(f.calls, "|") != "startDesk|alive %8" || !r.OK || r.Note != "started the desk" {
		t.Errorf("no desk: %q, %+v", f.calls, r)
	}
	// A desk that does not show the message is closed, so that a later
	// message cannot reach a desk that may hold this one.
	f = newFake(areaSession{})
	f.notAlive = "its Claude process exited"
	r, _ = f.teller(now, true).tellArea(docket.RootItem, "hello", fromMike, nil)
	if r.OK || strings.Join(f.calls, "|") != "startDesk|alive %8|closeDesk|record conv%8 end" || !strings.Contains(r.Note, "its Claude process exited") {
		t.Errorf("a desk that did not start: %q, %+v", f.calls, r)
	}
}

func TestTellAreaRefuses(t *testing.T) {
	f := newFake(areaSession{})
	if _, err := f.teller(now, false).tellArea("tooling", "hello", fromMike, nil); err == nil || !strings.Contains(err.Error(), areaRoleFile) {
		t.Errorf("without the role file: %v", err)
	}
	for _, line := range []string{"   ", "/exit", "!rm -rf x", "two\nlines", "a\x1bb", "a\u2028b", strings.Repeat("x", openingLimit)} {
		if _, err := f.teller(now, true).tellArea("tooling", line, fromMike, nil); err == nil {
			t.Errorf("%q was sent", line)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("calls = %q", f.calls)
	}
	te := f.teller(now, true)
	te.find = func(string) (areaSession, error) { return areaSession{}, errors.New("several surfaces run Claude") }
	if _, err := te.tellArea("tooling", "hello", fromMike, nil); err == nil || !strings.Contains(err.Error(), "cannot be known") || len(f.calls) != 0 {
		t.Errorf("lookup failed: %v, %q", err, f.calls)
	}
	f = newFake(areaSession{Ref: "bay/b9"})
	te = f.teller(now, true)
	te.startIn = func(string, string) error { return errors.New("no room") }
	if r, _ := te.tellArea("tooling", "hello", fromMike, nil); r.OK || !strings.Contains(r.Note, "no room") || len(f.calls) != 0 {
		t.Errorf("start failed: %+v, %q", r, f.calls)
	}
	for _, line := range []string{"-R dash first", "ends with a semicolon;"} {
		if err := checkMessage(line); err != nil {
			t.Errorf("%q: %v", line, err)
		}
	}
}

// TestTellAreaKeepsOneSession checks that every way a replacement can end
// leaves the area one session: the new one with the old one closed, or the
// old one, told after the new one is closed.
func TestTellAreaKeepsOneSession(t *testing.T) {
	cases := []struct {
		name string
		f    func(*fakeTeller)
		want string
		ok   bool
		note string
	}{
		{"not quiet: told, nothing started", func(f *fakeTeller) { f.quietAnswers = []string{`its footer shows "1 monitor"`} },
			"quiet|tell %1 hi", true, "was kept, because its footer shows"},
		{"not quiet and not told: not given", func(f *fakeTeller) { f.quietAnswers, f.notTold = []string{"x"}, "its input box holds typed text" },
			"quiet|tell %1 hi", false, "not told either, because its input box holds typed text"},
		{"the new one does not start: closed, then the old one told", func(f *fakeTeller) { f.notAlive = "its Claude process exited" },
			"quiet|startIn bay/b9|alive %2|close agent-2|record conv%2 end|tell %1 hi", true, "a session in bay/b9 (agent-2), started for this message, was closed, because the new session did not start"},
		{"the old one became busy: the new one closed, the old one told", func(f *fakeTeller) { f.quietAnswers = []string{"", "its process status is busy"} },
			"quiet|startIn bay/b9|alive %2|quiet|close agent-2|record conv%2 end|tell %1 hi", true, "because its process status is busy"},
		{"cannot be recorded: the new one closed", func(f *fakeTeller) { f.noRecord = true },
			"quiet|startIn bay/b9|alive %2|quiet|close agent-2|tell %1 hi", true, "could not be recorded"},
		{"the old one cannot be closed: recorded as running, the new one closed", func(f *fakeTeller) { f.noClose = "agent" },
			"quiet|startIn bay/b9|alive %2|quiet|record c1 end|close agent|record c1 start|close agent-2|record conv%2 end|tell %1 hi", true, "it could not be closed"},
		{"the new one cannot be closed: the old one is not told", func(f *fakeTeller) { f.notAlive, f.noClose = "x", "agent-2" },
			"quiet|startIn bay/b9|alive %2|close agent-2", false, "may hold the message, so no other session was told"},
	}
	for _, c := range cases {
		f := newFake(oldAgent)
		c.f(f)
		r, err := f.teller(now, true).tellArea("tooling", "hi", fromMike, nil)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if got := strings.Join(f.calls, "|"); got != c.want {
			t.Errorf("%s: calls\n got  %q\n want %q", c.name, got, c.want)
		}
		if r.OK != c.ok || !strings.Contains(r.Note, c.note) {
			t.Errorf("%s: %+v, want ok %v and %q", c.name, r, c.ok, c.note)
		}
	}
}

// TestTellAreaContinuesAStoppedAttempt stops a replacement before each of
// its steps, then runs it again from what was saved, and checks that the
// message is never given twice and that the area ends with one session.
func TestTellAreaContinuesAStoppedAttempt(t *testing.T) {
	cases := []struct {
		stop string
		want string // the calls of the second run
	}{
		{stepStarting, "quiet|startIn bay/b9|alive %2|quiet|record c1 end|close agent|rename agent-2 agent"},
		{stepStarted, "alive %2|quiet|record c1 end|close agent|rename agent-2 agent"},
		{stepRecording, "record c1 end|close agent|rename agent-2 agent"},
		{stepClosingOld, "close agent|rename agent-2 agent"},
		{stepRenaming, "rename agent-2 agent"},
	}
	for _, c := range cases {
		f := newFake(oldAgent)
		f.stopAt = c.stop
		te := f.teller(now, true)
		func() {
			defer func() {
				if r := recover(); r != errStopped {
					t.Errorf("%s: the first run was not stopped: %v", c.stop, r)
				}
			}()
			_, _ = te.tellArea("tooling", "hi", fromMike, nil)
		}()
		f.calls, f.stopAt = nil, ""
		last := f.stopped
		r, err := te.tellArea("tooling", "hi", fromMike, &last)
		if err != nil || !r.OK {
			t.Errorf("%s: %+v, %v", c.stop, r, err)
		}
		if got := strings.Join(f.calls, "|"); got != c.want {
			t.Errorf("%s: second run\n got  %q\n want %q", c.stop, got, c.want)
		}
	}

	// Stopped before typing into the old session after the new one was
	// closed: the old one is told once.
	f := newFake(oldAgent)
	f.notAlive, f.stopAt = "x", "typing"
	te := f.teller(now, true)
	func() {
		defer func() { _ = recover() }()
		_, _ = te.tellArea("tooling", "hi", fromMike, nil)
	}()
	f.calls, f.stopAt, f.notAlive = nil, "", ""
	last := f.stopped
	if r, _ := te.tellArea("tooling", "hi", fromMike, &last); !r.OK || strings.Join(f.calls, "|") != "tell %1 hi" {
		t.Errorf("stopped before typing: %+v, %q", r, f.calls)
	}

	// Stopped after typing began: the message is looked for before it is
	// typed again.
	f = newFake(oldAgent)
	f.holds = true
	a := attempt{Kind: kindType, Old: oldAgent, Typing: true}
	if r, _ := f.teller(now, true).tellArea("tooling", "hi", fromMike, &a); !r.OK || len(f.calls) != 0 || !strings.Contains(r.Note, "by an earlier run") {
		t.Errorf("typed earlier: %+v, %q", r, f.calls)
	}
	f.holds = false
	if r, _ := f.teller(now, true).tellArea("tooling", "hi", fromMike, &a); !r.OK || strings.Join(f.calls, "|") != "tell %1 hi" {
		t.Errorf("not typed earlier: %+v, %q", r, f.calls)
	}
	// Stopped while closing the new one, which is gone: the old one is told.
	f = newFake(oldAgent)
	a = attempt{Kind: kindReplace, Step: stepCloseNew, Old: oldAgent, New: newSession{Ref: "bay/b9", Surface: "agent-2", Pane: "%2"}}
	if r, _ := f.teller(now, true).tellArea("tooling", "hi", fromMike, &a); !r.OK || strings.Join(f.calls, "|") != "record conv%2 end|tell %1 hi" {
		t.Errorf("closing the new one: %+v, %q", r, f.calls)
	}
	// Stopped while starting, with nothing started: started from the top.
	f = newFake(areaSession{})
	a = attempt{Kind: kindStartBay, Step: stepStarting}
	if r, _ := f.teller(now, true).tellArea("tooling", "hi", fromMike, &a); !r.OK || strings.Join(f.calls, "|") != "startBay tooling|alive %5" {
		t.Errorf("start-bay from the top: %+v, %q", r, f.calls)
	}
	// Stopped while starting, after the bay was made: not made again.
	f = newFake(areaSession{Ref: "bay/b2000", Surface: "agent", Pane: "%5"})
	if r, _ := f.teller(now, true).tellArea("tooling", "hi", fromMike, &a); !r.OK || strings.Join(f.calls, "|") != "alive %5" {
		t.Errorf("start-bay found: %+v, %q", r, f.calls)
	}
}

func TestAreaSessionLines(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 42, 0, 0, time.Local)
	sent := tellStatus{ID: "m1", Area: "tooling", From: fromMike, At: now.Add(-time.Minute).Unix()}
	given, failed, pending, stopped, fromDocketFailed := sent, sent, sent, sent, sent
	given.Done, given.OK, given.Note = true, true, "told the session in bay/b9"
	failed.Done, failed.Note = true, "the session in bay/b9 was not told, because its input box holds typed text"
	stopped.PID = 999999
	fromDocketFailed.Done, fromDocketFailed.From, fromDocketFailed.Note = true, fromDocket, "x"
	earlier := tellStatus{ID: "m0", Area: "tooling", From: fromMike, At: now.Add(-time.Hour).Unix(), Done: true, Note: "y"}
	cases := []struct {
		area    string
		s       areaSession
		found   bool
		last    tellStatus
		unsent  tellStatus
		reports int
		want    string
	}{
		{"tooling", areaSession{}, false, tellStatus{}, tellStatus{}, 0, "area session: not known yet"},
		{"tooling", areaSession{}, true, tellStatus{}, tellStatus{}, 0, "no area session; t starts one"},
		{"tooling", areaSession{Ref: "bay/b9"}, true, tellStatus{}, tellStatus{}, 0, "no agent in bay/b9; t starts one"},
		{"tooling", areaSession{Ref: "bay/b9", Pane: "%1", Working: true}, true, tellStatus{}, tellStatus{}, 0, "area session: working"},
		{"tooling", areaSession{Ref: "bay/b9", Pane: "%1", Active: now.Add(-4 * time.Minute)}, true, tellStatus{}, tellStatus{}, 0, "area session: waiting, active 4m ago"},
		{"tooling", areaSession{Ref: "bay/b9", Pane: "%1", Active: now.Add(-2 * time.Hour)}, true, tellStatus{}, tellStatus{}, 3, "area session: waiting, active 2h ago; t may start a new one|3 reports"},
		{"tooling", areaSession{Ref: "bay/b9", Pane: "%1", Working: true}, true, given, tellStatus{}, 1, "area session: working|message of 10:41: told the session in bay/b9|1 report"},
		{"tooling", areaSession{Ref: "bay/b9", Pane: "%1"}, true, pending, tellStatus{}, 0, "area session: waiting|message of 10:41: being given"},
		{"tooling", areaSession{Ref: "bay/b9", Pane: "%1"}, true, stopped, tellStatus{}, 0, "area session: waiting|message of 10:41: the process giving it stopped part-way; it is being continued"},
		{"tooling", areaSession{Ref: "bay/b9", Pane: "%1"}, true, failed, failed, 0, "area session: waiting|message of 10:41 not given: the session in bay/b9 was not told, because its input box holds typed text; t types it again"},
		{"tooling", areaSession{Ref: "bay/b9", Pane: "%1"}, true, fromDocketFailed, earlier, 0, "area session: waiting|message of 10:41 not given: x|earlier message of 09:42 not given: y; t types it again"},
		{docket.RootItem, areaSession{Pane: "%7", Active: now.Add(-3 * time.Hour)}, true, tellStatus{}, tellStatus{}, 0, "desk session: waiting, active 3h ago"},
		{docket.RootItem, areaSession{}, true, tellStatus{}, tellStatus{}, 0, "no desk session; t starts one"},
	}
	for _, c := range cases {
		if c.last.Area != "" {
			c.last.Area = c.area
		}
		got := strings.Join(areaSessionLines(c.area, c.s, c.found, c.last, c.unsent, c.reports, now), "|")
		if got != c.want {
			t.Errorf("%+v:\n got  %q\n want %q", c.s, got, c.want)
		}
	}
}

func TestRunTellContinuesAndKeepsWhatWasNotGiven(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	recent := areaSession{Ref: "bay/b9", Surface: "agent", Pane: "%1", Active: now}
	sent := tellStatus{ID: "m1", Area: "tooling", Text: "hello", From: fromMike, At: now.Unix()}
	if st := lastMessage("tooling", sent, now); st.Done || st.Text != "hello" {
		t.Errorf("before the command writes: %+v", st)
	}
	if st := lastMessage("tooling", sent, now.Add(sentSilence+time.Second)); !st.Done || st.OK {
		t.Errorf("long after: %+v", st)
	}

	f := newFake(recent)
	f.notTold = "its pane is in tmux's copy mode"
	te := f.teller(now, true)
	if r, err := runTell(te, "tooling", "hello", fromMike, "m1"); err != nil || r.OK {
		t.Fatalf("runTell: %+v, %v", r, err)
	}
	if got := unsentMessage("tooling", tellStatus{}); got != "hello" {
		t.Errorf("unsent = %q", got)
	}
	r, _ := runTell(te, "tooling", "hello", fromMike, "m1")
	if len(f.calls) != 1 || !strings.Contains(r.Note, "given earlier") {
		t.Errorf("rerun: %q, %+v", f.calls, r)
	}
	// A later message from another sender leaves the unsent one offered.
	f.notTold = ""
	if _, err := runTell(te, "tooling", "a notice", fromDocket, "m2"); err != nil {
		t.Fatal(err)
	}
	if got := unsentMessage("tooling", tellStatus{}); got != "hello" {
		t.Errorf("unsent after a notice = %q", got)
	}
	// A message from the page that is given clears it.
	if _, err := runTell(te, "tooling", "hello again", fromMike, "m3"); err != nil {
		t.Fatal(err)
	}
	if got := unsentMessage("tooling", tellStatus{}); got != "" {
		t.Errorf("unsent after a given message = %q", got)
	}

	// A run that stopped while replacing is continued by the next run,
	// whatever its message, before that message is given.
	f = newFake(oldAgent)
	f.panes["agent-2"] = "%2"
	stoppedAt := attempt{Kind: kindReplace, Step: stepStarted, Old: oldAgent, Before: []string{"agent", "shell"}, New: newSession{Ref: "bay/b9", Surface: "agent-2", Pane: "%2"}}
	if err := writeTellStatus(tellStatus{ID: "m4", Area: "tooling", Text: "x y", From: fromMike, At: now.Unix(), PID: 999999, Attempt: &stoppedAt}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tellFile("tooling", ".json.999999.tmp"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	f.found = areaSession{Ref: "bay/b9", Surface: "agent", Pane: "%2", Active: now}
	te = f.teller(now, true)
	if _, err := runTell(te, "tooling", "later", fromMike, "m5"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.calls, "|"); got != "alive %2|quiet|record c1 end|close agent|rename agent-2 agent|tell %2 later" {
		t.Errorf("continued: %q", got)
	}
	if _, err := os.Stat(tellFile("tooling", ".json.999999.tmp")); err == nil {
		t.Error("a half-written file of an ended process was left")
	}
}

func TestHoldsMessageMatchesAWholeMessage(t *testing.T) {
	data := []byte(`{"type":"user","message":{"role":"user","content":"ok then, go"}}` + "\n")
	if holdsMessage(data, "ok") {
		t.Error("a short message was found inside a longer one")
	}
	if !holdsMessage(data, "ok then, go") {
		t.Error("the whole message was not found")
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
		{"a running subagent", screen("", false, plainFooter, "", "  ⏺ main", "  ◯ general-purpose  waiting on 1 shell · since 10:31 AM"), false, "⏺ main"},
		{"a monitor", screen("", false, "  ⏵⏵ auto mode on · 1 monitor · ← 5 agents"), false, "1 monitor"},
		{"a narrow pane that drops parts", screen("", false, "  ⏵⏵ auto mode on · 1 sh…"), false, "1 sh…"},
		{"an unknown wording", screen("", false, "  ⏵⏵ auto mode on · 1 wakeup scheduled"), false, "not known to mean it is quiet"},
		{"shortcuts hint", screen("", false, "  ? for shortcuts"), true, ""},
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

func TestJSONTextMatchesWhatClaudeCodeWrites(t *testing.T) {
	for text, want := range map[string]string{
		`a "quoted" <b> & c\d`: `a \"quoted\" <b> & c\\d`,
		"plain":                "plain",
	} {
		if got := string(jsonText(text)); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}
