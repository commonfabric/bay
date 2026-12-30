package keymenu

import (
	"fmt"
	"io"
	"os"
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

func TestLinesCutTheWidestColumn(t *testing.T) {
	m := Menu{Rows: []Row{{"n", []string{"neon", strings.Repeat("w", 40), "default"}}, {"x", []string{"codex", "codex", ""}}}}
	want := []string{"  n  neon   " + strings.Repeat("w", 18) + "…  default", "  x  codex  codex", ""}
	if got := m.Lines(40, 20); !slices.Equal(got, want) {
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
	hidden := len(m.Rows) - shown
	more := fmt.Sprintf("     and %d more: %s", hidden, strings.TrimSpace(strings.Repeat("a ", hidden)))
	if len(more) > 40 {
		more = more[:39] + "…"
	}
	if len(got) != 14 || shown == 0 || !slices.Contains(got, more) || got[13] != "  Esc: cancel" {
		t.Errorf("%d lines: %q", len(got), got)
	}
	for _, line := range got {
		if len([]rune(line)) > 40 {
			t.Errorf("too wide: %q", line)
		}
	}
}

func TestEditDrawsOnceForKeysThatWait(t *testing.T) {
	in, typed, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	defer typed.Close()
	s := Open(in, io.Discard)
	drawn := 0
	view := func() ([]string, int, int) {
		// The line is drawn when nothing waits, and only then is more typed.
		drawn++
		fmt.Fprint(typed, strings.Repeat("a", 1000))
		return nil, 0, 0
	}
	for range 2000 {
		if key := s.Edit(view); key != 'a' {
			t.Fatalf("key %d", key)
		}
	}
	if drawn != 2 {
		t.Errorf("drawn %d times", drawn)
	}
}
