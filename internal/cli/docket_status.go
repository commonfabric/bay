package cli

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

func newDocketStatusCmd() *cobra.Command {
	return &cobra.Command{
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
o shows the item's whole record. Without a terminal the page is printed.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runStatus(args[0])
		},
	}
}

// statusPage builds the status page of the named item from docket's
// files, bay's state file and tmux.
func statusPage(stateDir, name string, width int) (docket.Page, error) {
	items, err := docket.LoadItemsWithBays(stateDir, bayPaths().ManifestFile)
	if err != nil {
		return docket.Page{}, err
	}
	order, _ := docket.LoadRootOrder(stateDir)
	var windows bayWindows
	waiting := waitingBays(windows.load())
	return docket.StatusPage(docket.PageSource{
		StateDir:  stateDir,
		Items:     items,
		RootOrder: order,
		Facts:     docket.Facts{States: windows.states, Waiting: waiting, Missing: missingBays(items)},
		Now:       time.Now(),
	}, docket.Renamed(name, docket.Renames(items)), width)
}

// plainLines turns the output of a command into lines for a page.
func plainLines(text string, width int) []docket.Line {
	var lines []docket.Line
	for _, l := range docket.Wrap(text, width) {
		lines = append(lines, docket.Line{Spans: []docket.Span{{Text: " " + l}}})
	}
	return lines
}

func runStatus(name string) error {
	stateDir, err := docket.StateDir()
	if err != nil {
		return err
	}
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) || !term.IsTerminal(int(os.Stdout.Fd())) {
		page, err := statusPage(stateDir, name, 100)
		if err != nil {
			return err
		}
		for _, line := range page.Lines {
			fmt.Println(strings.TrimRight(line.String(), " "))
		}
		return nil
	}
	old, err := term.MakeRaw(fd)
	if err != nil {
		return err
	}
	defer term.Restore(fd, old)
	fmt.Print("\x1b[?1049h\x1b[?25l\x1b[?1000h\x1b[?1006h")
	defer fmt.Print("\x1b[?1006l\x1b[?1000l\x1b[?25h\x1b[?1049l")

	view := docket.NewPageView(name)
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
		page, err := statusPage(stateDir, name, width)
		if err != nil {
			page = docket.Page{Lines: plainLines(err.Error(), width)}
		}
		view.SetPage(page)
	}
	last := ""
	draw := func() {
		width, height := size()
		lines, cursor := view.Render(width, height)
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
					if span.Style == "key" {
						b.WriteString(barKey + span.Text + barText)
					} else {
						b.WriteString(span.Text)
					}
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
		if out := b.String(); out != last {
			last = out
			fmt.Print(out)
		}
	}
	// toList sends keys to the view's list. Outside the view there is no
	// list, and the keys that need one say so.
	toList := func(keys ...[]string) bool {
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

	keys := make(chan string, 64)
	go readKeys(keys)
	resized := make(chan os.Signal, 1)
	signal.Notify(resized, syscall.SIGWINCH)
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
			switch view.Key(key) {
			case docket.PageRun:
				args := view.Request().Args
				if out, err := exec.Command("docket", args...).CombinedOutput(); err != nil {
					view.SetNotice("docket " + args[0] + ": " + strings.TrimSpace(string(out)))
				}
				build()
			case docket.PageGo:
				item := view.Request().Item
				if !toList([]string{"F12", "@"}, []string{"-l", item}, []string{"Enter"}) {
					view.SetNotice("this page is not in the docket view; " + item + " is the item to go to")
				}
			case docket.PageWindow:
				if !toList([]string{"F8"}) {
					view.SetNotice("this page is not in the docket view; there is no window to show")
				}
			case docket.PageRecord:
				width, _ := size()
				out, _ := exec.Command("docket", "show", name).CombinedOutput()
				view.ShowRecord(plainLines(string(out), width-2))
			}
		case <-resized:
			build()
		case <-tick.C:
			build()
		}
		draw()
	}
}
