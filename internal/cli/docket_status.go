package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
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
	var lookedAt string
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
			var looked time.Time
			if lookedAt != "" {
				var err error
				if looked, err = time.Parse(time.RFC3339Nano, lookedAt); err != nil {
					return fmt.Errorf("--looked-at: %w", err)
				}
			}
			return runStatus(args[0], closing, looked)
		},
	}
	cmd.Flags().BoolVar(&closing, "closing", false, "show what closing the item would ignore: its open questions and trials in full")
	cmd.Flags().StringVar(&lookedAt, "looked-at", "", "name what changed since this time, instead of since the last look")
	_ = cmd.Flags().MarkHidden("looked-at")
	return cmd
}

// foundFor is how long a page shows what was found in the bays before it
// looks again.
const foundFor = 2 * time.Minute

// bayFindings is what was found in each bay that was looked in, by dock/bay.
type bayFindings map[string]*manifest.CloseBlock

// bayLooks looks in the bays of the item a page is for, off the page's key
// loop, and keeps what was found. A look asks git and GitHub, and takes
// seconds. The loop receives from done what a look found, and gives it to
// finish.
type bayLooks struct {
	// begin prepares a look on the loop, and returns the slow part of it.
	begin func(refs []string) func() bayFindings
	done  chan bayFindings
	busy  bool
	refs  []string // the bays looked in last
	at    time.Time
	found bayFindings
}

func newBayLooks(begin func(refs []string) func() bayFindings) *bayLooks {
	return &bayLooks{begin: begin, done: make(chan bayFindings, 1)}
}

// get returns at once what was last found, and which of the bays are being
// looked in for the first time. It begins a look when the bays are others
// than those looked in last, or that look is older than foundFor.
func (b *bayLooks) get(refs []string) (found bayFindings, looking map[string]bool) {
	if len(refs) == 0 {
		return nil, nil
	}
	if !b.busy && (!slices.Equal(refs, b.refs) || time.Since(b.at) >= foundFor) {
		b.busy, b.refs = true, refs
		look := b.begin(refs)
		go func() { b.done <- look() }()
	}
	looking = map[string]bool{}
	for _, ref := range refs {
		if _, ok := b.found[ref]; !ok {
			looking[ref] = true
		}
	}
	return b.found, looking
}

// finish keeps what a look found.
func (b *bayLooks) finish(found bayFindings) {
	b.busy, b.at, b.found = false, time.Now(), found
}

// wait waits for the look that is under way, if any.
func (b *bayLooks) wait() {
	if b.busy {
		b.finish(<-b.done)
	}
}

// lookInBays prepares a look in each of the bays. Making the engine can
// print a warning, so it is done before the look and not during it.
func lookInBays(refs []string) func() bayFindings {
	eng, err := newEngine()
	return func() bayFindings {
		found := bayFindings{}
		for _, ref := range refs {
			if err != nil {
				found[ref] = &manifest.CloseBlock{Kind: manifest.BlockError, Detail: err.Error()}
				continue
			}
			found[ref] = lookInBay(eng, ref)
		}
		return found
	}
}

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

// baysToLookIn lists the bays of an item that its page says the content of.
func baysToLookIn(item docket.Item, missing, open map[string]bool, blocks map[string]*manifest.CloseBlock) []string {
	var refs []string
	for _, ref := range item.BayRefs() {
		// Of an open item, only a bay that could not be closed is looked in.
		if !missing[ref] && (item.Status == "closed" || (blocks[ref] != nil && !open[ref])) {
			refs = append(refs, ref)
		}
	}
	return refs
}

// statusPage builds the status page of the named item from docket's
// files, bay's state file, tmux and what looks has found in the item's bays.
// It does not wait for a look in the bays. looked is when the person last
// looked at each item.
func statusPage(stateDir, name string, width int, closing bool, looks *bayLooks, looked docket.Looks) (docket.Page, error) {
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
	// A page of an item never looked at names what changes while it is open.
	if key := docket.LookKey(items[name]); looked != nil && looked[key].IsZero() {
		looked[key] = time.Now()
	}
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
	var found bayFindings
	var looking map[string]bool
	if !closing {
		found, looking = looks.get(baysToLookIn(items[name], missing, open, windows.blocks))
	}
	src := docket.PageSource{
		Problems:  problems,
		Ages:      savedAges(stateDir, items),
		Start:     startFacts.load(),
		Looks:     looked,
		StateDir:  stateDir,
		Items:     items,
		RootOrder: order,
		Facts:     docket.Facts{States: windows.states, Waiting: waiting, Busy: busy.bays, Missing: missing, Blocks: windows.blocks, Windows: open, Panes: windows.paneFacts(marks, busy.panes, time.Now())},
		Now:       time.Now(),
		Found:     found,
		Looking:   looking,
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

// runStatus shows the page of the named item. It names what changed since
// lookedAt, or since the last look that is saved when lookedAt is zero.
func runStatus(name string, closing bool, lookedAt time.Time) error {
	stateDir, err := docket.StateDir()
	if err != nil {
		return err
	}
	looks := newBayLooks(lookInBays)
	// The looks are read once, so that the page names what changed before
	// this look for as long as it is open.
	looked := loadLooks(stateDir)
	if !lookedAt.IsZero() {
		if items, err := docket.LoadItems(stateDir); err == nil {
			looked[docket.LookKey(items[docket.Renamed(name, docket.Renames(items))])] = lookedAt
		}
	}
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) || !term.IsTerminal(int(os.Stdout.Fd())) {
		page, err := statusPage(stateDir, name, 100, closing, looks, looked)
		if err == nil && looks.busy {
			// A printed page is not drawn again, so it waits for the look.
			looks.wait()
			page, err = statusPage(stateDir, name, 100, closing, looks, looked)
		}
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
	last := ""
	build := func() {
		width, _ := size()
		busy := looks.busy
		page, err := statusPage(stateDir, name, width, closing, looks, looked)
		if err != nil {
			page = docket.Page{Lines: plainLines(err.Error(), width)}
		}
		if looks.busy && !busy {
			// Beginning a look can print a warning over the page.
			last = ""
		}
		view.SetPage(page)
		for _, text := range takeUnseen(time.Now()) {
			view.HoldNotice(text, true)
		}
	}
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
		case found := <-looks.done:
			looks.finish(found)
			build()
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
