package cli

import (
	"cmp"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"unicode"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/docketwrite"
	"github.com/commonfabric/bay/internal/keymenu"
	"github.com/commonfabric/bay/internal/palette"
	"github.com/commonfabric/bay/internal/picker"
	"github.com/spf13/cobra"
)

// itemPopupVerb opens the popup in which Option+c makes an item in the
// docket view.
const itemPopupVerb = "display-popup -w 80 -h 18 -E"

// itemPopupCommand is the program in that popup.
const itemPopupCommand = "bay item-popup"

func newItemPopupCmd() *cobra.Command {
	var at string
	cmd := &cobra.Command{
		Use:    "item-popup",
		Short:  "Make a docket item from one line (used by Option+c in the docket view)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			screen := keymenu.Open(os.Stdin, os.Stdout)
			defer screen.Close()
			s, err := newStarter(io.Discard)
			if err != nil {
				screen.Tell(err.Error())
				return nil
			}
			items, err := docket.LoadItems(s.stateDir)
			if err != nil {
				screen.Tell(err.Error())
				return nil
			}
			if !cmd.Flags().Changed("at") {
				at = rowItem(loadViewState(bayPaths().DocketViewRow).Row)
			}
			runItemPopup(screen, s, items, newItemLine(items, at), palette.LoadRecents(bayPaths().PaletteRecents), makeItem)
			return nil
		},
	}
	cmd.Flags().StringVar(&at, "at", "", "the item that the new one goes near (default: the one the docket view shows)")
	return cmd
}

// openItemPopup opens the popup from the list, for a place near the item.
func openItemPopup(at string) error {
	self, err := selfProgram()
	if err != nil {
		return err
	}
	_, err = realTmux(docket.PopupArgs(itemPopupVerb, shellQuote(self)+configShellArgs()+" item-popup --at "+shellQuote(at))...)
	return err
}

// rowItem is the item of a row of the docket list, from the row's key. A
// row of a bay or of a headless round has the item's name before a space.
func rowItem(key string) string {
	name, _, _ := strings.Cut(strings.TrimPrefix(key, "\x00"), " ")
	return name
}

// itemKind is what the line makes.
type itemKind int

const (
	itemStart itemKind = iota
	itemNote
	itemIdea
	itemArea
	itemKinds
)

func (k itemKind) String() string { return [...]string{"start", "note", "idea", "area"}[k] }

// itemWant is what the popup does next.
type itemWant int

const (
	wantKey itemWant = iota
	wantPlace
	wantAgent
	wantItem
	wantNothing // the person gave up
)

// itemLine is the state of the popup.
type itemLine struct {
	kind    itemKind
	text    []rune
	at      int    // the cursor's place in text
	pasting bool   // the keys are pasted text
	place   string // the item above the new one, or "" for the top of the tree
	placed  bool   // place is set; without it, the inbox or the top holds the new item
	agent   string // the agent chosen, or "" for the usual one
	repo    string // the repository chosen, or "" for the usual one
	notes   bool   // the agent works in the item's notes folder, with no repository
	note    string // what went wrong
}

// newItemLine returns an empty line. Its place is the nearest open area at
// or above the item shown, and for the desk the top of the tree.
func newItemLine(items map[string]docket.Item, shown string) *itemLine {
	if shown == docket.RootItem {
		return &itemLine{placed: true}
	}
	area := openAreaOf(items, shown)
	return &itemLine{place: area, placed: area != ""}
}

// above is the item above the new one, or "" for the top of the tree. With
// no place set, it is the one that bay docket new chooses.
func (l *itemLine) above() string {
	if l.placed || l.kind == itemArea {
		return l.place
	}
	return docketwrite.Inbox
}

// under names the place of the new item.
func (l *itemLine) under() string { return cmp.Or(l.above(), "the top of the tree") }

// press applies a key, as picker.KeyReader's ReadText gives it.
func (l *itemLine) press(key int) itemWant {
	insert := func(c rune) {
		if unicode.IsControl(c) && c != '\n' {
			return
		}
		l.text = slices.Insert(l.text, l.at, c)
		l.at++
	}
	if l.pasting {
		switch {
		case key == picker.KeyPasteEnd:
			l.pasting = false
		case key == picker.KeyEscape, key == picker.KeyCtrlC, key == picker.KeyEOF:
			return wantNothing
		case key == picker.KeyEnter:
			insert('\n')
		case key == picker.KeyTab:
			insert(' ')
		case key >= ' ':
			insert(rune(key))
		}
		return wantKey
	}
	l.note = ""
	switch key {
	case picker.KeyEscape, picker.KeyCtrlC, picker.KeyEOF:
		return wantNothing
	case picker.KeyEnter:
		if strings.TrimSpace(string(l.text)) == "" && l.kind != itemStart {
			l.note = "Say what the " + l.kind.String() + " is."
			return wantKey
		}
		return wantItem
	case picker.KeyTab:
		l.kind = (l.kind + 1) % itemKinds
	case picker.KeyShiftTab:
		return wantPlace
	case picker.KeyOption - 'o':
		if l.kind != itemStart {
			l.note = "Only start has an agent."
			return wantKey
		}
		return wantAgent
	case picker.KeyPasteStart:
		l.pasting = true
	case picker.KeyLeft:
		l.at = max(l.at-1, 0)
	case picker.KeyRight:
		l.at = min(l.at+1, len(l.text))
	case picker.KeyHome:
		l.at = 0
	case picker.KeyEnd:
		l.at = len(l.text)
	case picker.KeyBackspace:
		l.remove(l.at - 1)
	case picker.KeyDelete:
		if l.at < len(l.text) {
			l.at++
			l.remove(l.at - 1)
		}
	case picker.KeyCtrlU:
		l.remove(0)
	case picker.KeyWordDelete:
		from := l.at
		for from > 0 && l.text[from-1] == ' ' {
			from--
		}
		for from > 0 && l.text[from-1] != ' ' {
			from--
		}
		l.remove(from)
	default:
		if key >= ' ' {
			insert(rune(key))
		}
	}
	return wantKey
}

