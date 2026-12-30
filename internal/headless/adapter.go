package headless

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// maxEvent is the longest line read from a round's events, in bytes.
const maxEvent = 64 << 20

type adapter interface {
	startArgs(r *Record) ([]string, error)
	conversationID(event []byte) string
	// tokens returns the count that an event reports, if it reports one.
	tokens(event []byte) (Tokens, bool)
	// finish writes the round's result file from its events, for a
	// program that does not write it itself.
	finish(r *Record) error
	roles() []string
	// env returns the program's environment, given the round's.
	env(base []string) []string
}

func programAdapter(program string) (adapter, error) {
	switch program {
	case "codex":
		return codexAdapter{}, nil
	case "claude":
		return claudeAdapter{}, nil
	}
	return nil, fmt.Errorf("--headless supports Codex and Claude only (got %q)", program)
}

// ValidateRound checks the program and role supported for headless rounds.
func ValidateRound(program, role string) error {
	adapter, err := programAdapter(program)
	if err != nil {
		return err
	}
	if role != Review && role != Implement {
		return fmt.Errorf("--headless supports --role review or implement (got %q)", role)
	}
	if !slices.Contains(adapter.roles(), role) {
		return fmt.Errorf("headless %s supports --role %s only", program, strings.Join(adapter.roles(), " or "))
	}
	return nil
}

type codexAdapter struct{}

func (codexAdapter) startArgs(r *Record) ([]string, error) {
	sandbox := "read-only"
	if r.Role == Implement {
		sandbox = "workspace-write"
	}
	args := []string{"exec", "--json", "--skip-git-repo-check", "-s", sandbox, "-C", r.programDir(), "-c", "approval_policy=never"}
	if r.Role == Implement {
		var roots strings.Builder
		if err := toml.NewEncoder(&roots).Encode(map[string][]string{"writable_roots": {filepath.Join(r.Clone, ".git"), r.TempDir()}}); err != nil {
			return nil, fmt.Errorf("encoding writable roots: %w", err)
		}
		_, value, _ := strings.Cut(roots.String(), "=")
		// The system's temporary folders are not writable: another bay
		// can be in one. The round has its own, beside its clone.
		args = append(args, "-c", "sandbox_workspace_write.writable_roots="+strings.TrimSpace(value),
			"-c", "sandbox_workspace_write.network_access=false",
			"-c", "sandbox_workspace_write.exclude_tmpdir_env_var=true",
			"-c", "sandbox_workspace_write.exclude_slash_tmp=true")
	}
	args = append(args, "-o", r.ResultPath)
	if r.Model != "" {
		args = append(args, "-m", r.Model)
	}
	if r.Effort != "" {
		args = append(args, "-c", "model_reasoning_effort="+r.Effort)
	}
	if r.Continues != "" {
		args = append(args, "resume", r.ConversationID)
	}
	return append(args, "-"), nil
}

// TempDir is an implement round's temporary folder, given to Codex as
// TMPDIR.
func (r Record) TempDir() string { return filepath.Join(filepath.Dir(r.Clone), "tmp") }

func (r Record) programDir() string {
	if r.Role == Implement {
		return r.Clone
	}
	return r.Worktree
}

func (codexAdapter) roles() []string { return []string{Review, Implement} }

func (codexAdapter) env(base []string) []string { return base }

// finish has nothing to do: Codex writes the result file itself.
func (codexAdapter) finish(*Record) error { return nil }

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

// ModelLabel says which model the round runs, as its agent's name when it has
// one, and "" for the program's own choice.
func (r Record) ModelLabel() string {
	if r.Agent != "" {
		return r.Agent
	}
	return r.Model
}

// sessionEnv lists the variables by which a pane or a Claude Code
// session tells its child processes about itself. A round is neither's.
// programEnv also leaves out Antigravity's, which begin ANTIGRAVITY_.
var sessionEnv = []string{
	"TMUX", "TMUX_PANE",
	"CLAUDECODE", "CLAUDE_PID", "CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_ENTRYPOINT",
	"CLAUDE_CODE_MESSAGING_SOCKET", "CLAUDE_CODE_MESSAGING_TOKEN", "CLAUDE_CODE_CHILD_SESSION",
	"CLAUDE_CODE_SESSION_ATTENDED", "CLAUDE_CODE_CHILD_NOTES_DIR", "CLAUDE_CODE_EXECPATH",
}

