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

// fakeTeller acts out an areaTeller and records what it did.
type fakeTeller struct {
	calls []string
	saves []attempt
	found areaSession // what find returns; start changes it to started
	// started is the session start makes.
	started  areaSession
	notAlive string // why alive fails, or ""
	notTold  string // why tell fails, or ""
	holds    bool   // what holds answers
	// stopAt makes save panic with errStopped once it has saved an attempt
	// of that kind, as if the run were killed then.
	stopAt  string
	stopped attempt
}

var errStopped = errors.New("stopped")

func (f *fakeTeller) teller(now time.Time, role bool) areaTeller {
	return areaTeller{
		now:     func() time.Time { return now },
		hasRole: func() bool { return role },
		find:    func(string) (areaSession, error) { return f.found, nil },
		tell: func(s areaSession, line string) (string, bool) {
			f.calls = append(f.calls, "tell "+s.Pane+" "+line)
			return f.notTold, f.notTold == ""
		},
		holds: func(s areaSession, text string) bool { return f.holds },
		start: func(area string, s areaSession, prompt string) error {
			f.calls = append(f.calls, "start "+area+" in "+s.Ref)
			f.found = f.started
			return nil
		},
		alive: func(area, text string) error {
			f.calls = append(f.calls, "alive")
			if f.notAlive != "" {
				return errors.New(f.notAlive)
			}
			return nil
		},
		save: func(a attempt) error {
			f.saves = append(f.saves, a)
			if a.Kind == f.stopAt {
				f.stopped = a
				panic(errStopped)
			}
			return nil
		},
	}
}

var now = time.Date(2026, 12, 2, 10, 0, 0, 0, time.Local)

