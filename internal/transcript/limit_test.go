package transcript

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// limitLine is Claude's notice of a usage limit, as a transcript holds it.
func limitLine(text, at string) string {
	return `{"parentUuid":"a","message":{"model":"<synthetic>","role":"assistant","content":[{"type":"text","text":"` + text + `"}]},"type":"assistant","error":"rate_limit","isApiErrorMessage":true,"apiErrorStatus":429,"timestamp":"` + at + `"}`
}

func writeTranscript(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "c.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// testNow is after every notice in these tests.
var testNow = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

const (
	userLine      = `{"type":"user","message":{"role":"user","content":"go on"},"timestamp":"2026-11-04T16:00:00Z"}`
	assistantLine = `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"done"}]},"timestamp":"2026-11-04T16:01:00Z"}`
	durationLine  = `{"type":"system","subtype":"turn_duration","timestamp":"2026-11-04T16:10:36Z"}`
	costLine      = `{"type":"cost-state","note":"\"type\":\"user\""}`
)

// An answer is the last message that Claude wrote, not one the program
// wrote in its place.
func TestLastAnswer(t *testing.T) {
	placeholder := `{"type":"assistant","message":{"model":"<synthetic>","content":[{"type":"text","text":"No response requested."}]},"timestamp":"2026-11-04T17:00:00Z"}`
	want := time.Date(2026, 11, 4, 16, 1, 0, 0, time.UTC)
	if got := LastAnswer(writeTranscript(t, assistantLine, userLine, placeholder, limitLine("hit", "2026-11-04T18:00:00Z"), costLine)); !got.Equal(want) {
		t.Errorf("got %s, want %s", got, want)
	}
	if got := LastAnswer(writeTranscript(t, userLine, placeholder)); !got.IsZero() {
		t.Errorf("no answer: %s", got)
	}
}

// The notice, as the last message, is a limit, whatever entries of other
// types follow it; a message after it ends the limit.
func TestLastLimit(t *testing.T) {
	notice := limitLine("You've hit your weekly limit · resets Nov 6 at 2am (America/Los_Angeles)", "2026-11-04T16:10:35.773Z")
	la, _ := time.LoadLocation("America/Los_Angeles")
	want := time.Date(2026, 11, 6, 2, 0, 0, 0, la)

	got := LastLimit(writeTranscript(t, userLine, notice, durationLine, costLine, `{"type":"last-prompt"}`), testNow)
	if got == nil || got.Kind != "weekly" || got.Resets != "Nov 6 at 2am (America/Los_Angeles)" || !got.Until.Equal(want) {
		t.Errorf("got %+v; want weekly until %s", got, want)
	}
	if got := LastLimit(writeTranscript(t, notice, durationLine, userLine), testNow); got != nil {
		t.Errorf("a prompt after the notice: %+v", got)
	}
	if got := LastLimit(writeTranscript(t, notice, assistantLine), testNow); got != nil {
		t.Errorf("a reply after the notice: %+v", got)
	}
	if got := LastLimit(writeTranscript(t, userLine, assistantLine, durationLine), testNow); got != nil {
		t.Errorf("no notice: %+v", got)
	}
	if got := LastLimit(filepath.Join(t.TempDir(), "gone.jsonl"), testNow); got != nil {
		t.Errorf("no file: %+v", got)
	}
}

// A notice of a form not known is still a limit, with its text and no
// reset time. It ends a week after it was written.
func TestLastLimit_OtherText(t *testing.T) {
	got := LastLimit(writeTranscript(t, limitLine("API Error: rate limited", "2026-11-04T16:10:35Z")), testNow)
	at := time.Date(2026, 11, 4, 16, 10, 35, 0, time.UTC)
	if got == nil || got.Resets != "API Error: rate limited" || !got.Until.IsZero() || !got.End().Equal(at.Add(LongestLimit)) {
		t.Errorf("got %+v", got)
	}
}

func TestResetTime(t *testing.T) {
	la, _ := time.LoadLocation("America/Los_Angeles")
	at := time.Date(2026, 11, 4, 8, 10, 0, 0, la)
	for resets, want := range map[string]time.Time{
		"3pm (America/Los_Angeles)":             time.Date(2026, 11, 4, 15, 0, 0, 0, la),
		"3:30pm (America/Los_Angeles)":          time.Date(2026, 11, 4, 15, 30, 0, 0, la),
		"2am (America/Los_Angeles)":             time.Date(2026, 11, 5, 2, 0, 0, 0, la),
		"Nov 6 at 2am (America/Los_Angeles)":    time.Date(2026, 11, 6, 2, 0, 0, 0, la),
		"Jan 2 at 1pm (America/Los_Angeles)":    time.Date(2027, 1, 2, 13, 0, 0, 0, la),
		"Nov 4 at 8am (America/Los_Angeles)":    time.Date(2027, 11, 4, 8, 0, 0, 0, la),
		"Nov 4 at 8:10am (America/Los_Angeles)": time.Date(2026, 11, 4, 8, 10, 0, 0, la),
		"3pm (Europe/London)":                   time.Date(2026, 11, 5, 15, 0, 0, 0, mustZone(t, "Europe/London")),
		"3pm (Nowhere/Else)":                    {},
		"soon":                                  {},
	} {
		if got := resetTime(resets, at); !got.Equal(want) {
			t.Errorf("%s: %s, want %s", resets, got, want)
		}
	}
}

func mustZone(t *testing.T, name string) *time.Location {
	t.Helper()
	z, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return z
}

// Read backward in pieces, the lines are the file's lines, last first,
// including lines longer than a piece and lines that cross pieces.
func TestEachLineBackward(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	var lines []string
	for range 60 {
		n := rng.Intn(3 * limitChunk / 2)
		if rng.Intn(4) == 0 {
			n = rng.Intn(20)
		}
		lines = append(lines, strings.Repeat(string(rune('a'+rng.Intn(26))), n+1))
	}
	for _, text := range []string{strings.Join(lines, "\n") + "\n", strings.Join(lines, "\n"), "\n\n" + strings.Join(lines, "\n\n")} {
		var got []string
		eachLineBackward(strings.NewReader(text), int64(len(text)), func(line []byte) bool {
			got = append(got, string(line))
			return true
		})
		slices.Reverse(got)
		if !slices.Equal(got, lines) {
			t.Errorf("read %d lines, want %d; first differs at %d", len(got), len(lines), firstDiff(got, lines))
		}
	}
	// It stops when fn says so.
	calls := 0
	text := strings.Join(lines, "\n")
	eachLineBackward(strings.NewReader(text), int64(len(text)), func([]byte) bool { calls++; return calls < 3 })
	if calls != 3 {
		t.Errorf("%d calls after fn said stop at the third", calls)
	}
}

func firstDiff(a, b []string) int {
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			return i
		}
	}
	return min(len(a), len(b))
}

