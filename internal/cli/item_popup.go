package cli

import (
	"cmp"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"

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
			runItemPopup(screen, s, items, newItemLine(items, at))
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
	args := append(strings.Fields(itemPopupVerb), shellQuote(self)+configShellArgs()+" item-popup --at "+shellQuote(at))
	_, err = realTmux(args...)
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

// under names the place of the new item.
func (l *itemLine) under() string {
	if l.placed || l.kind == itemArea {
		return cmp.Or(l.place, "the top of the tree")
	}
	return docketwrite.Inbox
}

// press applies a key, as picker.KeyReader's ReadText gives it.
func (l *itemLine) press(key int) itemWant {
	insert := func(c rune) {
		l.text = slices.Insert(l.text, l.at, c)
		l.at++
	}
	if l.pasting {
		switch {
		case key == picker.KeyPasteEnd:
			l.pasting = false
		case key == picker.KeyEOF:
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

// lines returns what the popup shows, and the cursor's row and column.
// makes says what Enter makes.
func (l *itemLine) lines(makes string, width int) (lines []string, row, column int) {
	lines = []string{"  New item under " + l.under(), ""}
	kind := "  [" + l.kind.String() + "]: "
	room := max(width-len(kind)-1, 10)
	row, column = len(lines)+l.at/room, len(kind)+l.at%room
	text := []rune(strings.ReplaceAll(string(l.text), "\n", "⏎"))
	for first := true; first || len(text) > 0; first = false {
		n := min(room, len(text))
		lines = append(lines, kind+string(text[:n]))
		text, kind = text[n:], strings.Repeat(" ", len(kind))
	}
	for len(lines) <= row {
		lines = append(lines, "")
	}
	lines = append(lines, "")
	for _, part := range []string{makes, l.note} {
		if part != "" {
			lines = append(lines, "  "+strings.Join(keymenu.Wrap(part, width-4), "\r\n  "))
		}
	}
	last := "  Esc: cancel"
	if l.kind == itemStart {
		last += "                      Option-o: another agent"
	}
	return append(lines, "", "  Tab: start, note, idea, area     Shift-Tab: another place", last), row, column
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
	agent, err := s.agentFor(l.place, l.agent)
	if err != nil {
		return err.Error()
	}
	repo, err := s.repoUnder(items, l.place)
	if named, area := docket.UsualRepo(items, l.place); err != nil && named != "" {
		return fmt.Sprintf("Enter asks for the repository first: bay has no dock %s with a checkout, which the area %s names.", named, area)
	} else if err != nil {
		return "Enter asks for the repository first: none is known for this place."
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
	if l.kind == itemStart && l.agent != "" {
		args = append(args, "--agent="+l.agent)
	}
	return append(args, "--", string(l.text))
}

func runItemPopup(screen *keymenu.Screen, s starter, items map[string]docket.Item, l *itemLine) {
	recents := palette.LoadRecents(bayPaths().PaletteRecents)
	type choice struct {
		kind  itemKind
		place string
		agent string
	}
	makes, of := "", choice{kind: -1}
	for {
		if now := (choice{l.kind, l.place, l.agent}); now != of {
			makes, of = l.makes(s, items), now
		}
		width, _ := screen.Size()
		lines, row, column := l.lines(makes, width)
		switch l.press(screen.Edit(lines, row, column)) {
		case wantNothing:
			return
		case wantPlace:
			l.choosePlace(items, screen.Lend())
		case wantAgent:
			dock, _ := s.repoUnder(items, l.place)
			usual, _ := s.agentFor(l.place, "")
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
// place, the person chooses one of bay's. It reports false when the person
// gives up.
func (l *itemLine) chooseRepo(s starter, items map[string]docket.Item, screen *keymenu.Screen) bool {
	l.repo = ""
	if _, err := s.repoUnder(items, l.place); err == nil {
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
	var rows []picker.Item
	for k, name := range docks {
		rows = append(rows, picker.Item{Display: name, Value: k})
	}
	k, err := (&picker.Builtin{}).Pick(rows, picker.Options{Prompt: "repository> ", Keys: screen.Lend()})
	if err != nil || k < 0 || k >= len(docks) {
		return false
	}
	l.repo = docks[k]
	return true
}

// choosePlace lets the person search the open items for the new one's place.
func (l *itemLine) choosePlace(items map[string]docket.Item, keys *picker.KeyReader) {
	names, rows := placeRows(items)
	k, err := (&picker.Builtin{}).Pick(rows, picker.Options{Prompt: "under> ", Selected: max(slices.Index(names, l.place), 0), Keys: keys})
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
