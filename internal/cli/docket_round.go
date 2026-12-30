package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/detach"
	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/headless"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

func newRoundOpenCmd() *cobra.Command {
	return newReviewCommand("open <number>", "Open a finished Codex round's conversation in a new pane of its bay", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		id, err := roundID(args[0])
		if err != nil {
			return err
		}
		eng, err := newEngine()
		if err != nil {
			return err
		}
		m, err := eng.LoadManifest()
		if err != nil {
			return err
		}
		r, err := reviewStore().Show(id)
		if err != nil {
			return err
		}
		bay, _, err := m.ResolveBay(r.Dock + ":" + r.BayID)
		if err != nil {
			return fmt.Errorf("the bay of round %s: %w", id, err)
		}
		// A pane that was just closed may still be in the record.
		eng.SyncAll()
		var pane string
		var opened bool
		if err := reviewStore().Open(id, bay.ID, config.ExpandPath(bay.Path), func(r headless.Record) (err error) {
			pane, opened, err = eng.OpenRound(r)
			return err
		}); err != nil {
			return err
		}
		said := "is open in the pane"
		if !opened {
			said = "was already open in the pane"
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s %s %s of %s/%s\n", id, said, pane, r.Dock, r.BayID)
		return err
	})
}

func newDocketRoundCmd() *cobra.Command {
	var row string
	cmd := &cobra.Command{
		Use:   "round <number>",
		Short: "Show the page of a headless round",
		Long: `Show the page of a headless round: its result once it has ended, its brief,
and what its agent wrote and did.

The docket view shows this page on its right side for a round's row. In a
terminal the page stays open and follows the round while it runs. o opens a
finished Codex round's conversation in a new pane of its bay, as 'bay agent
open' does. Without a terminal the page is printed.`,
		Annotations: map[string]string{noMonitorAutostartAnnotation: "true"},
		Args:        cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := roundID(args[0])
			if err != nil {
				return err
			}
			return runRoundPage(id, row)
		},
	}
	cmd.Flags().StringVar(&row, "row", "", "the row of the docket view's list to go to once the conversation is open")
	return cmd
}

// roundPage reads a round for its page. It keeps the round's steps, and
// what the round made once it has ended.
type roundPage struct {
	id       string
	activity headless.Activity
	commits  string
	whole    bool // all of the brief is shown
}

func (p *roundPage) build(width int) (headless.Record, []docket.Line, error) {
	r, err := reviewStore().Show(p.id)
	if err != nil {
		return r, nil, err
	}
	// The record is read first, so that a round that has ended is shown
	// with all its events.
	if err := p.activity.Read(r); err != nil {
		return r, nil, err
	}
	if !r.Active() && r.Implementation != nil && p.commits == "" {
		var b strings.Builder
		if err := printImplementation(&b, r); err != nil {
			return r, nil, err
		}
		p.commits = b.String()
	}
	read := func(path string) string {
		data, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err.Error()
		}
		return string(data)
	}
	return r, docket.RoundPage(docket.RoundSource{
		Round: r, Steps: p.activity.Steps, Commits: p.commits, WholeBrief: p.whole, Now: time.Now(),
		Brief: read(r.BriefPath), Result: read(r.ResultPath), Stderr: read(r.StderrPath),
	}, width), nil
}

// openRound opens the round's conversation in a pane and returns what to
// tell the person. The program that opens it runs in its own session and
// writes to a file, so that it finishes when this page is closed.
func openRound(id string) (note string, ok bool) {
	self, err := selfProgram()
	if err != nil {
		return err.Error(), false
	}
	out, err := os.CreateTemp("", "bay-open-")
	if err != nil {
		return err.Error(), false
	}
	defer out.Close()
	// The open file is all that is used, so none is left behind when this
	// page is closed first.
	if err := os.Remove(out.Name()); err != nil {
		return err.Error(), false
	}
	cmd := exec.Command(self, append(configArgs(), "agent", "open", id)...)
	cmd.Stdout, cmd.Stderr = out, out
	if err := detach.Start(cmd); err != nil {
		return err.Error(), false
	}
	err = cmd.Wait()
	said, _ := io.ReadAll(io.NewSectionReader(out, 0, 1<<20))
	// Warnings come before the line that says what happened.
	lines := strings.Split(strings.TrimSpace(string(said)), "\n")
	text := strings.TrimPrefix(lines[len(lines)-1], "Error: ")
	if err != nil && text == "" {
		text = err.Error()
	}
	return text, err == nil
}

func runRoundPage(id, row string) error {
	page := roundPage{id: id}
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) || !term.IsTerminal(int(os.Stdout.Fd())) {
		page.whole = true
		_, lines, err := page.build(100)
		if err != nil {
			return err
		}
		for _, line := range lines {
			fmt.Println(strings.TrimRight(line.String(), " "))
		}
		return nil
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGHUP, syscall.SIGTERM)
	defer stop()
	old, err := term.MakeRaw(fd)
	if err != nil {
		return err
	}
	defer term.Restore(fd, old)
	fmt.Print("\x1b[?1049h\x1b[?25l\x1b[?1000h\x1b[?1006h")
	defer fmt.Print("\x1b[?1006l\x1b[?1000l\x1b[?25h\x1b[?1049l")
	view := &docket.RoundView{}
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
	build := func() {
		width, _ := size()
		r, lines, err := page.build(width)
		if err != nil {
			lines = plainLines(err.Error(), width)
		}
		view.SetPage(r, lines)
	}
	last := ""
	draw := func() {
		width, height := size()
		if out := pageScreen(view.Render(width, height), -1, width); out != last {
			last = out
			fmt.Print(out)
		}
	}
	keys := make(chan string, 64)
	go readKeys(keys)
	resized := make(chan os.Signal, 1)
	signal.Notify(resized, syscall.SIGWINCH)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	type openResult struct {
		note string
		ok   bool
	}
	opened := make(chan openResult, 1)
	opening := false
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
				break
			}
			switch view.Key(key) {
			case docket.RoundBrief:
				page.whole = !page.whole
				build()
			case docket.RoundOpen:
				view.SetNotice("opening the conversation of " + id + " …")
				if !opening {
					opening = true
					go func() {
						note, ok := openRound(id)
						opened <- openResult{note, ok}
					}()
				}
			}
		case o := <-opened:
			opening = false
			view.SetNotice(o.note)
			// In the docket view, the list goes to the row that shows the
			// window with the pane, and the keyboard goes there.
			if o.ok && row != "" && inDocketView() {
				toList([]string{"F12", "@"}, []string{"-l", row}, []string{"Enter"})
			}
		case <-ctx.Done():
			return nil
		case <-resized:
			build()
		case <-tick.C:
			build()
		}
		draw()
	}
}
