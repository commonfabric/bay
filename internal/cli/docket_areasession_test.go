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
	unsure   bool   // a tell that fails may have arrived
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
		tell: func(s areaSession, line string) tellResult {
			f.calls = append(f.calls, "tell "+s.Pane+" "+line)
			return tellResult{OK: f.notTold == "", Unsure: f.unsure, Note: f.notTold}
		},
		holds: func(s areaSession, text string, _ time.Time) bool { return f.holds },
		start: func(area string, s areaSession, prompt string) error {
			f.calls = append(f.calls, "start "+area+" in "+s.Ref)
			f.found = f.started
			return nil
		},
		alive: func(area, text string, _ time.Time) error {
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
		{"one of several agents in the bay", areaSession{Ref: "bay/b9", Surface: "agent", Several: true, Pane: "%1"}, "tell %1 hi", "told the session in bay/b9 (surface agent)"},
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
	// A line that was pasted and not sent may still arrive.
	f = &fakeTeller{found: areaSession{Ref: "bay/b9", Pane: "%1"}, notTold: lineLeft, unsure: true}
	if r, _ := f.teller(now, true).tellArea("tooling", "hi", fromMike, nil); r.OK || !r.Unsure || r.Note != "the session in bay/b9: "+lineLeft {
		t.Errorf("left in the box: %+v", r)
	}
}

