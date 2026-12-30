package headless

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
)

// The kinds of Step.
const (
	StepMessage = "message" // what the agent wrote
	StepThought = "thought" // its summary of its reasoning
	StepCommand = "command" // a shell command
	StepFiles   = "files"   // files it changed
	StepTool    = "tool"    // any other tool it used
	StepError   = "error"   // an error the program reported
)

// Step is one thing that a round's agent did.
type Step struct {
	Kind   string
	Text   string
	Output string // the end of what a command printed
	// Running says that the step has not ended, and Failed that it ended
	// with an error.
	Running, Failed bool
	id              string
}

// outputKept is how many bytes at the end of a command's output a Step keeps.
const outputKept = 2000

// Activity reads the steps of a round from its events, a part at a time.
type Activity struct {
	Steps   []Step
	offset  int64
	partial []byte
}

// Read adds what the round's program has written since the last Read.
func (a *Activity) Read(r Record) error {
	file, err := os.Open(r.EventsPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := file.Seek(a.offset, io.SeekStart); err != nil {
		return err
	}
	data, err := io.ReadAll(file)
	a.offset += int64(len(data))
	a.partial = append(a.partial, data...)
	for {
		line, rest, ok := bytes.Cut(a.partial, []byte("\n"))
		if !ok {
			return err
		}
		a.partial = rest
		a.add(line)
	}
}

// put adds a step, or replaces the one with its ID.
func (a *Activity) put(s Step) {
	if s.id != "" {
		if k := slices.IndexFunc(a.Steps, func(o Step) bool { return o.id == s.id }); k >= 0 {
			a.Steps[k] = s
			return
		}
	}
	a.Steps = append(a.Steps, s)
}

type eventError struct {
	Message string `json:"message"`
}

type codexItem struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Text     string `json:"text"`
	Command  string `json:"command"`
	Output   string `json:"aggregated_output"`
	ExitCode *int   `json:"exit_code"`
	Status   string `json:"status"`
	Server   string `json:"server"`
	Tool     string `json:"tool"`
	Query    string `json:"query"`
	Message  string `json:"message"`
	Changes  []struct {
		Path string `json:"path"`
		Kind string `json:"kind"`
	} `json:"changes"`
}

// add reads one line of events. Both programs' events name their type, and
// no type has two meanings.
func (a *Activity) add(line []byte) {
	var event struct {
		Type    string          `json:"type"`
		Item    *codexItem      `json:"item"`
		Error   *eventError     `json:"error"`
		Message json.RawMessage `json:"message"`
	}
	if json.Unmarshal(line, &event) != nil {
		return
	}
	switch event.Type {
	case "item.started", "item.updated", "item.completed":
		if event.Item != nil {
			a.addItem(*event.Item, event.Type != "item.completed")
		}
	case "turn.failed":
		if event.Error != nil {
			a.put(Step{Kind: StepError, Text: event.Error.Message, Failed: true})
		}
	case "error":
		var text string
		if json.Unmarshal(event.Message, &text) == nil {
			a.put(Step{Kind: StepError, Text: text, Failed: true})
		}
	case "assistant", "user":
		a.addClaude(event.Message)
	}
}

func (a *Activity) addItem(i codexItem, running bool) {
	s := Step{id: i.ID, Running: running, Failed: i.Status == "failed" || i.Status == "declined"}
	switch i.Type {
	case "agent_message":
		s.Kind, s.Text = StepMessage, i.Text
	case "reasoning":
		s.Kind, s.Text = StepThought, i.Text
	case "command_execution":
		s.Kind, s.Text, s.Output = StepCommand, plainCommand(i.Command), tail(i.Output)
		if i.ExitCode != nil && *i.ExitCode != 0 {
			s.Failed = true
			s.Output = strings.TrimRight(s.Output, "\n") + fmt.Sprintf("\nexit status %d", *i.ExitCode)
		}
	case "file_change":
		var files []string
		for _, c := range i.Changes {
			files = append(files, c.Kind+" "+c.Path)
		}
		s.Kind, s.Text = StepFiles, strings.Join(files, "\n")
	case "error":
		s.Kind, s.Text, s.Failed = StepError, i.Message, true
	case "tool_call":
		// Codex reports a shell command as this tool and as a command.
		if i.Tool == "exec" {
			return
		}
		s.Kind, s.Text = StepTool, i.Tool
	default:
		s.Kind = StepTool
		s.Text = strings.Join(strings.Fields(strings.Join([]string{strings.ReplaceAll(i.Type, "_", " "), i.Server, i.Tool, i.Query}, " ")), " ")
	}
	a.put(s)
}

// addClaude reads the message of one of Claude Code's events: text, tools
// it uses, and what the tools gave.
func (a *Activity) addClaude(message json.RawMessage) {
	var m struct {
		Content []struct {
			Type      string          `json:"type"`
			Text      string          `json:"text"`
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Input     json.RawMessage `json:"input"`
			ToolUseID string          `json:"tool_use_id"`
			IsError   bool            `json:"is_error"`
		} `json:"content"`
	}
	// A message with only text gives it as a string, which is the brief.
	if json.Unmarshal(message, &m) != nil {
		return
	}
	for _, c := range m.Content {
		switch c.Type {
		case "text":
			a.put(Step{Kind: StepMessage, Text: c.Text})
		case "tool_use":
			a.put(Step{Kind: StepTool, Text: c.Name + " " + string(c.Input), Running: true, id: c.ID})
		case "tool_result":
			for k := range a.Steps {
				if a.Steps[k].id == c.ToolUseID {
					a.Steps[k].Running, a.Steps[k].Failed = false, c.IsError
				}
			}
		}
	}
}

var shellWrap = regexp.MustCompile(`^\S*/(?:ba|z)?sh -l?c ((?s:.*))$`)

// plainCommand is a command without the shell that Codex runs it in.
func plainCommand(command string) string {
	m := shellWrap.FindStringSubmatch(command)
	if m == nil {
		return command
	}
	inner := m[1]
	for _, quote := range []string{"'", `"`} {
		if body, ok := strings.CutPrefix(inner, quote); ok {
			if body, ok = strings.CutSuffix(body, quote); ok && !strings.ContainsAny(body, quote+`\`) {
				return body
			}
		}
	}
	return inner
}

// tail is the end of a command's output, from the start of a line.
func tail(text string) string {
	if len(text) <= outputKept {
		return text
	}
	text = text[len(text)-outputKept:]
	if _, rest, ok := strings.Cut(text, "\n"); ok {
		return rest
	}
	return strings.ToValidUTF8(text, "")
}

// Active reports whether the round waits or runs.
func (r Record) Active() bool { return r.active() }