func TestTellAreaTellsOrStartsAndNeverCloses(t *testing.T) {
	cases := []struct {
		name  string
		found areaSession
		want  string
		note  string
	}{
		{"working", areaSession{Ref: "bay/b9", Pane: "%1", Working: true}, "tell %1 hi", "told the session in bay/b9"},
		{"idle for hours: told, not replaced", areaSession{Ref: "bay/b9", Pane: "%1", Active: now.Add(-5 * time.Hour)}, "tell %1 hi", "told the session in bay/b9"},
		{"the desk, idle for hours", areaSession{Pane: "%7", Active: now.Add(-5 * time.Hour)}, "tell %7 hi", "told the desk"},
		{"a bay in which no Claude runs", areaSession{Ref: "bay/b9"}, "start tooling in bay/b9|alive", "started the session in bay/b9"},
		{"no bay", areaSession{}, "start tooling in |alive", "started the session in bay/b2000"},
	}
	for _, c := range cases {
		f := &fakeTeller{found: c.found, started: areaSession{Ref: "bay/b2000", Pane: "%5"}}
		if c.found.Ref != "" {
			f.started.Ref = c.found.Ref
		}
		area := "tooling"
		if c.found.Ref == "" && c.found.Pane != "" {
			area = docket.RootItem
		}
		r, err := f.teller(now, true).tellArea(area, "  hi  ", fromMike, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got := strings.Join(f.calls, "|"); got != c.want {
			t.Errorf("%s:\n got  %q\n want %q", c.name, got, c.want)
		}
		if !r.OK || !strings.Contains(r.Note, c.note) {
			t.Errorf("%s: %+v, want OK and %q", c.name, r, c.note)
		}
	}
	// A session that does not show the message is left alone, and the
	// message is reported as possibly given, not offered again.
	f := &fakeTeller{found: areaSession{Ref: "bay/b9"}, started: areaSession{Ref: "bay/b9", Pane: "%2"}, notAlive: "after 1m30s its conversation does not show the message"}
	r, _ := f.teller(now, true).tellArea("tooling", "hi", fromMike, nil)
	if r.OK || !r.Unsure || strings.Join(f.calls, "|") != "start tooling in bay/b9|alive" {
		t.Errorf("not seen to start: %+v, %q", r, f.calls)
	}
	// A refused line is reported as not given.
	f = &fakeTeller{found: areaSession{Ref: "bay/b9", Pane: "%1"}, notTold: "its pane is in tmux's copy mode"}
	if r, _ := f.teller(now, true).tellArea("tooling", "hi", fromMike, nil); r.OK || r.Unsure || !strings.Contains(r.Note, "copy mode") {
		t.Errorf("refused: %+v", r)
	}
}

func TestTellAreaRefuses(t *testing.T) {
	f := &fakeTeller{}
	if _, err := f.teller(now, false).tellArea("tooling", "hello", fromMike, nil); err == nil || !strings.Contains(err.Error(), areaRoleFile) {
		t.Errorf("without the role file: %v", err)
	}
	for _, line := range []string{"   ", "/exit", "!rm -rf x", "two\nlines", "a\x1bb", "a\u2028b", strings.Repeat("x", openingLimit)} {
		if _, err := f.teller(now, true).tellArea("tooling", line, fromMike, nil); err == nil {
			t.Errorf("%q was sent", line)
		}
	}
	te := f.teller(now, true)
	te.find = func(string) (areaSession, error) {
		return areaSession{}, errors.New("several panes of bay/b9 run Claude")
	}
	if _, err := te.tellArea("tooling", "hello", fromMike, nil); err == nil || !strings.Contains(err.Error(), "cannot be known") {
		t.Errorf("lookup failed: %v", err)
	}
	if len(f.calls) != 0 {
		t.Errorf("calls = %q", f.calls)
	}
	for _, line := range []string{"-R dash first", "ends with a semicolon;"} {
		if err := checkMessage(line); err != nil {
			t.Errorf("%q: %v", line, err)
		}
	}
}

// TestTellAreaSettlesAStoppedRun stops a run where it writes down what it
// is about to do, then runs it again, and checks that the message is not
// given twice and that nothing is typed from what an old or changed
// session was.
func TestTellAreaSettlesAStoppedRun(t *testing.T) {
	session := areaSession{Ref: "bay/b9", Pane: "%1", Conversation: "c1"}
	stop := func(f *fakeTeller) attempt {
		func() {
			defer func() {
				if r := recover(); r != errStopped {
					t.Errorf("not stopped: %v", r)
				}
			}()
			_, _ = f.teller(now, true).tellArea("tooling", "hi", fromMike, nil)
		}()
		f.calls, f.stopAt = nil, ""
		return f.stopped
	}
	cases := []struct {
		name   string
		kind   string
		found  areaSession
		change func(*fakeTeller, *attempt)
		want   string
		ok     bool
		unsure bool
	}{
		{"typing, and the session holds it", kindType, session, func(f *fakeTeller, a *attempt) { f.holds = true }, "", true, false},
		{"typing, and the session does not hold it", kindType, session, nil, "tell %1 hi", true, false},
		{"typing, and the area's session is another one now", kindType, session, func(f *fakeTeller, a *attempt) {
			f.found = areaSession{Ref: "bay/b9", Pane: "%1", Conversation: "c2"}
		}, "", false, true},
		{"typing, too long ago", kindType, session, func(f *fakeTeller, a *attempt) { a.At = now.Add(-time.Hour).Unix() }, "", false, true},
		{"starting, and nothing started", kindStart, areaSession{Ref: "bay/b9"}, func(f *fakeTeller, a *attempt) { f.found = areaSession{Ref: "bay/b9"} }, "start tooling in bay/b9|alive", true, false},
		{"starting, and the new session holds it", kindStart, areaSession{Ref: "bay/b9"}, func(f *fakeTeller, a *attempt) {
			f.found, f.holds = areaSession{Ref: "bay/b9", Pane: "%2", Conversation: "n1"}, true
		}, "", true, false},
		{"starting, and a session runs without it", kindStart, areaSession{Ref: "bay/b9"}, func(f *fakeTeller, a *attempt) {
			f.found = areaSession{Ref: "bay/b9", Pane: "%2", Conversation: "n1"}
		}, "", false, true},
	}
	for _, c := range cases {
		f := &fakeTeller{found: c.found, started: areaSession{Ref: "bay/b9", Pane: "%2"}, stopAt: c.kind}
		a := stop(f)
		if c.change != nil {
			c.change(f, &a)
		}
		r, err := f.teller(now, true).tellArea("tooling", "hi", fromMike, &a)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if got := strings.Join(f.calls, "|"); got != c.want {
			t.Errorf("%s: calls %q, want %q", c.name, got, c.want)
		}
		if r.OK != c.ok || r.Unsure != c.unsure {
			t.Errorf("%s: %+v", c.name, r)
		}
	}
}

func TestAreaSessionLines(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 42, 0, 0, time.Local)
	sent := tellStatus{ID: "m1", Area: "tooling", From: fromMike, At: now.Add(-time.Minute).Unix()}
	given, failed, pending, stopped, unsure, fromDocketFailed := sent, sent, sent, sent, sent, sent
	given.Done, given.OK, given.Note = true, true, "told the session in bay/b9"
	failed.Done, failed.Note = true, "the session in bay/b9 was not told, because its input box holds typed text"
	stopped.PID = 999999
	unsure.Done, unsure.Unsure, unsure.Note = true, true, "z"
	fromDocketFailed.Done, fromDocketFailed.From, fromDocketFailed.Note = true, fromDocket, "x"
	earlier := tellStatus{ID: "m0", Area: "tooling", From: fromMike, At: now.Add(-time.Hour).Unix(), Done: true, Note: "y"}
	none := tellStatus{}
	cases := []struct {
		area         string
		s            areaSession
		found        bool
		last, unsent tellStatus
		reports      int
		want         string
	}{
		{"tooling", areaSession{}, false, none, none, 0, "area session: not known yet"},
		{"tooling", areaSession{}, true, none, none, 0, "no area session; t starts one"},
		{"tooling", areaSession{Ref: "bay/b9"}, true, none, none, 0, "no agent in bay/b9; t starts one"},
		{"tooling", areaSession{Ref: "bay/b9", Pane: "%1", Working: true}, true, none, none, 0, "area session: working"},
		{"tooling", areaSession{Ref: "bay/b9", Pane: "%1", Active: now.Add(-2 * time.Hour)}, true, none, none, 3, "area session: waiting, active 2h ago|3 reports"},
		{"tooling", areaSession{Ref: "bay/b9", Pane: "%1", Working: true}, true, given, none, 1, "area session: working|message of 10:41: told the session in bay/b9|1 report"},
		{"tooling", areaSession{Ref: "bay/b9", Pane: "%1"}, true, pending, none, 0, "area session: waiting|message of 10:41: being given"},
		{"tooling", areaSession{Ref: "bay/b9", Pane: "%1"}, true, stopped, none, 0, "area session: waiting|message of 10:41: the process giving it stopped part-way; whether it arrived is being checked"},
		{"tooling", areaSession{Ref: "bay/b9", Pane: "%1"}, true, unsure, none, 0, "area session: waiting|message of 10:41 may not have arrived: z"},
		{"tooling", areaSession{Ref: "bay/b9", Pane: "%1"}, true, failed, failed, 0, "area session: waiting|message of 10:41 not given: the session in bay/b9 was not told, because its input box holds typed text; t types it again"},
		{"tooling", areaSession{Ref: "bay/b9", Pane: "%1"}, true, fromDocketFailed, earlier, 0, "area session: waiting|message of 10:41 not given: x|earlier message of 09:42 not given: y; t types it again"},
		{docket.RootItem, areaSession{Pane: "%7", Active: now.Add(-3 * time.Hour)}, true, none, none, 0, "desk session: waiting, active 3h ago"},
		{docket.RootItem, areaSession{}, true, none, none, 0, "no desk session; t starts one"},
	}
	for _, c := range cases {
		got := strings.Join(areaSessionLines(c.area, c.s, c.found, c.last, c.unsent, c.reports, now), "|")
		if got != c.want {
			t.Errorf("%+v:\n got  %q\n want %q", c.s, got, c.want)
		}
	}
}

