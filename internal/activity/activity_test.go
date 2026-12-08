package activity

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/docket"
)

var t0 = time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)

func user(at time.Time, origin, source, text string) string {
	return fmt.Sprintf(`{"type":"user","timestamp":%q,"origin":{"kind":%q},"promptSource":%q,"message":{"content":%q}}`+"\n",
		at.Format(time.RFC3339Nano), origin, source, text)
}

func agent(at time.Time) string {
	return fmt.Sprintf(`{"type":"assistant","message":{"content":[]},"timestamp":%q}`+"\n", at.Format(time.RFC3339Nano))
}

type fixture struct {
	t    *testing.T
	s    *Scanner
	home string
	now  time.Time
}

func newFixture(t *testing.T) *fixture {
	home := t.TempDir()
	return &fixture{t, &Scanner{Home: home, Path: filepath.Join(home, "activity.json")}, home, t0.Add(2 * time.Hour)}
}

func (f *fixture) add(bay, text string) {
	f.t.Helper()
	dir := filepath.Join(f.home, ".claude2", "projects", "-w-"+bay)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		f.t.Fatal(err)
	}
	file, err := os.OpenFile(filepath.Join(dir, "s.jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		f.t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteString(text); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) check(bay string, person, worked time.Time) {
	f.t.Helper()
	got, err := f.s.Scan([]Bay{{"d/a", "/w/a"}, {"d/b", "/w/b"}}, f.now)
	if err != nil {
		f.t.Fatal(err)
	}
	if touch := got["d/"+bay]; !touch.Person.Equal(person) || !touch.Agent.Equal(worked) {
		f.t.Errorf("%s: person %v, agent %v; want %v and %v", bay, touch.Person, touch.Agent, person, worked)
	}
}

func TestAShortTurnIsNotWork(t *testing.T) {
	f := newFixture(t)
	f.add("a", user(t0, "peer", "system", "hello")+agent(t0.Add(time.Minute)))
	f.check("a", time.Time{}, time.Time{})
	f.add("a", agent(t0.Add(3*time.Minute)))
	f.check("a", time.Time{}, t0.Add(3*time.Minute))
	f.add("a", user(t0.Add(time.Hour), "task-notification", "system", "ok")+agent(t0.Add(time.Hour+time.Minute)))
	f.check("a", time.Time{}, t0.Add(3*time.Minute))
}

func TestAMessageSentToTwoBaysIsNotThePersons(t *testing.T) {
	f := newFixture(t)
	msg := strings.Repeat("the same beginning ", 5)
	f.add("a", user(t0, "human", "typed", "go on")+user(t0.Add(time.Hour), "human", "typed", msg+"for a"))
	f.check("a", t0.Add(time.Hour), time.Time{})
	f.add("b", user(t0.Add(time.Hour), "human", "typed", msg+"for b"))
	f.check("a", t0, time.Time{})
	f.check("b", time.Time{}, time.Time{})
}

func TestAPromptNobodyWasTypingIsNotThePersons(t *testing.T) {
	f := newFixture(t)
	var typing Typing
	f.s.Typed = typing.Typed
	for k := range 200 {
		typing.Sample(fmt.Sprintf("%d\t@1\n%d\t@2", t0.Unix(), t0.Add(5*time.Minute).Unix()),
			map[string]string{"@1": "d/a", "@2": "d/b"}, t0.Add(time.Duration(k-60)*5*time.Second))
	}
	f.add("a", user(t0.Add(5*time.Minute), "human", "typed", "sent by a program"))
	f.now = t0.Add(5*time.Minute + time.Second)
	f.check("a", time.Time{}, time.Time{})
	if got := f.s.saved.Files[filepath.Join(f.home, ".claude2", "projects", "-w-a", "s.jsonl")].Offset; got != 0 {
		t.Errorf("a prompt was judged before its settle time, to offset %d", got)
	}
	f.now = t0.Add(2 * time.Hour)
	f.check("a", time.Time{}, time.Time{})
	f.add("a", user(t0.Add(6*time.Minute), "human", "suggestion_accepted", "yes"))
	f.check("a", t0.Add(6*time.Minute), time.Time{})
	f.add("b", user(t0.Add(5*time.Minute+2*time.Second), "human", "typed", "typed"))
	f.check("b", t0.Add(5*time.Minute+2*time.Second), time.Time{})
	// Before the samples began it is not known, and the prompt counts.
	if typed, known := typing.Typed("d/a", t0.Add(-time.Hour)); typed || known {
		t.Errorf("typed %v, known %v before the first sample", typed, known)
	}
}

func TestAScanReadsOnFromWhereItStopped(t *testing.T) {
	f := newFixture(t)
	line := user(t0, "human", "typed", "go on")
	f.add("a", line[:40])
	f.check("a", time.Time{}, time.Time{})
	f.add("a", line[40:])
	f.add("a", strings.Repeat("x", 3*maxLine)+"\n")
	f.add("a", user(t0.Add(time.Hour), "human", "typed", "more"))
	f.check("a", t0.Add(time.Hour), time.Time{})
	// Another scanner starts from what was kept.
	f.s = &Scanner{Home: f.home, Path: f.s.Path}
	f.check("a", t0.Add(time.Hour), time.Time{})
	if got := Load(f.s.Path); !got.Scanned() || !got.Bays["d/a"].Person.Equal(t0.Add(time.Hour)) {
		t.Errorf("kept %+v", got)
	}
}

func TestCodexSessions(t *testing.T) {
	f := newFixture(t)
	dir := filepath.Join(f.home, ".codex", "sessions", "2026")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	lines := fmt.Sprintf(`{"timestamp":%q,"type":"session_meta","payload":{"cwd":"/w/a","source":"cli"}}
{"timestamp":%q,"type":"event_msg","payload":{"type":"user_message","message":"go on"}}
{"timestamp":%q,"type":"event_msg","payload":{"type":"task_complete"}}
`, t0.Format(time.RFC3339), t0.Format(time.RFC3339), t0.Add(4*time.Minute).Format(time.RFC3339))
	if err := os.WriteFile(filepath.Join(dir, "r.jsonl"), []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	f.check("a", t0, t0.Add(4*time.Minute))
}

func endTurn(at time.Time) string {
	return fmt.Sprintf(`{"type":"assistant","message":{"content":[],"stop_reason":"end_turn"},"timestamp":%q}`+"\n", at.Format(time.RFC3339Nano))
}

func (f *fixture) touch(bay string) docket.Touch {
	f.t.Helper()
	got, err := f.s.Scan([]Bay{{"d/a", "/w/a"}, {"d/b", "/w/b"}}, f.now)
	if err != nil {
		f.t.Fatal(err)
	}
	return got["d/"+bay]
}

func TestTheEndOfATurnAfterASeenPromptWaits(t *testing.T) {
	f := newFixture(t)
	var typing Typing
	f.s.Typed = typing.Typed
	for k := range 200 {
		typing.Sample(fmt.Sprintf("%d\t@1", t0.Unix()), map[string]string{"@1": "d/a"},
			t0.Add(time.Duration(k-60)*5*time.Second))
	}
	// A tool call is not the end of a turn; a short answer is.
	f.add("a", user(t0, "human", "typed", "what is left?")+agent(t0.Add(10*time.Second))+endTurn(t0.Add(20*time.Second)))
	touch := f.touch("a")
	if !touch.Typed.Equal(t0) || !touch.Waits.Equal(t0.Add(20*time.Second)) || !touch.Agent.IsZero() {
		t.Errorf("typed %v, waits %v, agent %v", touch.Typed, touch.Waits, touch.Agent)
	}
	// A prompt nobody watched counts as the person's, and is not seen.
	f.add("b", user(t0.Add(time.Hour), "human", "typed", "sent while nobody watched")+endTurn(t0.Add(time.Hour+time.Minute)))
	touch = f.touch("b")
	if !touch.Person.Equal(t0.Add(time.Hour)) || !touch.Typed.IsZero() || !touch.Waits.IsZero() || !touch.Unasked.IsZero() {
		t.Errorf("unwatched: %+v", touch)
	}
}

func TestATurnInATranscriptWithoutThePersonIsUnasked(t *testing.T) {
	f := newFixture(t)
	f.add("a", user(t0, "peer", "system", "start on the item")+endTurn(t0.Add(5*time.Minute)))
	if touch := f.touch("a"); !touch.Unasked.Equal(t0.Add(5*time.Minute)) || !touch.Waits.IsZero() {
		t.Errorf("touch %+v", touch)
	}
}

func TestTypingKeepsWhenEachBaysWindowWasLastShown(t *testing.T) {
	var typing Typing
	refs := map[string]string{"@1": "d/a", "@2": "d/b"}
	typing.Sample(fmt.Sprintf("%d\t@1\n%d\t@3", t0.Unix(), t0.Unix()), refs, t0)
	typing.Sample(fmt.Sprintf("%d\t@2", t0.Unix()), refs, t0.Add(2*time.Second))
	shown := typing.Shown()
	if !shown["d/a"].Equal(t0) || !shown["d/b"].Equal(t0.Add(2*time.Second)) || len(shown) != 2 {
		t.Errorf("shown = %v", shown)
	}
}

func queued(at time.Time, text string) string {
	return fmt.Sprintf(`{"type":"attachment","timestamp":%q,"attachment":{"type":"queued_command","prompt":%q,"origin":{"kind":"human"}}}`+"\n",
		at.Format(time.RFC3339Nano), text)
}

func TestAQueuedPromptIsSeenOnlyWhenKeysWerePressed(t *testing.T) {
	f := newFixture(t)
	var typing Typing
	f.s.Typed = typing.Typed
	for k := range 200 {
		typing.Sample(fmt.Sprintf("%d\t@1\n%d\t@2", t0.Unix(), t0.Add(5*time.Minute).Unix()),
			map[string]string{"@1": "d/a", "@2": "d/b"}, t0.Add(time.Duration(k-60)*5*time.Second))
	}
	// Sent into a's busy session by another agent: it counts for the age,
	// and is not seen.
	f.add("a", queued(t0.Add(5*time.Minute), "Report to b32 by commenting on your Topic")+endTurn(t0.Add(6*time.Minute)))
	if touch := f.touch("a"); !touch.Person.Equal(t0.Add(5*time.Minute)) || !touch.Typed.IsZero() || !touch.Waits.IsZero() {
		t.Errorf("queued by a program: %+v", touch)
	}
	// Typed while b's session was busy.
	f.add("b", queued(t0.Add(5*time.Minute), "and also this")+endTurn(t0.Add(6*time.Minute)))
	if touch := f.touch("b"); !touch.Typed.Equal(t0.Add(5*time.Minute)) || !touch.Waits.Equal(t0.Add(6*time.Minute)) {
		t.Errorf("queued by the person: %+v", touch)
	}
}

func TestReadingAgainForTheEndsOfTurnsKeepsTheJudgedPrompts(t *testing.T) {
	f := newFixture(t)
	var typing Typing
	f.s.Typed = typing.Typed
	for k := range 200 {
		typing.Sample(fmt.Sprintf("%d\t@1", t0.Add(5*time.Minute).Unix()), map[string]string{"@1": "d/a"},
			t0.Add(time.Duration(k-60)*5*time.Second))
	}
	// One prompt typed while watched, one sent by a program; b is not
	// followed after this first read.
	f.add("a", user(t0.Add(5*time.Minute), "human", "typed", "typed")+user(t0.Add(10*time.Minute), "human", "typed", "sent by a program")+
		endTurn(t0.Add(11*time.Minute)))
	f.add("b", user(t0, "human", "suggestion_accepted", "yes")+endTurn(t0.Add(time.Minute)))
	if touch := f.touch("a"); !touch.Person.Equal(t0.Add(5*time.Minute)) || !touch.Waits.Equal(t0.Add(11*time.Minute)) {
		t.Fatalf("first read: %+v", touch)
	}
	pathB := filepath.Join(f.home, ".claude2", "projects", "-w-b", "s.jsonl")
	offsetB := Load(f.s.Path).Files[pathB].Offset
	// The installed build has no fields for the ends of turns, for
	// whether a prompt was seen, or for what was judged, and drops them
	// when it saves. Switch to it and back twice.
	for range 2 {
		saved := Load(f.s.Path)
		saved.Ends = false
		for _, file := range saved.Files {
			file.Ended, file.Judged = time.Time{}, 0
			for k := range file.Prompts {
				file.Prompts[k].Typed = false
			}
		}
		if err := saved.save(f.s.Path); err != nil {
			t.Fatal(err)
		}
		// Read again with no samples at all: nothing is known of who typed.
		again := &Scanner{Home: f.home, Path: f.s.Path, Typed: (&Typing{}).Typed}
		got, err := again.Scan([]Bay{{"d/a", "/w/a"}}, f.now)
		if err != nil {
			t.Fatal(err)
		}
		// The prompt from a program is not judged again, so it does not
		// become the person's. Whether the person was seen is lost: no
		// conversation waits until the person types again.
		if touch := got["d/a"]; !touch.Person.Equal(t0.Add(5*time.Minute)) || !touch.Typed.IsZero() || !touch.Waits.IsZero() {
			t.Errorf("read again: %+v", touch)
		}
		after := Load(f.s.Path)
		if !after.Ends {
			t.Error("the saved file does not say it has the ends of turns")
		}
		if got := after.Files[pathB].Offset; got != offsetB {
			t.Errorf("a file not followed moved from offset %d to %d", offsetB, got)
		}
	}
}

func TestAnAnswerToAMessageSentToTwoBaysDoesNotWait(t *testing.T) {
	f := newFixture(t)
	msg := strings.Repeat("the same beginning ", 5)
	f.add("a", user(t0, "human", "suggestion_accepted", "go on")+user(t0.Add(time.Hour), "human", "typed", msg+"for a")+
		endTurn(t0.Add(time.Hour+time.Minute)))
	f.add("b", user(t0.Add(time.Hour), "human", "typed", msg+"for b"))
	if touch := f.touch("a"); !touch.Person.Equal(t0) || !touch.Waits.IsZero() {
		t.Errorf("touch %+v", touch)
	}
}
