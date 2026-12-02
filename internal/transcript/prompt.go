package transcript

import (
	"encoding/json"
	"strings"
)

// ClaudePrompt reads a line of a Claude transcript that starts a turn: a
// prompt of the person, or a message of another session or of the agent's
// program. Message.From is "person" only for the person's. source is how
// the prompt was entered, such as "typed", or "" when that is not recorded.
func ClaudePrompt(line []byte) (m Message, source string, ok bool) {
	type origin struct {
		Kind string `json:"kind"`
	}
	var e struct {
		claudeEntry
		Origin     *origin `json:"origin"`
		Source     string  `json:"promptSource"`
		Attachment struct {
			Type   string          `json:"type"`
			Prompt json.RawMessage `json:"prompt"`
			Origin *origin         `json:"origin"`
		} `json:"attachment"`
	}
	if json.Unmarshal(line, &e) != nil || e.IsSidechain || e.IsCompactSummary {
		return m, "", false
	}
	from, content := e.Origin, e.Message.Content
	switch {
	case e.Type == "attachment" && e.Attachment.Type == "queued_command":
		from, content = e.Attachment.Origin, e.Attachment.Prompt
	case e.Type != "user":
		return m, "", false
	}
	var text string
	if json.Unmarshal(content, &text) != nil {
		text = claudeText(content)
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return m, "", false
	}
	m = Message{Timestamp: parseTime(e.Timestamp), From: "session", Text: text}
	if from != nil && from.Kind == "human" {
		m.From = "person"
	}
	return m, e.Source, true
}

// CodexPrompt reads a line of a Codex transcript that is a typed prompt.
func CodexPrompt(line []byte) (text string, ok bool) {
	var e codexEvent
	if json.Unmarshal(line, &e) != nil {
		return "", false
	}
	switch {
	case e.Type == "event_msg" && e.Payload.Type == "user_message":
		text = strings.TrimSpace(e.Payload.Message)
	case e.Type == "response_item" && e.Payload.Type == "message" && e.Payload.Role == "user":
		var parts []string
		for _, c := range e.Payload.Content {
			t := strings.TrimSpace(c.Text)
			if c.Type == "input_text" && t != "" && !hasAnyPrefix(t, codexInjected) {
				parts = append(parts, t)
			}
		}
		text = strings.Join(parts, "\n")
	}
	return text, text != "" && !hasAnyPrefix(text, codexInjected)
}

// CodexWorktree is the folder a Codex session runs in, or "" when the
// session is not one the person talks to. read is false when the file has
// no first line yet.
func CodexWorktree(path string) (cwd string, read bool) {
	first := firstLine(path)
	if len(first) == 0 {
		return "", false
	}
	var meta codexMeta
	if json.Unmarshal(first, &meta) != nil || meta.Type != "session_meta" || !meta.conversational() {
		return "", true
	}
	return resolvePath(meta.Payload.Cwd), true
}
