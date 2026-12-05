package transcript

import (
	"math/rand"
	"os"
	"path/filepath"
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

const (
	userLine      = `{"type":"user","message":{"role":"user","content":"go on"},"timestamp":"2026-11-04T16:00:00Z"}`
	assistantLine = `{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"done"}]},"timestamp":"2026-11-04T16:01:00Z"}`
	durationLine  = `{"type":"system","subtype":"turn_duration","timestamp":"2026-11-04T16:10:36Z"}`
	costLine      = `{"type":"cost-state","note":"\"type\":\"user\""}`
)

// The notice, as the last message, is a limit, whatever entries of other
// types follow it; a message after it ends the limit.
func TestLastLimit(t *testing.T) {
	notice := limitLine("You've hit your weekly limit · resets Nov 6 at 2am (America/Los_Angeles)", "2026-11-04T16:10:35.773Z")
	la, _ := time.LoadLocation("America/Los_Angeles")
	want := time.Date(2026, 11, 6, 2, 0, 0, 0, la)

	got := LastLimit(writeTranscript(t, userLine, notice, durationLine, costLine, `{"type":"last-prompt"}`))
	if got == nil || got.Kind != "weekly" || got.Resets != "Nov 6 at 2am (America/Los_Angeles)" || !got.Until.Equal(want) {
		t.Errorf("got %+v; want weekly until %s", got, want)
	}
	if got := LastLimit(writeTranscript(t, notice, durationLine, userLine)); got != nil {
		t.Errorf("a prompt after the notice: %+v", got)
	}
	if got := LastLimit(writeTranscript(t, notice, assistantLine)); got != nil {
		t.Errorf("a reply after the notice: %+v", got)
	}
	if got := LastLimit(writeTranscript(t, userLine, assistantLine, durationLine)); got != nil {
		t.Errorf("no notice: %+v", got)
	}
	if got := LastLimit(filepath.Join(t.TempDir(), "gone.jsonl")); got != nil {
		t.Errorf("no file: %+v", got)
	}
}

// A notice of a form not known is still a limit, with its text and no
// reset time. It ends a week after it was written.
func TestLastLimit_OtherText(t *testing.T) {
	got := LastLimit(writeTranscript(t, limitLine("API Error: rate limited", "2026-11-04T16:10:35Z")))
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
	if got := LastLimit(writeTranscript(t, userLine, notice, long, long, durationLine)); got == nil || got.Kind != "weekly" {
		t.Errorf("got %+v", got)
	}
	huge := `{"type":"api-request-blob","body":"` + strings.Repeat("x", limitTailBytes) + `"}`
	if got := LastLimit(writeTranscript(t, notice, huge)); got != nil {
		t.Errorf("beyond the span read: %+v", got)
	}
}
