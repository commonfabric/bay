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
	// At is when Claude wrote the notice. It is zero when the transcript
	// does not say.
	At time.Time
}

// LongestLimit is the longest time a usage limit lasts. The longest of
// Claude's limits is weekly.
const LongestLimit = 7 * 24 * time.Hour

// End is when the limit no longer holds: Until, or, when Until cannot be
// read, LongestLimit after the notice. It is zero when neither is known.
func (l *Limit) End() time.Time {
	if !l.Until.IsZero() || l.At.IsZero() {
		return l.Until
	}
	return l.At.Add(LongestLimit)
}

// Holds reports whether the limit is still in force at now. It is false for
// a nil limit, and for one whose end is not known.
func (l *Limit) Holds(now time.Time) bool {
	return l != nil && !l.End().IsZero() && now.Before(l.End())
}

// limitTailBytes bounds how much of a transcript's end LastLimit reads
// to find its last message.
const limitTailBytes = 8 << 20

// limitChunk is how much LastLimit reads at a time, from the end back.
const limitChunk = 64 << 10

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
// found in its last limitTailBytes. A notice dated after now is taken as
// written now.
func LastLimit(path string, now time.Time) *Limit {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil
	}
	var limit *Limit
	eachLineBackward(f, info.Size(), func(line []byte) bool {
		var entry struct {
			Type      string `json:"type"`
			Error     string `json:"error"`
			Timestamp string `json:"timestamp"`
			Message   struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &entry) != nil || (entry.Type != "user" && entry.Type != "assistant") {
			return true
		}
		if entry.Type == "assistant" && entry.Error == "rate_limit" {
			at := parseTime(entry.Timestamp)
			if at.After(now) {
				at = now
			}
			limit = parseLimit(claudeText(entry.Message.Content), at)
		}
		return false
	})
	return limit
}

// UnknownEnd is how long a limit is taken to last when Codex does not say
// when it ends.
const UnknownEnd = 24 * time.Hour

// LastCodexLimit returns the usage limit that stopped the Codex session
// whose file is at path. It returns nil unless the session's last turn
// ended with Codex's usage_limit_exceeded error, at a time that the file
// gives, and no turn has begun since. The limit ends when the last record
// of the login's limit before the stop says that a full window resets, and
// UnknownEnd after the stop when it says none.
func LastCodexLimit(path string, now time.Time) *Limit {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil
	}
	type window struct {
		UsedPercent float64 `json:"used_percent"`
		ResetsAt    int64   `json:"resets_at"`
	}
	var limit *Limit
	eachLineBackward(f, info.Size(), func(line []byte) bool {
		var entry struct {
			Type      string `json:"type"`
			Timestamp string `json:"timestamp"`
			Payload   struct {
				Type  string `json:"type"`
				Error struct {
					Info json.RawMessage `json:"codex_error_info"`
				} `json:"error"`
				RateLimits *struct {
					LimitID   string  `json:"limit_id"`
					Primary   *window `json:"primary"`
					Secondary *window `json:"secondary"`
				} `json:"rate_limits"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &entry) != nil {
			return true
		}
		if entry.Type != "event_msg" {
			// Either of these after the end of a turn is of a new one.
			return limit != nil || (entry.Type != "turn_context" && entry.Type != "response_item")
		}
		p := entry.Payload
		if limit == nil {
			switch p.Type {
			case "task_started", "turn_aborted":
				return false
			case "task_complete":
				if string(p.Error.Info) != `"usage_limit_exceeded"` {
					return false
				}
				at := parseTime(entry.Timestamp)
				if at.IsZero() {
					return false
				}
				if at.After(now) {
					at = now
				}
				limit = &Limit{Kind: "usage", At: at, Until: at.Add(UnknownEnd)}
			}
			return true
		}
		rl := p.RateLimits
		if rl == nil || (rl.LimitID != "" && rl.LimitID != "codex") || (rl.Primary == nil && rl.Secondary == nil) {
			return true
		}
		var until time.Time
		for _, w := range []*window{rl.Primary, rl.Secondary} {
			if w == nil || w.UsedPercent < 100 || w.ResetsAt <= 0 {
				continue
			}
			if reset := time.Unix(w.ResetsAt, 0); reset.After(until) {
				until = reset
			}
		}
		if until.After(limit.At) {
			limit.Until = until
		}
		return false
	})
	return limit
}

// LastAnswer is when Claude wrote its last message in the conversation
// whose transcript is at path. Entries that the program wrote in Claude's
// place, such as the notice of a usage limit, are left out. It is zero when the last limitTailBytes hold none.
func LastAnswer(path string) time.Time {
	var at time.Time
	f, err := os.Open(path)
	if err != nil {
		return at
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return at
	}
	eachLineBackward(f, info.Size(), func(line []byte) bool {
		var entry struct {
			Type      string `json:"type"`
			Error     string `json:"error"`
			Timestamp string `json:"timestamp"`
			Message   struct {
				Model string `json:"model"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &entry) != nil || entry.Type != "assistant" || entry.Error != "" || entry.Message.Model == "<synthetic>" {
			return true
		}
		at = parseTime(entry.Timestamp)
		return at.IsZero()
	})
	return at
}

// eachLineBackward calls fn with each whole line of the file's last
// limitTailBytes, the last line first, until fn returns false. It reads
// limitChunk bytes at a time. A line cut by the start of that span is not
// given.
func eachLineBackward(r io.ReaderAt, size int64, fn func([]byte) bool) {
	floor := max(size-limitTailBytes, 0)
	// rest is the end of a line whose beginning is not read yet, as the
	// pieces read, first to last. They are joined once the line is whole.
	var rest [][]byte
	for pos := size; pos > floor; {
		start := max(pos-limitChunk, floor)
		chunk := make([]byte, pos-start)
		if _, err := r.ReadAt(chunk, start); err != nil && err != io.EOF {
			return
		}
		pos = start
		for {
			i := bytes.LastIndexByte(chunk, '\n')
			if i < 0 {
				break
			}
			line := chunk[i+1:]
			if len(rest) > 0 {
				line = bytes.Join(append([][]byte{line}, rest...), nil)
				rest = nil
			}
			if len(line) > 0 && !fn(line) {
				return
			}
			chunk = chunk[:i]
		}
		rest = append([][]byte{chunk}, rest...)
	}
	if floor == 0 {
		if line := bytes.Join(rest, nil); len(line) > 0 {
			fn(line)
		}
	}
}

// parseLimit reads Claude's notice of a usage limit, written at the time
// at. A notice of another form is still a limit, with its text as Resets.
func parseLimit(text string, at time.Time) *Limit {
	m := limitText.FindStringSubmatch(strings.TrimSpace(text))
	if m == nil {
		return &Limit{Resets: strings.TrimSpace(text), At: at}
	}
	return &Limit{Kind: m[1], Resets: m[2], Until: resetTime(m[2], at), At: at}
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
