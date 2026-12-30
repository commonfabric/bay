package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/commonfabric/bay/internal/activity"
	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

func newDocketStatusCmd() *cobra.Command {
	var closing bool
	cmd := &cobra.Command{
		Use:   "status <item>",
		Short: "Show the status page of a docket item or area",
		Long: `Show the status page of a docket item or area: its mark beside its state
in words, the picture (the State section of its record), what needs you,
what is in progress, what is left, and what finished recently. An area's
page gathers the same from the open items beneath it. The page of the root
item, _root, is the page for the whole tree and begins with the alerts.

The docket view shows this page on its right side. In a terminal the page
stays open and follows docket's changes. j and k choose an entry under
"Needs you"; d dismisses a decision made without you, r reverses it, y
accepts a trial, r on a trial says what to change, and c clears an alert.
On an area's page, under Review, p promotes an idea or paused item, l
keeps it, x drops it, and y does what is recommended.
A click chooses the entry under the mouse. o shows the item's whole record. Without a terminal the page is printed.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runStatus(args[0], closing)
		},
	}
	cmd.Flags().BoolVar(&closing, "closing", false, "show what closing the item would ignore: its open questions and trials in full")
	return cmd
}

// foundBays keeps what was last found in the bays of a half-closed item,
// so that a page that is built again every two seconds does not run git
// each time.
var foundBays struct {
	at    time.Time
	item  string
	found map[string]*manifest.CloseBlock
}

const foundFor = 2 * time.Minute

// lookInBay says what closing a bay now would lose. It reads the content
// of nothing.
func lookInBay(eng *engine.Engine, ref string) *manifest.CloseBlock {
	dockName, id, _ := strings.Cut(ref, "/")
	m, err := eng.LoadManifest()
	if err != nil {
		return &manifest.CloseBlock{Kind: manifest.BlockError, Detail: err.Error()}
	}
	dock := m.FindDock(dockName)
	if dock == nil || dock.FindBayByID(id) == nil {
		return &manifest.CloseBlock{Kind: manifest.BlockError, Detail: "bay " + ref + " is not found"}
	}
	return eng.InspectClose(dock, dock.FindBayByID(id))
}

func findInBays(item docket.Item, missing, open map[string]bool, blocks map[string]*manifest.CloseBlock) map[string]*manifest.CloseBlock {
	var refs []string
	for _, ref := range item.BayRefs() {
		// Of an open item, only a bay that could not be closed is looked in.
		if !missing[ref] && (item.Status == "closed" || (blocks[ref] != nil && !open[ref])) {
			refs = append(refs, ref)
		}
	}
	if len(refs) == 0 {
		return nil
	}
	if foundBays.item == item.Name && time.Since(foundBays.at) < foundFor {
		return foundBays.found
	}
	eng, err := newEngine()
	if err != nil {
		return nil
	}
	found := map[string]*manifest.CloseBlock{}
	for _, ref := range refs {
		found[ref] = lookInBay(eng, ref)
	}
	foundBays.at, foundBays.item, foundBays.found = time.Now(), item.Name, found
	return found
}

// statusPage builds the status page of the named item from docket's
// files, bay's state file and tmux.
func statusPage(stateDir, name string, width int, closing bool) (docket.Page, error) {
	items, err := docket.LoadItemsWithBays(stateDir, bayPaths().ManifestFile)
	if err != nil {
		return docket.Page{}, err
	}
	order, _ := docket.LoadRootOrder(stateDir)
	var windows bayWindows
	marks := readTmuxMarks()
	waiting := windows.waiting(marks)
	busy := readBusy(windows.load())
	name = docket.Renamed(name, docket.Renames(items))
	// The page for the whole tree lists what docket doctor finds.
	var problems []docket.DoctorFinding
	if name == docket.RootItem {
		problems = doctorCache.findings(stateDir)
	}
	missing := missingBays(items)
	open := map[string]bool{}
	for ref, ids := range windows.windows {
		open[ref] = len(ids) > 0
	}
	src := docket.PageSource{
		Problems:  problems,
		Ages:      savedAges(stateDir, items),
		Start:     startFacts.load(),
		StateDir:  stateDir,
		Items:     items,
		RootOrder: order,
		Facts:     docket.Facts{States: windows.states, Waiting: waiting, Busy: busy.bays, Missing: missing, Blocks: windows.blocks, Windows: open, Panes: windows.paneFacts(marks, busy.panes, time.Now())},
		Now:       time.Now(),
		Found:     findInBays(items[name], missing, open, windows.blocks),
	}
	if closing {
		return docket.ClosingPage(src, name, width)
	}
	src.Session = pageSessionLines(stateDir, items, name)
	return docket.StatusPage(src, name, width)
}

// savedAges works out the ages from the list's last scan.
func savedAges(stateDir string, items map[string]docket.Item) map[string]docket.Age {
	saved := activity.Load(bayPaths().DocketActivity)
	if !saved.Scanned() {
		return nil
	}
	return docket.Ages(items, saved.Bays, docket.LoadEvents(stateDir), time.Now())
}

// doctorCheck keeps what docket doctor last found, and runs it again only
// when docket has changed its files since.
type doctorCheck struct {
	stamp time.Time
	done  bool
	found []docket.DoctorFinding
}

var doctorCache doctorCheck

func (c *doctorCheck) findings(stateDir string) []docket.DoctorFinding {
	// docket rewrites this file whenever it changes an item.
	var stamp time.Time
	if info, err := os.Stat(filepath.Join(stateDir, "changed")); err == nil {
		stamp = info.ModTime()
	}
	if !c.done || !stamp.Equal(c.stamp) {
		c.stamp, c.done, c.found = stamp, true, doctorFindings()
	}
	return c.found
}

// doctorFindings runs docket doctor on docket's files and returns what it
// finds. A check that cannot be run or read finds nothing.
func doctorFindings() []docket.DoctorFinding {
	ctx, cancel := context.WithTimeout(context.Background(), docketTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, docket.DoctorCommand[0], docket.DoctorCommand[1:]...).Output()
	if err != nil {
		return nil
	}
	findings, err := docket.DoctorFindings(out)
	if err != nil {
		return nil
	}
	return findings
}

// plainLines turns the output of a command into lines for a page.
func plainLines(text string, width int) []docket.Line {
	var lines []docket.Line
	for _, l := range docket.Wrap(text, width) {
		lines = append(lines, docket.Line{Spans: []docket.Span{{Text: " " + l}}})
	}
	return lines
}

// runDocket runs docket, waiting at most docketTimeout, and returns what
// it printed. When it fails and
// printed nothing, as when docket is not installed or does not finish in
// time, the text says why.
func runDocket(args ...string) (string, error) {
	out, err := groupCommand(docketTimeout, "docket", args...).CombinedOutput()
	text := strings.TrimSpace(string(out))
	switch {
	case unfinished(err):
		text = strings.TrimSpace(text + " did not finish in " + docketTimeout.String())
	case err != nil && text == "":
		text = err.Error()
	}
	return text, err
}

// pageTells tells sessions one at a time, in the order asked, off the
// page's key loop. The loop receives from done what came of one, and gives
// it to finish.
type pageTells struct {
	done    chan tellResult
	busy    bool
	waiting []func() tellResult
}

func newPageTells() *pageTells { return &pageTells{done: make(chan tellResult, 1)} }

// add runs tell after those added before it.
func (p *pageTells) add(tell func() tellResult) {
	if p.busy {
		p.waiting = append(p.waiting, tell)
		return
	}
	p.busy = true
	go func() { p.done <- tell() }()
}

// finish begins the next tell, once one is done.
func (p *pageTells) finish() {
	p.busy = false
	if len(p.waiting) > 0 {
		next := p.waiting[0]
		p.waiting = p.waiting[1:]
		p.add(next)
	}
}

// drain waits until every tell is done, and gives say what came of each.
func (p *pageTells) drain(say func(r tellResult)) {
	for p.busy {
		say(<-p.done)
		p.finish()
	}
}

func runStatus(name string, closing bool) error {
	stateDir, err := docket.StateDir()
	if err != nil {
		return err
	}
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) || !term.IsTerminal(int(os.Stdout.Fd())) {
		page, err := statusPage(stateDir, name, 100, closing)
		if err != nil {
			return err
		}
		for _, line := range page.Lines {
			fmt.Println(strings.TrimRight(line.String(), " "))
		}
		return nil
	}
	// A page that is closed, or that the docket view replaces with another,
	// finishes telling the sessions of the answers it recorded. It prints
	// what came of it below the restored screen. What the person has to see
	// and a terminal that is gone cannot show is kept for the next page.
	tells := newPageTells()
	view := docket.NewPageView(name)
	say := func(text string, needed bool) {
		if _, err := fmt.Println(text); err != nil && needed {
			_ = saveUnseen(text, time.Now())
		}
	}
	defer tells.drain(func(r tellResult) { say(r.Note, !r.OK) })
	defer func() {
		for _, text := range view.Unshown() {
			say(text, true)
		}
	}()
	ended := make(chan os.Signal, 1)
	signal.Notify(ended, syscall.SIGHUP, syscall.SIGTERM)
	old, err := term.MakeRaw(fd)
	if err != nil {
		return err
	}
	defer term.Restore(fd, old)
	fmt.Print("\x1b[?1049h\x1b[?25l\x1b[?1000h\x1b[?1006h")
	defer fmt.Print("\x1b[?1006l\x1b[?1000l\x1b[?25h\x1b[?1049l")

	// In the docket view the page's bar shows its keys only while the
	// keyboard is on the right side, so the page asks for reports of the
	// pane gaining and losing the keyboard.
	if dv, err := newDocketView(); err == nil && inDocketView() {
		view.SetFocused(dv.HasKeyboard(true))
		fmt.Print("\x1b[?1004h")
		defer fmt.Print("\x1b[?1004l")
	}
	size := func() (width, height int) {
		width, height, err := term.GetSize(fd)
		if err != nil {
			return 100, 40
		}
		return width, height
	}
	// A page that cannot be built is shown as its error, and built again
	// at the next change.
	build := func() {
		width, _ := size()
		page, err := statusPage(stateDir, name, width, closing)
		if err != nil {
			page = docket.Page{Lines: plainLines(err.Error(), width)}
		}
		view.SetPage(page)
		for _, text := range takeUnseen(time.Now()) {
			view.HoldNotice(text, true)
		}
	}
	last := ""
	draw := func() {
		width, height := size()
		lines, cursor := view.Render(width, height)
		if out := pageScreen(lines, cursor, width); out != last {
			last = out
			fmt.Print(out)
		}
	}
	// toListPane moves the keyboard to the view's list.
	toListPane := func() bool {
		dv, err := newDocketView()
		if err != nil {
			return false
		}
		_, err = realTmux("select-pane", "-t", dv.ListTarget())
		return err == nil
	}

	keys := make(chan string, 64)
	go readKeys(keys)
	resized := make(chan os.Signal, 1)
	signal.Notify(resized, syscall.SIGWINCH)
	viewRunning = newLiveRunning()
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	build()
	draw()
	for {
		select {
		case key, ok := <-keys:
			if !ok || key == "ctrl-c" {
				return nil
			}
			if key == "focus-in" || key == "focus-out" {
				view.SetFocused(key == "focus-in")
				draw()
				continue
			}
			switch view.Key(key) {
			case docket.PageRun:
				req := view.Request()
				out, err := runDocket(req.Args...)
				if err != nil {
					view.SetNotice("docket " + req.Args[0] + ": " + out)
				} else if req.Tell {
					tells.add(func() tellResult {
						return tellEntry(req.Entry, req.Args, runDocket, func(ref, line string) tellResult {
							return tellSession(ref, line, findSessionPane, tellTmux)
						})
					})
					view.SetTelling(tells.busy)
				} else if req.Done != "" {
					view.SetNotice(req.Done)
				}
				build()
				// The entry acted on may have left the page, and the keys
				// typed while docket ran and the page was built were meant
				// for the page that was drawn.
				if focus, quit := discardTyped(keys); quit {
					return nil
				} else if focus != "" {
					view.SetFocused(focus == "focus-in")
				}
			case docket.PageGo:
				item := view.Request().Item
				if !toList([]string{"F12", "@"}, []string{"-l", item}, []string{"Enter"}) {
					view.SetNotice("this page is not in the docket view; " + item + " is the item to go to")
				}
			case docket.PageItem:
				item := view.Request().Item
				if !toList([]string{"F12", "#"}, []string{"-l", item}, []string{"Enter"}) {
					view.SetNotice("this page is not in the docket view; 'bay docket status " + item + "' shows its page")
				}
			case docket.PageBack:
				if !toList([]string{"F12", "'"}, []string{"'"}) {
					view.SetNotice("this page is not in the docket view; there is no row to go back to")
				}
			case docket.PageClose:
				item := view.Request().Item
				// The list asks how to close the item, so the keyboard
				// moves there.
				if !toList([]string{"F12", "%"}, []string{"-l", item}, []string{"Enter"}) || !toListPane() {
					view.SetNotice("this page is not in the docket view; close " + item + " from the list with x")
				}
			case docket.PageTree:
				if !toList([]string{"F12", "!"}) {
					view.SetNotice("this page is not in the docket view; 'bay docket status _root' shows the whole tree")
				}
			case docket.PageWindow:
				if !toList([]string{"F8"}) {
					view.SetNotice("this page is not in the docket view; there is no window to show")
				}
			case docket.PageRecord:
				width, _ := size()
				out, _ := runDocket("show", name)
				view.ShowRecord(plainLines(out, width-2))
			}
		case said := <-tells.done:
			tells.finish()
			view.HoldNotice(said.Note, !said.OK)
			view.SetTelling(tells.busy)
		case <-ended:
			return nil
		case <-resized:
			build()
		case <-tick.C:
			build()
		}
		draw()
	}
}

// pageScreen returns the terminal codes that draw the lines of a page, at
// most width columns each, with the line at cursor in reverse.
func pageScreen(lines []docket.Line, cursor, width int) string {
	var b strings.Builder
	b.WriteString("\x1b[H")
	for k, line := range lines {
		text := line.String()
		pad := strings.Repeat(" ", max(0, width-docket.TextWidth(text)))
		switch {
		case k == cursor:
			b.WriteString("\x1b[7m" + text + pad + "\x1b[0m")
		case line.Bar:
			b.WriteString(barStyle)
			for _, span := range line.Spans {
				b.WriteString(barSpan(span))
			}
			b.WriteString(pad + "\x1b[0m")
		default:
			b.WriteString(styled(line))
		}
		b.WriteString("\x1b[K")
		if k < len(lines)-1 {
			b.WriteString("\r\n")
		}
	}
	return b.String()
}

// toList sends keys to the docket view's list, and reports whether it
// could. Outside the view there is no list.
func toList(keys ...[]string) bool {
	dv, err := newDocketView()
	if err != nil {
		return false
	}
	for _, k := range keys {
		if _, err := realTmux(append([]string{"send-keys", "-t", dv.ListTarget()}, k...)...); err != nil {
			return false
		}
	}
	return true
}

// inDocketView reports whether this program's pane is one the docket
// view's right side shows.
func inDocketView() bool {
	pane := os.Getenv("TMUX_PANE")
	if pane == "" {
		return false
	}
	out, err := realTmux("display-message", "-p", "-t", pane, "#{session_name}")
	return err == nil && strings.TrimSpace(out) == docket.ItemSession
}

// discardTyped empties keys of what was typed while a command ran, so that
// no key acts on a page that was not drawn when it was typed. It returns
// the last change of focus among them, "focus-in" or "focus-out", or "",
// and whether one of them ends the page.
func discardTyped(keys <-chan string) (focus string, quit bool) {
	for {
		select {
		case key, ok := <-keys:
			switch {
			case !ok || key == "ctrl-c":
				return focus, true
			case key == "focus-in" || key == "focus-out":
				focus = key
			}
		default:
			return focus, false
		}
	}
}