func TestRunTellSettlesAndKeepsWhatWasNotGiven(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	recent := areaSession{Ref: "bay/b9", Pane: "%1", Conversation: "c1", Active: now}
	sent := tellStatus{ID: "m1", Area: "tooling", Text: "hello", From: fromMike, At: now.Unix()}
	if st := lastMessage("tooling", sent, now); st.Done || st.Text != "hello" {
		t.Errorf("before the command writes: %+v", st)
	}
	if st := lastMessage("tooling", sent, now.Add(sentSilence+time.Second)); !st.Done || st.OK {
		t.Errorf("long after: %+v", st)
	}

	f := &fakeTeller{found: recent, notTold: "its pane is in tmux's copy mode"}
	te := f.teller(time.Now(), true)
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
	f.notTold = ""
	if _, err := runTell(te, "tooling", "a notice", fromDocket, "m2"); err != nil {
		t.Fatal(err)
	}
	if got := unsentMessage("tooling", tellStatus{}); got != "hello" {
		t.Errorf("unsent after a notice = %q", got)
	}
	if _, err := runTell(te, "tooling", "hello again", fromMike, "m3"); err != nil {
		t.Fatal(err)
	}
	if got := unsentMessage("tooling", tellStatus{}); got != "" {
		t.Errorf("unsent after a given message = %q", got)
	}

	// A run that stopped while typing is settled by the next run, whatever
	// its message, before that message is given.
	f = &fakeTeller{found: recent, holds: true}
	stoppedAt := attempt{Kind: kindType, Conversation: "c1", At: time.Now().Unix()}
	if err := writeTellStatus(tellStatus{ID: "m4", Area: "tooling", Text: "x y", From: fromMike, At: now.Unix(), PID: 999999, Attempt: &stoppedAt}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tellFile("tooling", ".json.999999.tmp"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runTell(f.teller(time.Now(), true), "tooling", "later", fromMike, "m5"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.calls, "|"); got != "tell %1 later" {
		t.Errorf("settled: %q", got)
	}
	if _, err := os.Stat(tellFile("tooling", ".json.999999.tmp")); err == nil {
		t.Error("a half-written file of an ended process was left")
	}
}

func TestProcessRecordOf(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".claude2", "sessions")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "42.json"), []byte(`{"pid":42,"status":"busy","sessionId":"c9"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if rec, err := processRecordOf(42); err != nil || rec.Status != "busy" || rec.Conversation != "c9" {
		t.Errorf("42: %+v, %v", rec, err)
	}
	if _, err := processRecordOf(43); err == nil {
		t.Error("found a record for a pid no file names")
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