// remove takes away the text from the given place to the cursor.
func (l *itemLine) remove(from int) {
	from = max(from, 0)
	l.text = slices.Delete(l.text, from, l.at)
	l.at = from
}

// lines returns what the popup shows in a terminal of the given size, and
// the cursor's row and column. makes says what Enter makes. Of a text that
// does not fit, the rows near the cursor are shown.
func (l *itemLine) lines(makes string, width, height int) (lines []string, row, column int) {
	lines = []string{"  New item under " + l.under(), ""}
	below := []string{""}
	for _, part := range []string{makes, l.note} {
		if part != "" {
			for _, line := range keymenu.Wrap(part, width-4) {
				below = append(below, "  "+line)
			}
		}
	}
	last := "  Esc: cancel"
	if l.kind == itemStart {
		last += "                      Option-o: another agent"
	}
	below = append(below, "", "  Tab: start, note, idea, area     Shift-Tab: another place", last)

	kind := "  [" + l.kind.String() + "]: "
	rows, row, column := l.textRows(max(width-len(kind)-1, 10))
	room := max(height-len(lines)-len(below), 1)
	first := min(max(row-room+1, 0), max(len(rows)-room, 0))
	row += len(lines) - first
	for _, text := range rows[first:min(first+room, len(rows))] {
		lines = append(lines, kind+text)
		kind = strings.Repeat(" ", len(kind))
	}
	return append(lines, below...), row, column + len(kind)
}

// textRows breaks the text into rows of at most width columns, and returns
// the row and the column of the cursor among them.
func (l *itemLine) textRows(width int) (rows []string, row, column int) {
	text, used := "", 0
	for k := 0; k <= len(l.text); k++ {
		// The cursor takes a column after the last character.
		shown, size := "", 1
		if k < len(l.text) {
			shown = strings.ReplaceAll(string(l.text[k]), "\n", "⏎")
			size = docket.TextWidth(shown)
		}
		if used+size > width {
			rows, text, used = append(rows, text), "", 0
		}
		if k == l.at {
			row, column = len(rows), used
		}
		text, used = text+shown, used+size
	}
	return append(rows, text), row, column
}

// makes says what Enter makes, in the state of the line.
func (l *itemLine) makes(s starter, items map[string]docket.Item) string {
	switch l.kind {
	case itemNote:
		return "Enter makes an item that waits. No agent starts."
	case itemIdea:
		return "Enter makes an idea, which is reviewed on its area's page."
	case itemArea:
		return "Enter makes an area, which holds other items and is never finished."
	}
	agent, err := s.agentFor(l.above(), l.agent)
	if err != nil {
		return err.Error()
	}
	repo, err := s.repoUnder(items, l.above())
	if named, area := docket.UsualRepo(items, l.above()); err != nil && named != "" {
		return fmt.Sprintf("Enter first asks for a repository, or for notes only: bay has no dock %s with a checkout, which the area %s names.", named, area)
	} else if err != nil {
		return "Enter first asks for a repository, or for notes only: none is known for this place."
	}
	return fmt.Sprintf("Enter starts %s in a new worktree of %s. With no text, the item is untitled and the agent gets no instruction.",
		cmp.Or(agent, s.eng.DefaultAgent(repo), "an agent"), repo)
}

// args are bay's arguments that make the item.
func (l *itemLine) args() []string {
	args := []string{"docket", "new"}
	if flag := map[itemKind]string{itemStart: "--start", itemIdea: "--idea", itemArea: "--ongoing"}[l.kind]; flag != "" {
		args = append(args, flag)
	}
	if l.placed {
		args = append(args, "--under="+l.place)
	}
	if l.kind == itemStart && l.repo != "" {
		args = append(args, "--repo="+l.repo)
	}
	if l.kind == itemStart && l.notes {
		args = append(args, "--notes")
	}
	if l.kind == itemStart && l.agent != "" {
		args = append(args, "--agent="+l.agent)
	}
	return append(args, "--", string(l.text))
}