func programEnv(role string) []string {
	base := os.Environ()
	if role == Implement {
		base = withoutRepositoryEnv(base)
	}
	return slices.DeleteFunc(base, func(item string) bool {
		name, _, _ := strings.Cut(item, "=")
		return slices.Contains(sessionEnv, name) || strings.HasPrefix(name, "ANTIGRAVITY_")
	})
}

// claudeAdapter runs Claude Code in print mode. It supports reviews
// only: Claude's sandbox lets shell commands write its own temporary
// folder, which other sessions share, so an implement round could not be
// kept to its clone.
type claudeAdapter struct{}

func (claudeAdapter) roles() []string { return []string{Review} }

// claudeEnv lists the variables a Claude review gets: those that locate
// the person's login and settings, those of the logins Claude Code
// supports, and those that say how to reach the API.
var claudeEnv = []string{
	"HOME", "PATH", "USER", "LOGNAME", "SHELL", "TERM", "TZ", "TMPDIR",
	"LANG", "LANGUAGE", "LC_ALL", "LC_CTYPE", "LC_COLLATE", "LC_MESSAGES", "LC_MONETARY", "LC_NUMERIC", "LC_TIME",
	"CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN",
	"CLAUDE_CODE_USE_BEDROCK", "AWS_PROFILE", "AWS_REGION", "AWS_DEFAULT_REGION", "AWS_ACCESS_KEY_ID",
	"AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_BEARER_TOKEN_BEDROCK", "AWS_CONFIG_FILE", "AWS_SHARED_CREDENTIALS_FILE",
	"CLAUDE_CODE_USE_VERTEX", "CLOUD_ML_REGION", "GOOGLE_APPLICATION_CREDENTIALS", "GOOGLE_CLOUD_PROJECT",
	"NODE_EXTRA_CA_CERTS", "SSL_CERT_FILE", "SSL_CERT_DIR",
	"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "ALL_PROXY", "https_proxy", "http_proxy", "no_proxy", "all_proxy",
}

// ClaudeEnvAllowed reports whether a Claude round may get the variable.
func ClaudeEnvAllowed(name string) bool {
	return slices.Contains(claudeEnv, name) || strings.HasPrefix(name, "ANTHROPIC_") || name == "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"
}

func (claudeAdapter) env(base []string) []string {
	env := slices.DeleteFunc(slices.Clone(base), func(item string) bool {
		name, _, _ := strings.Cut(item, "=")
		return !ClaudeEnvAllowed(name) || name == "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"
	})
	return append(env, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1")
}

func (claudeAdapter) startArgs(r *Record) ([]string, error) {
	// --restricted confines the file tools to the working folder and
	// loads no user or project settings; --safe-mode leaves out
	// CLAUDE.md, memory, skills and plugins; --tools leaves the tools
	// that only read. Hooks and MCP servers are off, and the conversation
	// is not saved.
	args := []string{"-p", "--output-format", "stream-json", "--verbose", "--restricted", "--safe-mode",
		"--no-session-persistence",
		"--tools", "Read,Grep,Glob", "--permission-mode", "dontAsk",
		"--strict-mcp-config", "--mcp-config", `{"mcpServers":{}}`,
		"--settings", `{"disableAllHooks":true}`, "--disallowedTools", "mcp__*"}
	if r.Model != "" {
		args = append(args, "--model", r.Model)
	}
	if r.Effort != "" {
		args = append(args, "--effort", r.Effort)
	}
	return args, nil
}

type claudeEvent struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	SessionID string `json:"session_id"`
	IsError   bool   `json:"is_error"`
	Result    string `json:"result"`
}

func (claudeAdapter) conversationID(line []byte) string {
	var event claudeEvent
	if json.Unmarshal(line, &event) == nil && event.Type == "system" && event.Subtype == "init" {
		return event.SessionID
	}
	return ""
}

// finish writes the text of the last result event as the round's result.
func (claudeAdapter) finish(r *Record) error {
	events, err := os.Open(r.EventsPath)
	if err != nil {
		return err
	}
	defer events.Close()
	var last *claudeEvent
	scanner := bufio.NewScanner(events)
	scanner.Buffer(nil, maxEvent)
	for scanner.Scan() {
		var event claudeEvent
		if json.Unmarshal(scanner.Bytes(), &event) == nil && event.Type == "result" {
			last = &event
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if last == nil {
		return nil
	}
	if err := os.WriteFile(r.ResultPath, []byte(last.Result), 0o600); err != nil {
		return err
	}
	if last.IsError {
		return fmt.Errorf("claude ended with %s", last.Subtype)
	}
	return nil
}
