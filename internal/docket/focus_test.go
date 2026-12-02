package docket

import (
	"slices"
	"strings"
	"testing"
)

func TestParseKeysNamesTheReportsOfGainingAndLosingTheKeyboard(t *testing.T) {
	keys, rest := ParseKeys("j\x1b[I\x1b[Ok")
	if want := []string{"j", "focus-in", "focus-out", "k"}; !slices.Equal(keys, want) || rest != "" {
		t.Fatalf("keys %q rest %q, want %q", keys, rest, want)
	}
}

func TestTheFootNamesTheKeyThatBringsTheKeyboardWhileItIsElsewhere(t *testing.T) {
	s := NewSidebar(map[string]Item{"one": {Name: "one", Status: "open", Level: "front"}})
	foot := func() string { return Line{Spans: s.foot(60)}.String() }
	if got := foot(); !strings.Contains(got, "? help") || strings.Contains(got, ListFocusHint) {
		t.Fatalf("with the keyboard: %q", got)
	}
	s.SetFocused(false)
	if got := foot(); strings.Contains(got, "? help") || !strings.Contains(got, ListFocusHint) {
		t.Fatalf("without the keyboard: %q", got)
	}
	// A key that waits for another key still shows the keys it accepts.
	s.Key("m")
	if got := foot(); strings.Contains(got, ListFocusHint) {
		t.Fatalf("a prompt without the keyboard: %q", got)
	}
	s.Key("esc")
	s.SetFocused(true)
	if got := foot(); !strings.Contains(got, "? help") || strings.Contains(got, ListFocusHint) {
		t.Fatalf("with the keyboard again: %q", got)
	}
}

func TestAStatusPagesBarNamesTheKeyThatBringsTheKeyboardWhileItIsElsewhere(t *testing.T) {
	v := NewPageView("one")
	v.SetPage(Page{Lines: []Line{{Spans: []Span{{"a line", ""}}}}})
	bar := func() string {
		lines, _ := v.Render(80, 5)
		return lines[len(lines)-1].String()
	}
	if got := bar(); !strings.Contains(got, "scroll") || strings.Contains(got, PageFocusHint) {
		t.Fatalf("with the keyboard: %q", got)
	}
	v.SetFocused(false)
	if got := bar(); strings.Contains(got, "scroll") || !strings.Contains(got, PageFocusHint) {
		t.Fatalf("without the keyboard: %q", got)
	}
	// A notice is shown wherever the keyboard is.
	v.SetNotice("sent")
	if got := bar(); !strings.Contains(got, "sent") {
		t.Fatalf("a notice without the keyboard: %q", got)
	}
}
