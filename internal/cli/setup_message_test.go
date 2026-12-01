package cli

import (
	"slices"
	"strings"
	"testing"
)

func init() { installedTmuxDraws = func() bool { return false } }

func TestEveryHintKeepsThePanesDrawn(t *testing.T) {
	hints := 0
	for _, kb := range keybindingsFor(true) {
		if strings.Contains(kb.canonicalLine(), "display-message") {
			hints++
			if !strings.Contains(kb.canonicalLine(), "display-message -C -d 2000 ") {
				t.Errorf("%s: %s", kb.id(), kb.canonicalLine())
			}
		}
	}
	if hints != 3 {
		t.Errorf("%d hints, want 3", hints)
	}
	for _, kb := range keybindingsFor(false) {
		if strings.Contains(kb.canonicalLine(), "display-message -C") {
			t.Errorf("for an older tmux: %s", kb.canonicalLine())
		}
	}
}

// Setup offers to change the lines bay wrote for a tmux of the other kind,
// whether or not they are limited to bay's sessions, and no other line.
func TestSetupOffersTheFormTheInstalledTmuxTakes(t *testing.T) {
	ids := func(kbs []bayKeybinding, lines ...string) []string {
		var out []string
		for _, m := range mismatchedBindings(bayKeybindingsMarker+"\n"+strings.Join(lines, "\n"), kbs) {
			if m.hint {
				out = append(out, m.canonical.id())
			}
		}
		return out
	}
	all := func(kbs []bayKeybinding) (lines []string) {
		for _, kb := range kbs {
			lines = append(lines, kb.canonicalLine())
		}
		return lines
	}
	want := []string{"M-o", "bay-agent:b", "bay-agent:h"}
	for _, draws := range []bool{false, true} {
		if got := ids(keybindingsFor(draws), all(keybindingsFor(!draws))...); !slices.Equal(got, want) {
			t.Errorf("draws %v: offered %v, want %v", draws, got, want)
		}
		if got := ids(keybindingsFor(draws), all(keybindingsFor(draws))...); len(got) != 0 {
			t.Errorf("draws %v: offered %v for its own lines", draws, got)
		}
	}
	kbs := keybindingsFor(true)
	chord := findKeybinding(t, "", "M-o")
	if got := ids(kbs, "bind-key -n M-o "+chord.tmuxCommand()); !slices.Equal(got, []string{"M-o"}) {
		t.Errorf("a line from before bay limited its keys to its sessions: %v", got)
	}
	edited := strings.Replace(chord.canonicalLine(), "-d 2000", "-d 9000", 1)
	if got := ids(kbs, edited); len(got) != 0 {
		t.Errorf("a line the person edited: %v", got)
	}
	if got := ids(kbs, chord.canonicalLine(), "# bay-keep: M-o"); len(got) != 0 {
		t.Errorf("a line the person keeps: %v", got)
	}
}
