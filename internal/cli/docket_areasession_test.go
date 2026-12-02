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
	calls []string
	// quietAnswers are what quiet answers, in turn, as why it refuses;
	// "" allows closing. Past the end it allows closing.
	quietAnswers []string
	noRecord     bool   // record fails
	notAlive     string // why alive fails, or ""
	notTold      string // why tell fails, or ""
}

func (f *fakeTeller) teller(s areaSession, now time.Time, role bool) areaTeller {
	return areaTeller{
		now:     func() time.Time { return now },
		hasRole: func() bool { return role },
		find:    func(string) (areaSession, error) { return s, nil },
		tell: func(s areaSession, line string) (string, bool) {
			f.calls = append(f.calls, "tell "+s.Pane+" "+line)
			return f.notTold, f.notTold == ""
		},
		startIn: func(ref, prompt string) (newSession, error) {
			f.calls = append(f.calls, "startIn "+ref+" "+prompt)
			return newSession{Ref: ref, Surface: "agent-2", Pane: "%2"}, nil
		},
		alive: func(n newSession, text string) error {
			f.calls = append(f.calls, "alive "+n.Pane+" "+text)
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
		record: func(area string, s areaSession, event string) error {
			if f.noRecord {
				return errors.New("docket refused")
			}
			f.calls = append(f.calls, "record "+area+" "+s.Conversation+" "+event)
			return nil
		},
		closeSurface: func(ref, surface, pane string) error {
			f.calls = append(f.calls, "close "+ref+" "+surface+" "+pane)
			return nil
		},
		rename: func(ref, from, to string) error {
			f.calls = append(f.calls, "rename "+from+" "+to)
			return nil
		},
		startBay: func(area, prompt string) (newSession, error) {
			f.calls = append(f.calls, "startBay "+area+" "+prompt)
			return newSession{Ref: "bay/b2000", Surface: "agent", Pane: "%5"}, nil
		},
		startDesk: func(prompt string) (newSession, error) {
			f.calls = append(f.calls, "startDesk "+prompt)
			return newSession{Pane: "%8"}, nil
		},
	}
}

func TestTellAreaChoosesTellOrStart(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.Local)
	prompt := areaPrompt("tooling", "what is stalled?", fromMike)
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
		{"waiting, old and quiet: the new one runs with the message before the old one is recorded and closed",
			areaSession{Ref: "bay/b9", Surface: "agent", Pane: "%1", Active: now.Add(-2 * time.Hour), Conversation: "c1"},
			[]string{"quiet", "startIn bay/b9 " + prompt, "alive %2 what is stalled?", "quiet", "record tooling c1 end", "close bay/b9 agent %1", "rename agent-2 agent"},
			"last active 2h ago and is closed"},
		{"a bay with no agent", areaSession{Ref: "bay/b9"},
			[]string{"startIn bay/b9 " + prompt, "alive %2 what is stalled?"}, "started a session in bay/b9"},
		{"no bay", areaSession{},
			[]string{"startBay tooling " + prompt, "alive %5 what is stalled?"}, "started a session in bay/b2000"},
	}
	for _, c := range cases {
		f := &fakeTeller{}
		r, err := f.teller(c.s, now, true).tellArea("tooling", "  what is stalled?  ", fromMike)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if strings.Join(f.calls, "|") != strings.Join(c.want, "|") {
			t.Errorf("%s: calls = %q, want %q", c.name, f.calls, c.want)
		}
		if !r.OK || !strings.Contains(r.Note, c.note) {
			t.Errorf("%s: %+v, want OK and a note containing %q", c.name, r, c.note)
		}
	}
}

func TestTellAreaTheDeskIsNeverReplaced(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.Local)
	for _, active := range []time.Duration{time.Minute, 3 * time.Hour} {
		f := &fakeTeller{}
		r, err := f.teller(areaSession{Pane: "%7", Active: now.Add(-active), Conversation: "d1"}, now, true).tellArea(docket.RootItem, "hello", fromMike)
		if err != nil || !r.OK || strings.Join(f.calls, "|") != "tell %7 hello" {
			t.Errorf("desk active %s ago: %+v, %v, %q", active, r, err, f.calls)
		}
	}
	f := &fakeTeller{}
	r, _ := f.teller(areaSession{}, now, true).tellArea(docket.RootItem, "hello", fromMike)
	if strings.Join(f.calls, "|") != "startDesk "+areaPrompt(docket.RootItem, "hello", fromMike)+"|alive %8 hello" || !r.OK || r.Note != "started the desk" {
		t.Errorf("no desk: %q, %+v", f.calls, r)
	}
	f = &fakeTeller{notAlive: "its Claude process exited"}
	r, _ = f.teller(areaSession{}, now, true).tellArea(docket.RootItem, "hello", fromMike)
	if r.OK || !strings.Contains(r.Note, "its Claude process exited") {
		t.Errorf("a desk that did not start: %+v", r)
	}
}

