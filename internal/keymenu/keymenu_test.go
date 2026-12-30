package keymenu

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestLines(t *testing.T) {
	m := Menu{Title: "Agent", Rows: []Row{{"o", []string{"opus", "claude", "default"}}, {"x", []string{"codex", "codex", ""}}}, Foot: []string{"Esc: cancel"}}
	want := []string{"  Agent", "", "  o  opus   claude  default", "  x  codex  codex", "", "  Esc: cancel"}
	if got := m.Lines(60, 20); !slices.Equal(got, want) {
		t.Errorf("lines = %q", got)
	}
}

func TestLinesFitTheTerminal(t *testing.T) {
	m := Menu{Title: "Agent", Problems: []string{strings.Repeat("word ", 20)}, Foot: []string{"Esc: cancel"}}
	for range 30 {
		m.Rows = append(m.Rows, Row{"a", []string{strings.Repeat("n", 50)}})
	}
	got := m.Lines(40, 14)
	shown := 0
	for _, line := range got {
		if strings.HasPrefix(line, "  a  ") {
			shown++
		}
	}
	more := fmt.Sprintf("     and %d more", len(m.Rows)-shown)
	if len(got) != 14 || shown == 0 || !slices.Contains(got, more) || got[13] != "  Esc: cancel" {
		t.Errorf("%d lines: %q", len(got), got)
	}
	for _, line := range got {
		if len([]rune(line)) > 40 {
			t.Errorf("too wide: %q", line)
		}
	}
}