// A notice found behind entries longer than a piece is still found, and a
// notice beyond the span read is not.
func TestLastLimit_BehindLongEntries(t *testing.T) {
	notice := limitLine("You've hit your weekly limit · resets 2am (America/Los_Angeles)", "2026-11-04T16:10:35Z")
	long := `{"type":"api-request-blob","body":"` + strings.Repeat("x", 3*limitChunk) + `"}`
	if got := LastLimit(writeTranscript(t, userLine, notice, long, long, durationLine), testNow); got == nil || got.Kind != "weekly" {
		t.Errorf("got %+v", got)
	}
	huge := `{"type":"api-request-blob","body":"` + strings.Repeat("x", limitTailBytes) + `"}`
	if got := LastLimit(writeTranscript(t, notice, huge), testNow); got != nil {
		t.Errorf("beyond the span read: %+v", got)
	}
}

// A notice dated after now is taken as written now, so a wrong clock in
// the transcript cannot hold a pane out of quota for long.
func TestLastLimit_NoticeFromTheFuture(t *testing.T) {
	path := writeTranscript(t, limitLine("You've hit your weekly limit · resets Jan 10 at 2am (America/Los_Angeles)", "2027-12-31T00:00:00Z"))
	got := LastLimit(path, testNow)
	la, _ := time.LoadLocation("America/Los_Angeles")
	if want := time.Date(2027, 1, 10, 2, 0, 0, 0, la); got == nil || !got.At.Equal(testNow) || !got.Until.Equal(want) {
		t.Errorf("got %+v; want written at %s, until %s", got, testNow, want)
	}
	odd := LastLimit(writeTranscript(t, limitLine("API Error: rate limited", "2030-01-01T00:00:00Z")), testNow)
	if odd == nil || !odd.End().Equal(testNow.Add(LongestLimit)) {
		t.Errorf("an unreadable notice from the future: %+v", odd)
	}
}