func TestTellAreaRefuses(t *testing.T) {
	now := time.Now()
	f := &fakeTeller{}
	if _, err := f.teller(areaSession{}, now, false).tellArea("tooling", "hello", fromMike); err == nil || !strings.Contains(err.Error(), areaRoleFile) {
		t.Errorf("without the role file: %v", err)
	}
	for _, line := range []string{"   ", "/exit", "!rm -rf x", "two\nlines", "a\x1bb", "a\u2028b", strings.Repeat("x", openingLimit)} {
		if _, err := f.teller(areaSession{}, now, true).tellArea("tooling", line, fromMike); err == nil {
			t.Errorf("%q was sent", line)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("calls = %q", f.calls)
	}
	// A session that cannot be found is neither told nor started.
	te := f.teller(areaSession{}, now, true)
	te.find = func(string) (areaSession, error) { return areaSession{}, errors.New("several surfaces run Claude") }
	if _, err := te.tellArea("tooling", "hello", fromMike); err == nil || !strings.Contains(err.Error(), "cannot be known") || len(f.calls) != 0 {
		t.Errorf("lookup failed: %v, %q", err, f.calls)
	}
	// A failure to start a session in an empty bay is an error.
	te = f.teller(areaSession{Ref: "bay/b9"}, now, true)
	te.startIn = func(string, string) (newSession, error) { return newSession{}, errors.New("no room") }
	if _, err := te.tellArea("tooling", "hello", fromMike); err == nil || len(f.calls) != 0 {
		t.Errorf("start failed: %v, %q", err, f.calls)
	}
	// A message that begins with a dash or ends with a semicolon is text.
	for _, line := range []string{"-R dash first", "ends with a semicolon;"} {
		if err := checkMessage(line); err != nil {
			t.Errorf("%q: %v", line, err)
		}
	}
}

func TestTellAreaKeepsTheOldSessionAtAnyDoubt(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.Local)
	old := areaSession{Ref: "bay/b9", Surface: "agent", Pane: "%1", Active: now.Add(-2 * time.Hour), Conversation: "c1"}
	prompt := areaPrompt("tooling", "hello", fromMike)
	cases := []struct {
		name  string
		f     *fakeTeller
		setup func(*areaTeller, *fakeTeller)
		want  string
		ok    bool
		note  string
	}{
		{"not quiet: told, nothing started", &fakeTeller{quietAnswers: []string{"its footer shows \"1 monitor\""}}, nil,
			"quiet|tell %1 hello", true, "was kept, because its footer shows"},
		{"not quiet and not told: the command fails", &fakeTeller{quietAnswers: []string{"x"}, notTold: "its input box holds typed text"}, nil,
			"quiet|tell %1 hello", false, "not told either, because its input box holds typed text"},
		{"the new one does not start: closed, the old one told", &fakeTeller{notAlive: "its Claude process exited"}, nil,
			"quiet|startIn bay/b9 " + prompt + "|alive %2 hello|close bay/b9 agent-2 %2|tell %1 hello", true, "the new session did not start: its Claude process exited"},
		{"the start fails: the old one told", &fakeTeller{}, func(te *areaTeller, f *fakeTeller) {
			te.startIn = func(string, string) (newSession, error) { return newSession{}, errors.New("no room") }
		}, "quiet|tell %1 hello", true, "a new session could not be started: no room"},
		{"busy by the time the new one runs: both kept", &fakeTeller{quietAnswers: []string{"", "its process status is busy"}}, nil,
			"quiet|startIn bay/b9 " + prompt + "|alive %2 hello|quiet", true, "the old one (agent) was kept, because its process status is busy"},
		{"cannot be recorded: both kept", &fakeTeller{noRecord: true}, nil,
			"quiet|startIn bay/b9 " + prompt + "|alive %2 hello|quiet", true, "could not be recorded"},
		{"cannot be closed: recorded as running again", &fakeTeller{}, func(te *areaTeller, f *fakeTeller) {
			te.closeSurface = func(ref, surface, pane string) error {
				f.calls = append(f.calls, "close "+surface)
				if surface == "agent" {
					return errors.New("its pane %1 is still there")
				}
				return nil
			}
		}, "quiet|startIn bay/b9 " + prompt + "|alive %2 hello|quiet|record tooling c1 end|close agent|record tooling c1 start", true, "it could not be closed"},
	}
	for _, c := range cases {
		te := c.f.teller(old, now, true)
		if c.setup != nil {
			c.setup(&te, c.f)
		}
		r, err := te.tellArea("tooling", "hello", fromMike)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if got := strings.Join(c.f.calls, "|"); got != c.want {
			t.Errorf("%s: calls\n got  %q\n want %q", c.name, got, c.want)
		}
		if r.OK != c.ok || !strings.Contains(r.Note, c.note) {
			t.Errorf("%s: %+v, want ok %v and %q", c.name, r, c.ok, c.note)
		}
	}
}

