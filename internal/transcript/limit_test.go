package transcript

import (
	"os"
	"path/filepath"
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
// time.
func TestLastLimit_OtherText(t *testing.T) {
	got := LastLimit(writeTranscript(t, limitLine("API Error: rate limited", "2026-11-04T16:10:35Z")))
	if got == nil || got.Resets != "API Error: rate limited" || !got.Until.IsZero() {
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