func TestTellPaneChecksThatTheLineLeft(t *testing.T) {
	shortEcho(t)
	const line = "read the reports"
	box := func(text string) string { return claudeScreen(fullRule, "❯ "+text) }
	for _, c := range []struct {
		name   string
		after  fakePane // the pane once Enter was pressed
		result string
		note   string
	}{
		{"it left", fakePane{screen: box("")}, "ok", ""},
		{"it left, and someone types", fakePane{screen: box("wait")}, "ok", ""},
		{"a prompt shows", fakePane{screen: prompt(fullRule, "❯")}, "ok", ""},
		{"it stays", fakePane{screen: box(line)}, "unsure", lineLeft},
		{"the screen cannot be read", fakePane{screen: box(""), fail: "capture-pane"}, "unsure", lineUnknown},
		{"the pane is gone", fakePane{screen: box(""), fail: "display-message"}, "unsure", lineUnknown},
		{"copy mode", fakePane{screen: box(""), mode: "1"}, "unsure", lineUnknown},
	} {
		pane := &fakePane{width: 40, screen: box(""), shows: box}
		r := tellPane(areaSession{Pane: "%9"}, line, func(args ...string) (string, error) {
			out, err := pane.tmux(args...)
			if args[0] == "send-keys" {
				pane.screen, pane.mode, pane.fail = c.after.screen, c.after.mode, c.after.fail
			}
			return out, err
		})
		got := "not given"
		if r.OK {
			got = "ok"
		} else if r.Unsure {
			got = "unsure"
		}
		if got != c.result || !strings.HasPrefix(r.Note, c.note) || pane.sent != line {
			t.Errorf("%s: %+v, sent %q", c.name, r, pane.sent)
		}
	}
	// Enter does not take away the short form of a long line.
	pane := &fakePane{width: 40, screen: box(""), shows: func(string) string { return box("[Pasted text #1]") }}
	r := tellPane(areaSession{Pane: "%9"}, strings.Repeat("long ", 200), pane.tmux)
	if r.OK || !r.Unsure || !strings.HasPrefix(r.Note, lineLeft) || pane.sent == "" {
		t.Errorf("a long line stays: %+v, sent %.20q", r, pane.sent)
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
	none := tellMessages{}
	b9 := areaSession{Ref: "bay/b9", Pane: "%1"}
	cases := []struct {
		area    string
		s       areaSession
		found   bool
		msgs    tellMessages
		reports int
		want    string
	}{
		{"tooling", areaSession{}, false, none, 0, "area session: not known yet"},
		{"tooling", areaSession{}, true, none, 0, "no area session"},
		{"tooling", areaSession{Ref: "bay/b9"}, true, none, 0, "no agent in bay/b9"},
		{"tooling", areaSession{Ref: "bay/b9", Pane: "%1", Working: true}, true, none, 0, "area session: working"},
		{"tooling", areaSession{Ref: "bay/b9", Pane: "%1", Active: now.Add(-2 * time.Hour)}, true, none, 3, "area session: waiting, active 2h ago|3 reports"},
		{"tooling", areaSession{Ref: "bay/b9", Pane: "%1", Working: true}, true, tellMessages{Last: given}, 1, "area session: working|message of 10:41: told the session in bay/b9|1 report"},
		{"tooling", b9, true, tellMessages{Last: pending}, 0, "area session: waiting|message of 10:41: being given"},
		{"tooling", b9, true, tellMessages{Last: stopped}, 0, "area session: waiting|message of 10:41: the process giving it stopped part-way; the next bay docket tell to this area settles it"},
		{"tooling", b9, true, tellMessages{Last: unsure, Undelivered: 2}, 0, "area session: waiting|message of 10:41 may not have arrived: z|2 other messages of the last day not delivered; they are in " + tellFile("tooling", ".log")},
		{"tooling", b9, true, tellMessages{Last: failed}, 0, "area session: waiting|message of 10:41 not given: the session in bay/b9 was not told, because its input box holds typed text"},
		{"tooling", b9, true, tellMessages{Last: fromDocketFailed, Undelivered: 1}, 0, "area session: waiting|message of 10:41 not given: x|1 other message of the last day not delivered; it is in " + tellFile("tooling", ".log")},
		{docket.RootItem, areaSession{Pane: "%7", Active: now.Add(-3 * time.Hour)}, true, none, 0, "desk session: waiting, active 3h ago"},
		{docket.RootItem, areaSession{}, true, none, 0, "no desk session"},
	}
	for _, c := range cases {
		got := strings.Join(areaSessionLines(c.area, c.s, c.found, c.msgs, c.reports, now), "|")
		if got != c.want {
			t.Errorf("%+v:\n got  %q\n want %q", c.s, got, c.want)
		}
	}
}

// tellLogStates is each message in the area's log as id=outcome.
func tellLogStates(area string) string {
	var out []string
	for _, st := range readTellLog(area) {
		state := "pending"
		switch {
		case st.OK:
			state = "ok"
		case st.Unsure:
			state = "unsure"
		case st.Done:
			state = "not-given"
		}
		out = append(out, st.ID+"="+state)
	}
	return strings.Join(out, " ")
}

func TestRunTellKeepsALogOfMessages(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	session := areaSession{Ref: "bay/b9", Pane: "%1", Conversation: "c1", Active: now}
	// A refused message is given again under its id.
	f := &fakeTeller{found: session, notTold: "its pane is in tmux's copy mode"}
	te := f.teller(time.Now(), true)
	if r, err := runTell(te, "tooling", "hello", fromMike, "m1"); err != nil || r.OK {
		t.Fatalf("runTell: %+v, %v", r, err)
	}
	if m := pageMessages("tooling"); m.Last.Text != "hello" || m.Last.OK {
		t.Errorf("last = %+v", m.Last)
	}
	f.notTold = ""
	if _, err := runTell(te, "tooling", "a notice", fromDocket, "m2"); err != nil {
		t.Fatal(err)
	}
	if m := pageMessages("tooling"); m.Last.ID != "m2" || m.Undelivered != 1 {
		t.Errorf("after a notice = %+v", m)
	}
	if r, err := runTell(te, "tooling", "hello, edited", fromMike, "m1"); err != nil || !r.OK {
		t.Fatalf("given again: %+v, %v", r, err)
	}
	if m := pageMessages("tooling"); m.Undelivered != 0 {
		t.Errorf("after it was given: %+v", m)
	}

	// P: an earlier message's id is checked against the whole log, not
	// only the last message.
	f.calls = nil
	if r, _ := runTell(te, "tooling", "hello, edited", fromMike, "m1"); len(f.calls) != 0 || !strings.Contains(r.Note, "given earlier") {
		t.Errorf("rerun of an earlier message: %q, %+v", f.calls, r)
	}
	if got := tellLogStates("tooling"); got != "m1=ok m2=ok" {
		t.Errorf("log = %s", got)
	}

	// A line that was pasted and not sent is not given again under its id.
	f.notTold, f.unsure = lineLeft, true
	if r, _ := runTell(te, "tooling", "left", fromMike, "m3"); r.OK || !r.Unsure {
		t.Errorf("left in the box: %+v", r)
	}
	f.calls, f.notTold, f.unsure = nil, "", false
	if r, _ := runTell(te, "tooling", "left", fromMike, "m3"); len(f.calls) != 0 || r.OK || !r.Unsure || !strings.Contains(r.Note, "nothing was given now") {
		t.Errorf("rerun of it: %q, %+v", f.calls, r)
	}
}

func TestRunTellNeverTypesAnOldMessage(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	session := areaSession{Ref: "bay/b9", Pane: "%1", Conversation: "c1", Active: now}
	yesterday := time.Now().Add(-20 * time.Hour).Unix()
	// Q: a message from yesterday whose run stopped before it wrote an
	// attempt; and R: one whose run stopped after it began typing.
	for _, st := range []tellStatus{
		{ID: "q", Area: "tooling", Text: "yesterday", From: fromMike, At: yesterday, PID: 999999},
		{ID: "r", Area: "tooling", Text: "typing", From: fromMike, At: yesterday, PID: 999999, Attempt: &attempt{Kind: kindType, Conversation: "c1", At: yesterday}},
	} {
		if err := writeTellStatus(st); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(tellFile("tooling", ".log.999999.tmp"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// A line cut short by a killed writer ends the log.
	torn, err := os.OpenFile(tellFile("tooling", ".log"), os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := torn.WriteString(`{"id":"torn","area":"tool`); err != nil {
		t.Fatal(err)
	}
	torn.Close()
	f := &fakeTeller{found: session}
	if _, err := runTell(f.teller(time.Now(), true), "tooling", "today", fromMike, "m"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.calls, "|"); got != "tell %1 today" {
		t.Errorf("calls = %q", got)
	}
	// R: the settled outcome is kept beside the new message's.
	if got := tellLogStates("tooling"); got != "q=not-given r=unsure m=ok" {
		t.Errorf("log = %s", got)
	}
	m := pageMessages("tooling")
	if m.Last.ID != "m" || m.Undelivered != 2 {
		t.Errorf("page: %+v", m)
	}
	if _, err := os.Stat(tellFile("tooling", ".log.999999.tmp")); err == nil {
		t.Error("a half-written file of an ended process was left")
	}

	// A recent stopped message is settled from the session as found now.
	f = &fakeTeller{found: session, holds: true}
	stoppedAt := attempt{Kind: kindType, Conversation: "c1", At: time.Now().Unix()}
	if err := writeTellStatus(tellStatus{ID: "s", Area: "tooling", Text: "x y", From: fromMike, At: time.Now().Unix(), PID: 999999, Attempt: &stoppedAt}); err != nil {
		t.Fatal(err)
	}
	if _, err := runTell(f.teller(time.Now(), true), "tooling", "later", fromMike, "t"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.calls, "|"); got != "tell %1 later" {
		t.Errorf("settled: %q", got)
	}
	if got := tellLogStates("tooling"); got != "q=not-given r=unsure m=ok s=ok t=ok" {
		t.Errorf("log = %s", got)
	}

	// Messages older than a day leave the log.
	if err := pruneTellLog("tooling", time.Now().Add(5*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := tellLogStates("tooling"); got != "m=ok s=ok t=ok" {
		t.Errorf("after pruning: %s", got)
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
