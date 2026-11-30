package transcript

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Message is one message of a conversation. From is "person" for text the
// person typed, "agent" for the agent's replies, and "session" for a
// message another session sent.
type Message struct {
	Timestamp time.Time
	From      string
	Text      string
}

// FindClaudeSession returns the log of a Claude session, whichever login
// under home it belongs to.
func FindClaudeSession(home, sessionID string) (string, error) {
	if sessionID == "" || sessionID != filepath.Base(sessionID) || strings.ContainsAny(sessionID, "*?[\\") {
		return "", fmt.Errorf("no Claude session ID")
	}
	paths, err := filepath.Glob(filepath.Join(home, ".claude*", "projects", "*", sessionID+".jsonl"))
	if err != nil {
		return "", err
	}
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		more, _ := filepath.Glob(filepath.Join(dir, "projects", "*", sessionID+".jsonl"))
		paths = append(paths, more...)
	}
	var newest string
	var newestMod time.Time
	for _, p := range paths {
		info, err := os.Stat(p)
		if err == nil && (newest == "" || info.ModTime().After(newestMod)) {
			newest, newestMod = p, info.ModTime()
		}
	}
	if newest == "" {
		return "", fmt.Errorf("no transcript found for Claude session %s", sessionID)
	}
	return newest, nil
}

// ClaudeMessages returns the messages in a Claude session's log, in order.
// Tool calls and their output, thinking, notices and compaction summaries
// are left out.
func ClaudeMessages(path string) ([]Message, error) {
	if f, err := os.Open(path); err != nil {
		return nil, err
	} else {
		f.Close()
	}
	var out []Message
	lastID := ""
	eachLine(path, func(line []byte) {
		var e struct {
			claudeEntry
			Origin struct {
				Kind string `json:"kind"`
			} `json:"origin"`
			Attachment struct {
				Type   string          `json:"type"`
				Prompt json.RawMessage `json:"prompt"`
				Origin struct {
					Kind string `json:"kind"`
				} `json:"origin"`
			} `json:"attachment"`
		}
		if json.Unmarshal(line, &e) != nil || e.IsSidechain || e.IsCompactSummary {
			return
		}
		add := func(from, text string) {
			out = append(out, Message{Timestamp: parseTime(e.Timestamp), From: from, Text: text})
		}
		switch e.Type {
		case "assistant":
			text := claudeText(e.Message.Content)
			if text == "" || e.Message.Model == "<synthetic>" {
				return
			}
			if e.Message.ID != "" && e.Message.ID == lastID && out[len(out)-1].From == "agent" {
				out[len(out)-1].Text += "\n\n" + text
				return
			}
			lastID = e.Message.ID
			add("agent", text)
		case "user", "attachment":
			kind, content := e.Origin.Kind, e.Message.Content
			if e.Type == "attachment" {
				if e.Attachment.Type != "queued_command" {
					return
				}
				kind, content = e.Attachment.Origin.Kind, e.Attachment.Prompt
			}
			var text string
			if json.Unmarshal(content, &text) != nil {
				text = claudeText(content)
			}
			text = strings.TrimSpace(text)
			if text == "" {
				return
			}
			switch {
			case kind == "peer":
				add("session", text)
			case e.IsMeta, kind != "" && kind != "human", hasAnyPrefix(text, claudeWrappers):
			default:
				add("person", text)
			}
		}
	})
	return out, nil
}

// Since returns the messages from the one that contains text to the end.
// Runs of white space count as one space. The text must be in exactly one
// message that the person or another session wrote.
func Since(msgs []Message, text string) ([]Message, error) {
	want := strings.Join(strings.Fields(text), " ")
	if want == "" {
		return nil, fmt.Errorf("the text that begins the topic is empty")
	}
	start, found := 0, 0
	for i, m := range msgs {
		if m.From != "agent" && strings.Contains(strings.Join(strings.Fields(m.Text), " "), want) {
			start = i
			found++
		}
	}
	switch found {
	case 0:
		return nil, fmt.Errorf("no message contains %q", want)
	case 1:
		return msgs[start:], nil
	}
	return nil, fmt.Errorf("%d messages contain %q; give more of the one where the topic begins", found, want)
}
