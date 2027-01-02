package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/docketwrite"
	"github.com/commonfabric/bay/internal/keymenu"
	"github.com/commonfabric/bay/internal/palette"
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
		lines, row, column := l.lines("", width, 30)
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

func TestItemLineOfALongTextFitsThePopup(t *testing.T) {
	const width, height = 40, 12
	l := &itemLine{}
	typeLine(l, strings.Repeat("漢字かな 12", 40))
	for l.at > 0 {
		lines, row, column := l.lines("Enter makes it.", width, height)
		if len(lines) > height || row >= len(lines) {
			t.Fatalf("%d lines, the cursor on %d", len(lines), row)
		}
		for _, line := range lines[2 : row+1] {
			if docket.TextWidth(line) > width {
				t.Fatalf("too wide: %q", line)
			}
		}
		if l.at < len(l.text) {
			before, rest := "", []rune(lines[row])
			for docket.TextWidth(before) < column {
				before, rest = before+string(rest[0]), rest[1:]
			}
			if rest[0] != l.text[l.at] {
				t.Fatalf("at %d the cursor is on %q, want %q", l.at, rest[0], l.text[l.at])
			}
		}
		l.press(picker.KeyLeft)
	}
}

func TestEscapeEndsAPasteThatHasNoEnd(t *testing.T) {
	for _, key := range []int{picker.KeyEscape, picker.KeyCtrlC} {
		l := &itemLine{}
		l.press(picker.KeyPasteStart)
		if l.press(key) != wantNothing {
			t.Errorf("key %d is dropped", key)
		}
	}
}

// popupRun types keys into the popup, and returns the arguments of each item
// it was asked to make. fail gives the error of each, by its number.
func popupRun(t *testing.T, f *spinoffFixture, l *itemLine, keys string, fail ...string) [][]string {
	t.Helper()
	in, typed, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if _, err := typed.WriteString(keys); err != nil {
		t.Fatal(err)
	}
	typed.Close()
	var made [][]string
	recents := palette.LoadRecents(filepath.Join(t.TempDir(), "recents.json"))
	runItemPopup(keymenu.Open(in, io.Discard), f.starter, f.items(t), l, recents, func(args []string) error {
		made = append(made, args)
		if n := len(made); n <= len(fail) && fail[n-1] != "" {
			return errors.New(fail[n-1])
		}
		return nil
	})
	return made
}

func TestItemPopupMakesOneItemForAnEnter(t *testing.T) {
	f := newItemFixture(t)
	note := func() *itemLine { return &itemLine{kind: itemNote, place: "tooling", placed: true} }
	want := []string{"docket", "new", "--under=tooling", "--", "one"}
	if made := popupRun(t, f, note(), "one\r\r\r"); len(made) != 1 || !slices.Equal(made[0], want) {
		t.Errorf("made %q", made)
	}
	if made := popupRun(t, f, note(), "one\x1b"); len(made) != 0 {
		t.Errorf("Escape made %q", made)
	}
	// After a failure and a key that takes the message away, the line is
	// as it was.
	if made := popupRun(t, f, note(), "one\r \r!\r", "docket is busy"); len(made) != 2 || made[1][4] != "one!" {
		t.Errorf("after a failure: %q", made)
	}
	if made := popupRun(t, f, note(), "one\rx\r", "item one"+itemWasMade+" no agent was started"); len(made) != 1 {
		t.Errorf("after an item was made with no agent: %q", made)
	}
}

func TestItemPopupUsesTheRepositoryOfTheInbox(t *testing.T) {
	f := newItemFixture(t)
	if _, err := docketwrite.Create(f.stateDir, docketwrite.NewItem{Text: "Inbox", Name: docketwrite.Inbox, Area: true}); err != nil {
		t.Fatal(err)
	}
	items := f.items(t)
	inbox := items[docketwrite.Inbox]
	inbox.Repo = "labs"
	items[docketwrite.Inbox] = inbox
	l := newItemLine(items, "alone")
	if says := l.makes(f.starter, items); !strings.Contains(says, "new worktree of labs") {
		t.Errorf("the popup says %q", says)
	}
	if !l.chooseRepo(f.starter, items, nil) || l.repo != "" {
		t.Errorf("a repository was asked for: %q", l.repo)
	}
	inbox.Repo = "gone"
	items[docketwrite.Inbox] = inbox
	if says := l.makes(f.starter, items); !strings.Contains(says, "no dock gone") {
		t.Errorf("the popup says %q", says)
	}
}

func TestAnEnterTypedAheadDoesNotChooseTheRepository(t *testing.T) {
	f := newItemFixture(t)
	if made := popupRun(t, f, &itemLine{placed: true}, "one\r\r"); len(made) != 0 {
		t.Errorf("made %q", made)
	}
}

func TestItemPopupOffersNotesInPlaceOfARepository(t *testing.T) {
	f := newItemFixture(t)
	in, typed, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	fmt.Fprint(typed, "one\r")
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		// Keys typed before the question shows do not answer it.
		defer close(stopped)
		defer typed.Close()
		for {
			select {
			case <-done:
				return
			case <-time.After(20 * time.Millisecond):
				fmt.Fprint(typed, "\r")
			}
		}
	}()
	var made []string
	recents := palette.LoadRecents(filepath.Join(t.TempDir(), "recents.json"))
	runItemPopup(keymenu.Open(in, io.Discard), f.starter, f.items(t), &itemLine{placed: true}, recents, func(args []string) error {
		made = args
		return nil
	})
	close(done)
	<-stopped
	if want := []string{"docket", "new", "--start", "--under=", "--notes", "--", "one"}; !slices.Equal(made, want) {
		t.Errorf("made %q, want %q", made, want)
	}
}
