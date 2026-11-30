package transcript

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClaudeMessages(t *testing.T) {
	lines := []string{
		`{"type":"user","origin":{"kind":"human"},"message":{"content":"one"}}`,
		`{"type":"assistant","message":{"id":"a","content":[{"type":"thinking","thinking":"x"}]}}`,
		`{"type":"assistant","message":{"id":"a","content":[{"type":"text","text":"reply"}]}}`,
		`{"type":"assistant","message":{"id":"a","content":[{"type":"tool_use"}]}}`,
		`{"type":"user","message":{"content":[{"type":"tool_result","content":"output"}]}}`,
		`{"type":"assistant","message":{"id":"a","content":[{"type":"text","text":"more"}]}}`,
		`{"type":"attachment","attachment":{"type":"queued_command","prompt":"while you work","origin":{"kind":"human"}}}`,
		`{"type":"attachment","attachment":{"type":"queued_command","prompt":"done","origin":{"kind":"task-notification"}}}`,
		`{"type":"user","isMeta":true,"origin":{"kind":"peer"},"message":{"content":"from a session"}}`,
		`{"type":"user","isMeta":true,"message":{"content":"a notice"}}`,
		`{"type":"user","isCompactSummary":true,"message":{"content":"a summary"}}`,
		`{"type":"user","message":{"content":[{"type":"image"},{"type":"text","text":"with a picture"}]}}`,
		`{"type":"user","isSidechain":true,"message":{"content":"a subagent"}}`,
		`{"type":"user","message":{"content":"<command-name>/x</command-name>"}}`,
	}
	path := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	msgs, err := ClaudeMessages(path)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range msgs {
		got = append(got, m.From+": "+m.Text)
	}
	want := []string{"person: one", "agent: reply\n\nmore", "person: while you work",
		"session: from a session", "person: with a picture"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestClaudeMessagesOfAMissingFile(t *testing.T) {
	if _, err := ClaudeMessages(filepath.Join(t.TempDir(), "none.jsonl")); err == nil {
		t.Error("no error")
	}
}

func TestFindClaudeSessionRefusesAPattern(t *testing.T) {
	for _, id := range []string{"", "*", "../x"} {
		if _, err := FindClaudeSession(t.TempDir(), id); err == nil {
			t.Errorf("%q: no error", id)
		}
	}
}