func TestAreaSessionLines(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 42, 0, 0, time.Local)
	sent := tellStatus{Area: "tooling", At: now.Add(-time.Minute).Unix()}
	given, failed, pending := sent, sent, sent
	given.Done, given.OK, given.Note = true, true, "told the session in bay/b9"
	failed.Done, failed.Note = true, "the session in bay/b9 was not told, because its input box holds typed text"
	cases := []struct {
		area    string
		s       areaSession
		found   bool
		last    tellStatus
		reports int
		want    string
	}{
		{"tooling", areaSession{}, false, tellStatus{}, 0, "area session: not known yet"},
		{"tooling", areaSession{}, true, tellStatus{}, 0, "no area session; t starts one"},
		{"tooling", areaSession{Ref: "bay/b9"}, true, tellStatus{}, 0, "no agent in bay/b9; t starts one"},
		{"tooling", areaSession{Ref: "bay/b9", Pane: "%1", Working: true}, true, tellStatus{}, 0, "area session: working"},
		{"tooling", areaSession{Ref: "bay/b9", Pane: "%1", Active: now.Add(-4 * time.Minute)}, true, tellStatus{}, 0, "area session: waiting, active 4m ago"},
		{"tooling", areaSession{Ref: "bay/b9", Pane: "%1", Active: now.Add(-2 * time.Hour)}, true, tellStatus{}, 3, "area session: waiting, active 2h ago; t may start a new one|3 reports"},
		{"tooling", areaSession{Ref: "bay/b9", Pane: "%1", Working: true}, true, given, 1, "area session: working|message of 10:41: told the session in bay/b9|1 report"},
		{"tooling", areaSession{Ref: "bay/b9", Pane: "%1"}, true, pending, 0, "area session: waiting|message of 10:41: being given"},
		{"tooling", areaSession{Ref: "bay/b9", Pane: "%1"}, true, failed, 0, "area session: waiting|message of 10:41 not given: the session in bay/b9 was not told, because its input box holds typed text; t types it again"},
		{docket.RootItem, areaSession{Pane: "%7", Active: now.Add(-3 * time.Hour)}, true, tellStatus{}, 0, "desk session: waiting, active 3h ago"},
		{docket.RootItem, areaSession{}, true, tellStatus{}, 0, "no desk session; t starts one"},
	}
	for _, c := range cases {
		if c.last.Area != "" {
			c.last.Area = c.area
		}
		got := strings.Join(areaSessionLines(c.area, c.s, c.found, c.last, c.reports, now), "|")
		if got != c.want {
			t.Errorf("%+v: got %q, want %q", c.s, got, c.want)
		}
	}
}

func TestLastMessageAndRunTell(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	now := time.Now()
	sent := tellStatus{ID: "m1", Area: "tooling", Text: "hello", From: fromMike, At: now.Unix()}
	if st := lastMessage("tooling", sent, now); st.Done || st.Text != "hello" {
		t.Errorf("before the command writes: %+v", st)
	}
	if st := lastMessage("tooling", sent, now.Add(sentSilence+time.Second)); !st.Done || st.OK {
		t.Errorf("long after: %+v", st)
	}

	f := &fakeTeller{notTold: "its pane is in tmux's copy mode"}
	te := f.teller(areaSession{Ref: "bay/b9", Surface: "agent", Pane: "%1", Active: now}, now, true)
	r, err := runTell(te, "tooling", "hello", fromMike, "m1")
	if err != nil || r.OK {
		t.Fatalf("runTell: %+v, %v", r, err)
	}
	if got := unsentMessage("tooling", sent); got != "hello" {
		t.Errorf("unsent = %q", got)
	}
	// The same id is not given twice.
	r, _ = runTell(te, "tooling", "hello", fromMike, "m1")
	if len(f.calls) != 1 || !strings.Contains(r.Note, "given earlier") {
		t.Errorf("rerun: %q, %+v", f.calls, r)
	}
	// A message from another sender is not offered again on the page.
	f.notTold = ""
	if _, err := runTell(te, "tooling", "hello", fromAgent, "m2"); err != nil {
		t.Fatal(err)
	}
	if got := unsentMessage("tooling", tellStatus{}); got != "" {
		t.Errorf("unsent after a given message = %q", got)
	}
	// A message whose process ended part-way counts as not given.
	if err := writeTellStatus(tellStatus{ID: "m3", Area: "tooling", Text: "x", From: fromMike, At: now.Unix(), PID: 999999}); err != nil {
		t.Fatal(err)
	}
	if st := lastMessage("tooling", tellStatus{}, now); !st.Done || st.OK || !strings.Contains(st.Note, "ended before it finished") {
		t.Errorf("a dead process: %+v", st)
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