// A line many pieces long is copied once, when it is whole, so the bytes
// allocated grow with its length and not with its square.
func TestEachLineBackward_LongLineIsCopiedOnce(t *testing.T) {
	long := strings.Repeat("x", limitTailBytes-limitChunk)
	text := "a\n" + long + "\nb\n"
	var got []int
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	eachLineBackward(strings.NewReader(text), int64(len(text)), func(line []byte) bool {
		got = append(got, len(line))
		return true
	})
	runtime.ReadMemStats(&after)
	if !slices.Equal(got, []int{1, len(long), 1}) {
		t.Errorf("line lengths %v", got)
	}
	// The pieces, then the joined line.
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > uint64(3*len(text)) {
		t.Errorf("%d bytes allocated to read %d", allocated, len(text))
	}
}

func TestLastCodexLimit(t *testing.T) {
	reset := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	record := func(id string, used int) string {
		return fmt.Sprintf(`{"timestamp":"2026-11-30T10:00:00Z","type":"event_msg","payload":{"type":"token_count","rate_limits":{"limit_id":%q,"primary":{"used_percent":%d,"window_minutes":10080,"resets_at":%d},"secondary":null}}}`, id, used, reset.Unix())
	}
	const (
		noWindow = `{"type":"event_msg","payload":{"type":"token_count","rate_limits":{"limit_id":"premium","primary":null,"secondary":null}}}`
		stop     = `{"timestamp":"2026-11-30T10:00:01Z","type":"event_msg","payload":{"type":"task_complete","error":{"message":"m","codex_error_info":"usage_limit_exceeded"}}}`
		overload = `{"type":"event_msg","payload":{"type":"task_complete","error":{"message":"m","codex_error_info":"server_overloaded"}}}`
		object   = `{"type":"event_msg","payload":{"type":"task_complete","error":{"message":"m","codex_error_info":{"http_connection_failed":{}}}}}`
		done     = `{"type":"event_msg","payload":{"type":"task_complete","last_agent_message":"usage_limit_exceeded"}}`
		started  = `{"type":"event_msg","payload":{"type":"task_started"}}`
		after    = `{"type":"event_msg","payload":{"type":"item_completed"}}`
	)
	got := LastCodexLimit(writeTranscript(t, started, record("codex", 100), record("codex_bengalfox", 3), noWindow, stop, after), testNow)
	if got == nil || !got.Until.Equal(reset) || !got.Holds(testNow) || got.Holds(reset) {
		t.Errorf("stopped session = %+v; want a limit until %s", got, reset)
	}
	for name, lines := range map[string][]string{
		"went on":             {record("codex", 100), stop, started},
		"turn ended normally": {record("codex", 100), done},
		"another error":       {record("codex", 100), overload},
		"error with fields":   {record("codex", 100), object},
		"turn being set up":   {noWindow, stop, `{"type":"turn_context"}`},
		"message since":       {noWindow, stop, `{"type":"response_item","payload":{"type":"message","role":"user"}}`},
		"stop with no time":   {record("codex", 100), strings.Replace(stop, `"timestamp":"2026-11-30T10:00:01Z",`, "", 1)},
		"full, not stopped":   {started, record("codex", 100)},
	} {
		if got := LastCodexLimit(writeTranscript(t, lines...), testNow); got.Holds(testNow) {
			t.Errorf("%s: %+v; want no limit", name, got)
		}
	}
	// With no reset in the file, the limit ends a day after the stop.
	dayAfter := time.Date(2026, 12, 1, 10, 0, 1, 0, time.UTC)
	for name, lines := range map[string][]string{
		"only a record with no window": {started, noWindow, stop, after},
		"no record":                    {started, stop},
		"no window is full":            {started, record("codex", 80), stop},
		"the full window had reset":    {strings.Replace(record("codex", 100), fmt.Sprint(reset.Unix()), fmt.Sprint(reset.AddDate(0, 0, -7).Unix()), 1), started, stop},
	} {
		got := LastCodexLimit(writeTranscript(t, lines...), testNow)
		if got == nil || !got.Until.Equal(dayAfter) || !got.Holds(testNow) || got.Holds(dayAfter) {
			t.Errorf("%s: %+v; want a limit until %s", name, got, dayAfter)
		}
	}
	if got := LastCodexLimit("", testNow); got != nil {
		t.Errorf("no file: %+v", got)
	}
}
