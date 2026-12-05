package transcript

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
)

// Limit is a usage limit that stopped a Claude conversation: the last
// message of the conversation is Claude's notice that the login has hit
// it.
type Limit struct {
	// Kind names the limit as Claude does, such as "weekly" or the name of
	// a model.
	Kind string
	// Resets is when the limit resets, as Claude wrote it, such as
	// "Nov 6 at 2am (America/Los_Angeles)".
	Resets string
	// Until is when the limit resets. It is zero when Resets cannot be
	// read.
	Until time.Time
}

// limitTailBytes bounds how much of a transcript's end LastLimit reads
// to find its last message.
const limitTailBytes = 8 << 20

// limitText is Claude's notice of a usage limit, such as "You've hit your
// weekly limit · resets Nov 6 at 2am (America/Los_Angeles)".
var limitText = regexp.MustCompile(`hit your (.+?) limit · resets (.+?)\s*$`)

// limitReset is the time in limitText's Resets: "2am", "3:30pm", or
// "Nov 6 at 2am", then the time zone in parentheses.
var limitReset = regexp.MustCompile(`^(?:([A-Z][a-z]{2} \d{1,2}) at )?(\d{1,2}(?::\d{2})?[ap]m)(?: \(([^)]+)\))?$`)

// LastLimit returns the usage limit that stopped the Claude conversation
// whose transcript is at path, when the conversation's last message, from
// the person or from Claude, is Claude's notice of one. It returns nil
// when it is not, when the file cannot be read, and when no message is
// found in its last limitTailBytes.
func LastLimit(path string) *Limit {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil
	}
	start := max(info.Size()-limitTailBytes, 0)
	tail := make([]byte, info.Size()-start)
	if _, err := io.ReadFull(io.NewSectionReader(f, start, int64(len(tail))), tail); err != nil {
		return nil
	}
	lines := bytes.Split(tail, []byte("\n"))
	if start > 0 {
		lines = lines[1:] // the first is cut
	}
	for i := len(lines) - 1; i >= 0; i-- {
		var entry struct {
			Type      string `json:"type"`
			Error     string `json:"error"`
			Timestamp string `json:"timestamp"`
			Message   struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(lines[i], &entry) != nil || (entry.Type != "user" && entry.Type != "assistant") {
			continue
		}
		if entry.Type != "assistant" || entry.Error != "rate_limit" {
			return nil
		}
		return parseLimit(claudeText(entry.Message.Content), parseTime(entry.Timestamp))
	}
	return nil
}

// parseLimit reads Claude's notice of a usage limit, written at the time
// at. A notice of another form is still a limit, with its text as Resets.
func parseLimit(text string, at time.Time) *Limit {
	m := limitText.FindStringSubmatch(strings.TrimSpace(text))
	if m == nil {
		return &Limit{Resets: strings.TrimSpace(text)}
	}
	return &Limit{Kind: m[1], Resets: m[2], Until: resetTime(m[2], at)}
}

// resetTime is the first time at or after at that the Resets text names,
// read in its time zone, or in the local one when it names none. It is
// zero when the text cannot be read or at is zero.
func resetTime(resets string, at time.Time) time.Time {
	m := limitReset.FindStringSubmatch(resets)
	if m == nil || at.IsZero() {
		return time.Time{}
	}
	zone := time.Local
	if m[3] != "" {
		z, err := time.LoadLocation(m[3])
		if err != nil {
			return time.Time{}
		}
		zone = z
	}
	at = at.In(zone)
	layout := "3pm"
	if strings.Contains(m[2], ":") {
		layout = "3:04pm"
	}
	clock, err := time.Parse(layout, m[2])
	if err != nil {
		return time.Time{}
	}
	year, month, day := at.Date()
	if m[1] != "" {
		date, err := time.Parse("Jan 2", m[1])
		if err != nil {
			return time.Time{}
		}
		month, day = date.Month(), date.Day()
	}
	t := time.Date(year, month, day, clock.Hour(), clock.Minute(), 0, 0, zone)
	for t.Before(at.Add(-time.Minute)) {
		if m[1] != "" {
			t = t.AddDate(1, 0, 0)
		} else {
			t = t.AddDate(0, 0, 1)
		}
	}
	return t
}
