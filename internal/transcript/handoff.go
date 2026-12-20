package transcript

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// MaxHandoffChars caps the mechanical conversation extract placed into a
// cross-program handoff file (40,000 characters).
const MaxHandoffChars = 40000

// HandoffExtract holds the mechanical extract of an earlier conversation:
// its latest compaction summary (if any), the most recent messages after
// that compaction that fit within the character budget, and the count of
// earlier messages dropped to fit.
type HandoffExtract struct {
	Summary  string
	Messages []Message
	Omitted  int
}

// ExtractClaudeHandoff reads a Claude session JSONL log and returns its
// latest compaction summary and the messages that followed it, trimmed
// from the oldest message to stay within maxChars (default
// MaxHandoffChars when <= 0).
func ExtractClaudeHandoff(path string, maxChars int) (HandoffExtract, error) {
	if maxChars <= 0 {
		maxChars = MaxHandoffChars
	}
	f, err := os.Open(path)
	if err != nil {
		return HandoffExtract{}, err
	}
	f.Close()

	var summary string
	var msgs []Message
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
		if json.Unmarshal(line, &e) != nil || e.IsSidechain {
			return
		}
		if e.IsCompactSummary {
			var text string
			if json.Unmarshal(e.Message.Content, &text) != nil {
				text = claudeText(e.Message.Content)
			}
			text = strings.TrimSpace(text)
			if text != "" {
				summary = text
				msgs = nil
				lastID = ""
			}
			return
		}
		add := func(from, text string) {
			msgs = append(msgs, Message{Timestamp: parseTime(e.Timestamp), From: from, Text: text})
		}
		switch e.Type {
		case "assistant":
			text := claudeText(e.Message.Content)
			if text == "" || e.Message.Model == "<synthetic>" {
				return
			}
			if e.Message.ID != "" && e.Message.ID == lastID && len(msgs) > 0 && msgs[len(msgs)-1].From == "agent" {
				msgs[len(msgs)-1].Text += "\n\n" + text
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

	return trimHandoff(summary, msgs, maxChars), nil
}

// ExtractCodexHandoff reads a Codex session file and returns the person's
// messages and Codex's last reply, trimmed from the oldest message to stay
// within maxChars (default MaxHandoffChars when <= 0).
func ExtractCodexHandoff(path string, maxChars int) (HandoffExtract, error) {
	if maxChars <= 0 {
		maxChars = MaxHandoffChars
	}
	f, err := os.Open(path)
	if err != nil {
		return HandoffExtract{}, err
	}
	f.Close()

	conv := parseCodex(path)
	var msgs []Message
	for _, p := range conv.Prompts {
		msgs = append(msgs, Message{Timestamp: p.Timestamp, From: "person", Text: p.Text})
	}
	if conv.LastReply.Text != "" {
		msgs = append(msgs, Message{Timestamp: conv.LastReply.Timestamp, From: "agent", Text: conv.LastReply.Text})
	}
	return trimHandoff("", msgs, maxChars), nil
}

func trimHandoff(summary string, msgs []Message, maxChars int) HandoffExtract {
	budget := maxChars
	if len(summary) > budget {
		summary = summary[len(summary)-budget:]
		return HandoffExtract{Summary: summary, Omitted: len(msgs)}
	}
	budget -= len(summary)

	keptStart := len(msgs)
	used := 0
	for i := len(msgs) - 1; i >= 0; i-- {
		cost := len(msgs[i].From) + 4 + len(msgs[i].Text) + 2
		if used+cost > budget && keptStart < len(msgs) {
			break
		}
		if used+cost > budget {
			// Even the single newest message exceeds budget: keep its tail.
			tail := msgs[i].Text
			if budget > 32 && len(tail) > budget-32 {
				tail = tail[len(tail)-(budget-32):]
			}
			msgs[i].Text = tail
			keptStart = i
			break
		}
		used += cost
		keptStart = i
	}
	return HandoffExtract{
		Summary:  summary,
		Messages: msgs[keptStart:],
		Omitted:  keptStart,
	}
}

// HandoffDocInput holds the metadata and extracted conversation written
// into a handoff markdown file for a moved agent pane.
type HandoffDocInput struct {
	Dock           string
	BayID          string
	Surface        string
	Item           string
	CWD            string
	FromAgent      string
	FromLogin      string
	ToAgent        string
	ToAccount      string
	Branch         string
	Head           string
	Dirty          bool
	ChangedFiles   int
	TranscriptPath string
	Extract        HandoffExtract
	// NoExtract says why Extract is empty.
	NoExtract string
}

// FormatHandoffDoc renders a plain-markdown handoff document for the new
// agent taking over a pane.
func FormatHandoffDoc(in HandoffDocInput) string {
	var b strings.Builder
	b.WriteString("# Agent handoff\n\n")
	fmt.Fprintf(&b, "- Bay: `%s/%s` (pane `%s`)\n", in.Dock, in.BayID, in.Surface)
	if in.Item != "" {
		fmt.Fprintf(&b, "- Docket item: `%s` (run `docket show %s`)\n", in.Item, in.Item)
	}
	fmt.Fprintf(&b, "- Working directory: `%s`\n", in.CWD)
	from := in.FromAgent
	if in.FromLogin != "" {
		from += " (" + in.FromLogin + ")"
	}
	to := in.ToAgent
	if in.ToAccount != "" {
		to += " (account " + in.ToAccount + ")"
	}
	fmt.Fprintf(&b, "- Move: %s -> %s\n", from, to)
	if in.Branch != "" || in.Head != "" {
		dirty := "clean"
		if in.Dirty {
			dirty = fmt.Sprintf("dirty (%d changed files)", in.ChangedFiles)
		}
		fmt.Fprintf(&b, "- Git: branch `%s`, HEAD `%s`, %s\n", in.Branch, in.Head, dirty)
	}
	if in.TranscriptPath != "" {
		fmt.Fprintf(&b, "- Earlier conversation log (searchable): `%s`\n", in.TranscriptPath)
	}

	if in.NoExtract != "" {
		fmt.Fprintf(&b, "\n## Earlier conversation\n\nThis file has no extract of the earlier conversation: %s.\n", in.NoExtract)
	}

	if in.Extract.Summary != "" {
		b.WriteString("\n## Last compaction summary\n\n")
		b.WriteString(in.Extract.Summary)
		b.WriteString("\n")
	}

	if len(in.Extract.Messages) > 0 {
		b.WriteString("\n## Recent messages\n\n")
		if in.Extract.Omitted > 0 {
			fmt.Fprintf(&b, "_(%d earlier messages omitted to stay within the %d-character budget; search the conversation log above if needed.)_\n\n",
				in.Extract.Omitted, MaxHandoffChars)
		}
		for _, m := range in.Extract.Messages {
			fmt.Fprintf(&b, "**%s:** %s\n\n", m.From, m.Text)
		}
	}
	return b.String()
}