// runItemPopup shows the line until an item is made or the person gives up.
// makeItem runs bay with the arguments that make the item.
func runItemPopup(screen *keymenu.Screen, s starter, items map[string]docket.Item, l *itemLine, recents *palette.Recents, makeItem func([]string) error) {
	type choice struct {
		kind  itemKind
		place string
		agent string
	}
	makes, of := "", choice{kind: -1}
	for {
		if now := (choice{l.kind, l.above(), l.agent}); now != of {
			makes, of = l.makes(s, items), now
		}
		key := screen.Edit(func() ([]string, int, int) {
			width, height := screen.Size()
			return l.lines(makes, width, height)
		})
		switch l.press(key) {
		case wantNothing:
			return
		case wantPlace:
			l.choosePlace(items, screen.Lend())
		case wantAgent:
			dock, _ := s.repoUnder(items, l.above())
			usual, _ := s.agentFor(l.above(), "")
			if agent := chooseItemAgent(screen, s, cmp.Or(usual, s.eng.DefaultAgent(dock)), recents); agent != "" {
				l.agent = agent
			}
		case wantItem:
			if l.kind == itemStart && !l.chooseRepo(s, items, screen) {
				continue
			}
			screen.Show([]string{"", "  Making the item…"})
			err := makeItem(l.args())
			if err == nil {
				if l.kind == itemStart && l.agent != "" {
					recents.RecordAgentType(l.agent)
					_ = recents.Save()
				}
				return
			}
			screen.Tell(err.Error())
			if strings.Contains(err.Error(), itemWasMade) {
				return
			}
		}
	}
}

// makeItem runs bay with the arguments. The popup's pane is none of tmux's
// own, so the command must not take it for the pane it runs in.
func makeItem(args []string) error {
	self, err := selfProgram()
	if err != nil {
		return err
	}
	cmd := exec.Command(self, append(configArgs(), args...)...)
	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "TMUX_PANE=") })
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s", cmp.Or(failureIn(string(out)), err.Error()))
	}
	return nil
}

// chooseRepo settles the repository of a session. When none is known for the
// place, the person chooses one of bay's, or the item's notes folder. It
// reports false when the person gives up.
func (l *itemLine) chooseRepo(s starter, items map[string]docket.Item, screen *keymenu.Screen) bool {
	l.repo, l.notes = "", false
	if _, err := s.repoUnder(items, l.above()); err == nil {
		return true
	}
	m, err := s.eng.LoadManifest()
	if err != nil {
		l.note = err.Error()
		return false
	}
	docks := docket.StartFactsFrom(m, nil).Docks
	if len(docks) == 0 {
		l.note = "Bay has no repository. Make one known with bay dock new."
		return false
	}
	rows := []picker.Item{{Display: "notes, no repository", Value: len(docks)}}
	for k, name := range docks {
		rows = append(rows, picker.Item{Display: name, Value: k})
	}
	// The answer is to a question that the person has seen.
	keys := screen.Lend()
	keys.Drop()
	k, err := (&picker.Builtin{}).Pick(rows, picker.Options{Prompt: "repository> ", Keys: keys})
	if err != nil || k < 0 || k > len(docks) {
		return false
	}
	if l.notes = k == len(docks); l.notes {
		return true
	}
	l.repo = docks[k]
	return true
}

// choosePlace lets the person search the open items for the new one's place.
func (l *itemLine) choosePlace(items map[string]docket.Item, keys *picker.KeyReader) {
	names, rows := placeRows(items)
	k, err := (&picker.Builtin{}).Pick(rows, picker.Options{Prompt: "under> ", Selected: max(slices.Index(names, l.above()), 0), Keys: keys})
	if err == nil && k >= 0 && k < len(names) {
		l.place, l.placed = names[k], true
	}
}

// placeRows lists the places for a new item: the top of the tree, then the
// open areas, and then the other open items.
func placeRows(items map[string]docket.Item) (names []string, rows []picker.Item) {
	for name, it := range items {
		if it.Status == "open" && name != docket.RootItem {
			names = append(names, name)
		}
	}
	slices.SortFunc(names, func(a, b string) int {
		if x, y := items[a].Kind == "area", items[b].Kind == "area"; x != y {
			if x {
				return -1
			}
			return 1
		}
		return strings.Compare(a, b)
	})
	names = append([]string{""}, names...)
	for k, name := range names {
		text := "(the top of the tree)"
		if name != "" {
			text = name + "  " + items[name].Title
		}
		rows = append(rows, picker.Item{Display: text, Value: k})
	}
	return names, rows
}

// chooseItemAgent shows the agents and their letters, and returns the one
// chosen, or "".
func chooseItemAgent(screen *keymenu.Screen, s starter, usual string, recents *palette.Recents) string {
	p := agentPopupOf(s.eng.Config, usual, nil)
	p.where = inNewItem
	for !p.done {
		screen.Show(p.menu().Lines(screen.Size()))
		p.press(screen.Key())
	}
	if p.others {
		agent, _ := paletteAgentPick(&paletteEnv{Engine: s.eng, Recents: recents, In: os.Stdin, Out: os.Stdout, Keys: screen.Lend()})
		return agent
	}
	return p.agent
}
