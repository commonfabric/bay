package transcript

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtractClaudeHandoff_UsesLastCompactionAndCapsSize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conv.jsonl")
	lines := []string{
		`{"type":"user","origin":{"kind":"human"},"message":{"content":"very old prompt"}}`,
		`{"type":"user","isCompactSummary":true,"message":{"content":"Compacted summary of earlier work."}}`,
		`{"type":"user","origin":{"kind":"human"},"message":{"content":"first prompt after compaction"}}`,
		`{"type":"assistant","message":{"id":"a1","content":[{"type":"text","text":"first reply after compaction"}]}}`,
		`{"type":"user","origin":{"kind":"human"},"message":{"content":"latest prompt"}}`,
		`{"type":"assistant","message":{"id":"a2","content":[{"type":"text","text":"latest reply"}]}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ext, err := ExtractClaudeHandoff(path, MaxHandoffChars)
	if err != nil {
		t.Fatal(err)
	}
	if ext.Summary != "Compacted summary of earlier work." {
		t.Errorf("summary = %q", ext.Summary)
	}
	if len(ext.Messages) != 4 || ext.Messages[0].Text != "first prompt after compaction" {
		t.Errorf("messages = %+v, want 4 messages after compaction", ext.Messages)
	}

	// Small budget drops older messages while keeping the summary and newest messages.
	small, err := ExtractClaudeHandoff(path, len(ext.Summary)+60)
	if err != nil {
		t.Fatal(err)
	}
	if small.Omitted == 0 || len(small.Messages) == 0 || small.Messages[len(small.Messages)-1].Text != "latest reply" {
		t.Errorf("trimmed extract = %+v, want omitted > 0 and latest reply kept", small)
	}

	doc := FormatHandoffDoc(HandoffDocInput{
		Dock: "bay", BayID: "b1", Surface: "agent", Item: "quota",
		CWD: "/work/b1", FromAgent: "opus", ToAgent: "codex",
		Branch: "feat", Head: "abc1234", Dirty: true, ChangedFiles: 2,
		TranscriptPath: path, Extract: small,
	})
	for _, want := range []string{"docket show quota", "opus -> codex", "branch `feat`", "Compacted summary", "latest reply", path} {
		if !strings.Contains(doc, want) {
			t.Errorf("handoff doc missing %q:\n%s", want, doc)
		}
	}
}
