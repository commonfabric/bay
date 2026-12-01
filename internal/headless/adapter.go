package headless

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"syscall"
)

type adapter interface {
	startArgs(r *Record, prompt string) []string
	conversationID(event []byte) string
	interrupt(pid int) error
}

func programAdapter(program string) (adapter, error) {
	if program == "codex" {
		return codexAdapter{}, nil
	}
	return nil, fmt.Errorf("--headless supports Codex only (got %q)", program)
}

// ValidateReview checks the program and role supported for headless rounds.
func ValidateReview(program, role string) error {
	if _, err := programAdapter(program); err != nil {
		return err
	}
	if role != "review" {
		return fmt.Errorf("--headless supports only --role review (got %q)", role)
	}
	return nil
}

type codexAdapter struct{}

func (codexAdapter) startArgs(r *Record, prompt string) []string {
	args := []string{"exec", "--json", "-s", "read-only", "-C", r.Worktree, "-c", "approval_policy=never", "-o", r.Latest().Result}
	if r.Model != "" {
		args = append(args, "--model", r.Model)
	}
	return append(args, "--", prompt)
}

func (codexAdapter) conversationID(line []byte) string {
	var event struct {
		Type     string `json:"type"`
		ThreadID string `json:"thread_id"`
	}
	if json.Unmarshal(line, &event) == nil && event.Type == "thread.started" {
		return event.ThreadID
	}
	return ""
}

func (codexAdapter) interrupt(pid int) error { return syscall.Kill(pid, syscall.SIGINT) }

func programEnv() []string {
	var env []string
	for _, item := range os.Environ() {
		if strings.HasPrefix(item, "TMUX=") || strings.HasPrefix(item, "TMUX_PANE=") {
			continue
		}
		env = append(env, item)
	}
	return env
}

// Reserved reports the program names taken by bay agent subcommands.
func Reserved(name string) bool {
	switch name {
	case "wait", "show", "ls", "stop", "end", "reopen":
		return true
	}
	return false
}

func ReservedError(name string) error {
	return fmt.Errorf("agent or profile %q uses a reserved name; rename it in your bay config", name)
}
