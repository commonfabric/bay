package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/picker"
)

func popupItems() map[string]docket.Item {
	area := "tools"
	return map[string]docket.Item{
		docket.RootItem: {Name: docket.RootItem, Kind: "area", Status: "open"},
		"tools":         {Name: "tools", Kind: "area", Status: "open", Title: "All tools"},
		"search":        {Name: "search", Kind: "goal", Status: "open", Parent: &area},
		"loose":         {Name: "loose", Kind: "goal", Status: "open"},
		"old":           {Name: "old", Kind: "area", Status: "closed"},
	}
}

func typeLine(l *itemLine, text string) {
	for _, c := range text {
		l.press(int(c))
	}
}

func TestItemLineBeginsAtTheNearestArea(t *testing.T) {
	for shown, want := range map[string]string{
		"search": "tools", "tools": "tools", "loose": "inbox", "": "inbox", docket.RootItem: "the top of the tree",
	} {
		if got := newItemLine(popupItems(), shown).under(); got != want {
			t.Errorf("%q: under %q, want %q", shown, got, want)
		}
	}
}

func TestRowItem(t *testing.T) {
	for key, want := range map[string]string{"search": "search", "\x00search": "search", "search labs/b3": "search", "search r12": "search", "": ""} {
		if got := rowItem(key); got != want {
			t.Errorf("%q: %q, want %q", key, got, want)
		}
	}
}

func TestItemLineArguments(t *testing.T) {
	const tab = picker.KeyTab
	for _, c := range []struct {
		tabs  int
		agent string
		want  []string
	}{
		{0, "", []string{"docket", "new", "--start", "--under=tools", "--", "-é fix"}},
		{0, "opus", []string{"docket", "new", "--start", "--under=tools", "--agent=opus", "--", "-é fix"}},
		{1, "opus", []string{"docket", "new", "--under=tools", "--", "-é fix"}},
		{2, "", []string{"docket", "new", "--idea", "--under=tools", "--", "-é fix"}},
		{3, "", []string{"docket", "new", "--ongoing", "--under=tools", "--", "-é fix"}},
	} {
		l := newItemLine(popupItems(), "search")
		l.agent = c.agent
		typeLine(l, "-é fix")
		for range c.tabs {
			l.press(tab)
		}
		if l.press(picker.KeyEnter) != wantItem || !slices.Equal(l.args(), c.want) {
			t.Errorf("args = %q, want %q", l.args(), c.want)
		}
	}
	chosen := &itemLine{repo: "labs"}
	if args := chosen.args(); !slices.Contains(args, "--repo=labs") {
		t.Errorf("with a repository chosen: %q", args)
	}
	if args := newItemLine(popupItems(), docket.RootItem).args(); !slices.Contains(args, "--under=") {
		t.Errorf("at the top: %q", args)
	}
	if args := newItemLine(popupItems(), "loose").args(); strings.Contains(strings.Join(args, " "), "--under") {
		t.Errorf("for the inbox: %q", args)
	}
}

func TestItemLineEditing(t *testing.T) {
	l := &itemLine{}
	typeLine(l, "one two three")
	for _, k := range []int{picker.KeyWordDelete, picker.KeyHome, 'X', picker.KeyRight, picker.KeyDelete, picker.KeyEnd, picker.KeyBackspace, picker.KeyLeft, 'Y'} {
		l.press(k)
	}
	if got := string(l.text); got != "Xoe twYo" {
		t.Errorf("text = %q", got)
	}
	l.press(picker.KeyEnd)
	if l.press(picker.KeyCtrlU); len(l.text) != 0 || l.at != 0 {
		t.Errorf("after Ctrl-U: %q at %d", string(l.text), l.at)
	}
	for _, k := range []int{picker.KeyPasteStart, 'a', picker.KeyEnter, 'b', picker.KeyTab, 'c', picker.KeyPasteEnd} {
		if l.press(k) != wantKey {
			t.Errorf("a pasted key ended the line")
		}
	}
	if got := string(l.text); got != "a\nb c" || l.kind != itemStart {
		t.Errorf("pasted %q, kind %v", got, l.kind)
	}
}

func TestItemLineWithNoText(t *testing.T) {
	l := &itemLine{}
	if l.press(picker.KeyEnter) != wantItem {
		t.Error("start needs no text")
	}
	l.press(picker.KeyTab)
	if l.press(picker.KeyEnter) != wantKey || l.note == "" {
		t.Error("a note needs a text")
	}
	if l.press(picker.KeyOption-'o') != wantKey || l.note == "" {
		t.Error("a note has no agent")
	}
	if l.press(picker.KeyShiftTab) != wantPlace || l.press(picker.KeyEscape) != wantNothing {
		t.Error("Shift-Tab or Escape")
	}
}

func TestItemLineShowsTheCursorWhereTheNextCharacterGoes(t *testing.T) {
	l := &itemLine{}
	typeLine(l, strings.Repeat("abcdefghij", 5))
	const width = 40
	for l.at > 0 {
		lines, row, column := l.lines("", width)
		cells := []rune(lines[row])
		if l.at < len(l.text) && cells[column] != l.text[l.at] {
			t.Fatalf("at %d: row %d column %d of %q", l.at, row, column, lines)
		}
		if len(cells) > width {
			t.Fatalf("too wide: %q", lines[row])
		}
		l.press(picker.KeyLeft)
	}
}

func TestPlaceRowsListTheOpenItems(t *testing.T) {
	names, rows := placeRows(popupItems())
	if want := []string{"", "tools", "loose", "search"}; !slices.Equal(names, want) || rows[1].Display != "tools  All tools" {
		t.Errorf("names = %q, rows = %v", names, rows)
	}
}

func TestTheViewMakesAnItemWithOptionC(t *testing.T) {
	for _, k := range viewBayKeys() {
		if k.Key == "M-c" && (k.Command != itemPopupCommand || k.Verb != itemPopupVerb || !k.Always) {
			t.Errorf("Option+c: %+v", k)
		}
	}
}
