package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/occupant"
)

// tellLine is the line typed into a session after its entry is answered or
// reversed. It names the entry and never carries the answer: the session
// reads that from docket.
func tellLine(entry docket.PageEntry, verb string) string {
	return fmt.Sprintf("docket: %s %s was %s on the status page. Run docket show %s and act on it.",
		entry.Item, entry.ID, verb, entry.Item)
}

// tellLineText matches an input box's text that begins with a line of
// tellLine, without spaces.
var tellLineText = regexp.MustCompile(`^docket:\S+was(answered|reversed)onthestatuspage\.Rundocketshow`)

// tellVerb is how tellLine describes what docket's command args did.
func tellVerb(args []string) string {
	if len(args) > 0 && args[0] == "reverse" {
		return "reversed"
	}
	return "answered"
}

// tellBay is the bay whose session is told about entry: the bay the entry
// came from, or else the item's bay when the item has exactly one.
func tellBay(entry docket.PageEntry) string {
	if entry.Bay == "" && len(entry.ItemBays) == 1 {
		return entry.ItemBays[0]
	}
	return entry.Bay
}

// tellEntry tells the session that has to act on entry what docket's
// command args did to it. The note is what the status page says about it.
// When the session runs docket follow on the item, that tells it, and
// nothing is typed. Nothing is typed either when it is not known whether it
// does. Otherwise tell types a line into the session of a bay. run runs
// docket.
func tellEntry(entry docket.PageEntry, args []string, run func(args ...string) (string, error), tell func(ref, line string) tellResult) tellResult {
	ref := tellBay(entry)
	if ref != "" {
		following, known := follows(entry.Item, ref, run)
		switch {
		case !known:
			return tellResult{Unsure: true, Note: "it is not known whether the session in " + ref + " follows " + entry.Item +
				", so nothing was typed; look at the session; the answer waits in docket"}
		case following:
			return tellResult{OK: true, Note: "the session in " + ref + " follows " + entry.Item + ", so docket tells it in about a minute"}
		}
	}
	return tell(ref, tellLine(entry, tellVerb(args)))
}

// follows reports whether a session in the bay ref runs docket follow on
// the item. It reports false when docket has no answer, as when it has no
// such command, and known false when the command did not finish.
func follows(item, ref string, run func(args ...string) (string, error)) (following, known bool) {
	out, err := run("follows", item, "--json")
	if err != nil {
		return false, !unfinished(err)
	}
	var found []struct {
		Bay string `json:"bay"`
	}
	if json.Unmarshal([]byte(out), &found) != nil {
		return false, true
	}
	for _, f := range found {
		if f.Bay == ref {
			return true, true
		}
	}
	return false, true
}

// tellTimeout bounds each tmux command that gives a line to a session.
var tellTimeout = 5 * time.Second

// tellTmux is realTmux with groupCommand.
func tellTmux(args ...string) (string, error) {
	if changesTmux(args) {
		if err := checkServer(); err != nil {
			return "", err
		}
	}
	return tmuxOutput(groupCommand(tellTimeout, "tmux", args...))
}

// groupCommand returns a command that runs in its own process group, so
// that closing the page's terminal does not end it. The group is killed
// when the command takes longer than limit.
func groupCommand(limit time.Duration, name string, args ...string) *exec.Cmd {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	context.AfterFunc(ctx, cancel)
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = time.Second
	return cmd
}

// unfinished reports whether err is of a command that began and was stopped
// before it ended, so that what it did is not known.
func unfinished(err error) bool {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return !exit.Exited()
	}
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, exec.ErrWaitDelay)
}

// tmuxRunner runs tmux with the given arguments and returns its output.
type tmuxRunner func(args ...string) (string, error)

// sessionPane is a pane and the agent program that runs in it.
type sessionPane struct {
	pane    string
	program agentProgram
	// surface names the pane's surface when several surfaces of the bay run
	// an agent, else "".
	surface string
}

// sessionName is how a notice names the session in the bay ref. surface is
// "" when the bay alone says which session it is.
func sessionName(ref, surface string) string {
	if surface == "" {
		return "the session in " + ref
	}
	return "the session in " + ref + " (surface " + surface + ")"
}

// tellSession types line into the agent session of the bay ref, given as
// dock/bay. The note is what the status page says about it. find returns
// the pane of the bay's session, or a zero sessionPane and why there is none.
func tellSession(ref, line string, find func(ref string) (s sessionPane, why string), tmux tmuxRunner) tellResult {
	if ref == "" {
		return tellResult{Note: "the entry records no bay and its item has no single bay, so no session was told"}
	}
	s, why := find(ref)
	if s.pane == "" {
		return tellResult{Note: "no session in " + ref + " was told: " + why}
	}
	name := sessionName(ref, s.surface)
	r := typeInto(s, line, tmux)
	switch {
	case r.OK:
		r.Note = "told " + name
	case r.Unsure:
		r.Note = name + ": " + r.Note + "; the answer waits in docket"
	default:
		r.Note = name + " was not told, because " + r.Note + "; the answer waits in docket"
	}
	return r
}

// vimMode matches the mode that the footer of Claude Code and Antigravity
// shows while the input uses vim keys. Only insert mode takes typed text as
// text.
var vimMode = regexp.MustCompile(`-- [A-Z][A-Z ]* --`)

// echoWait is how long typeInto waits for the input box to show the line.
var echoWait = 3 * time.Second

// typeWait is how long typeInto waits for another line to be given to the
// same pane.
const typeWait = 15 * time.Second

// How a note begins when a line was pasted and not seen to be sent.
const (
	lineLeft    = "the line is still in its input box; send it or clear it there"
	lineUnknown = "what became of the line is not known; look at the session"
)

// afterPaste is the result for a line that was pasted and not seen to be
// sent. box is what the pane showed last, and why says what went wrong.
func afterPaste(box inputBox, line string, program agentProgram, why string) tellResult {
	lead := lineUnknown
	if box.keeps(line, program) {
		lead = lineLeft
	}
	return tellResult{Unsure: true, Note: lead + ". " + why}
}

// typeInto gives line to the agent session in s and presses Enter. The
// result is OK when it did, and Unsure when the line was pasted, or may have
// been, but Enter is not known to have been pressed. Otherwise the session
// was given nothing. The note says why the result is not OK. It gives
// nothing to a session that is not plainly waiting for a line (see
// readInput) or whose input box holds typed text. One line at a time is
// given to a pane, by any process.
//
// The line goes in as a bracketed paste, which a prompt does not take as
// keys. Enter is pressed only once the input box shows the line and nothing
// else, so a prompt that opens in between is not answered.
func typeInto(s sessionPane, line string, tmux tmuxRunner) tellResult {
	release, err := holdLock(tellFile(s.pane, ".lock"), typeWait)
	if err != nil {
		return tellResult{Note: "its pane cannot be reserved for the line: " + err.Error()}
	}
	defer release()
	box, why := readInput(s, tmux)
	switch {
	case why != "":
		return tellResult{Note: why}
	case box.shows(line):
		return tellResult{Unsure: true, Note: lineLeft + ". It was there before this try, so it was not pasted again"}
	case tellLineText.MatchString(box.text):
		return tellResult{Note: "its input box still holds an earlier line from a status page; send it or clear it there"}
	case box.text != "":
		return tellResult{Note: "its input box holds typed text"}
	}
	if err := pasteInto(s.pane, line, tmux); unfinished(err) {
		box, _ = readInput(s, tmux)
		return afterPaste(box, line, s.program, "Pasting it failed: "+err.Error())
	} else if err != nil {
		return tellResult{Note: "typing failed: " + err.Error()}
	}
	for end := time.Now().Add(echoWait); ; time.Sleep(50 * time.Millisecond) {
		if box, why = readInput(s, tmux); why == "" && box.holds(line, s.program) {
			break
		}
		if time.Now().After(end) {
			if why == "" {
				why = "its input box does not show the line alone"
			}
			return afterPaste(box, line, s.program, "After it was pasted, "+why+", so Enter was not pressed")
		}
	}
	if _, err := tmux("send-keys", "-t", s.pane, "Enter"); err != nil {
		box, _ = readInput(s, tmux)
		return afterPaste(box, line, s.program, "Pressing Enter failed: "+err.Error())
	}
	_ = os.WriteFile(toldFile(s.pane), []byte(time.Now().Format(time.RFC3339)+"\n"), 0o644)
	return tellResult{OK: true}
}

// toldFile is written when a line was given to the pane, while the pane's
// lock is held.
func toldFile(pane string) string { return tellFile(pane, ".told") }

// onPrompt is readInput's why for a session that shows a prompt instead of
// its input box.
const onPrompt = "it waits on a prompt"

// readInput reads the input box of the session in s. why says why the
// session does not take a line: its pane is in tmux's copy mode, its
// program does not take a bracketed paste, it shows a prompt instead of its
// input box, or its footer shows a vim mode other than insert mode. The box
// is returned in that last case too.
func readInput(s sessionPane, tmux tmuxRunner) (box inputBox, why string) {
	out, err := tmux("display-message", "-p", "-t", s.pane, "#{pane_in_mode} #{bracket_paste_flag} #{pane_width}")
	if err != nil {
		return inputBox{}, "its pane cannot be read: " + err.Error()
	}
	state := strings.Fields(out)
	if len(state) != 3 {
		return inputBox{}, "its pane cannot be read: tmux said " + strconv.Quote(strings.TrimSpace(out))
	}
	width, err := strconv.Atoi(state[2])
	switch {
	case err != nil:
		return inputBox{}, "its pane cannot be read: " + err.Error()
	case state[0] != "0":
		return inputBox{}, "its pane is in tmux's copy mode"
	case state[1] != "1":
		return inputBox{}, "its program does not take pasted text now"
	}
	screen, err := tmux("capture-pane", "-p", "-e", "-t", s.pane)
	if err != nil {
		return inputBox{}, "its screen cannot be read: " + err.Error()
	}
	box, ok := findInputBox(s.program, screen, width)
	if !ok {
		return inputBox{}, onPrompt
	}
	for _, l := range box.footer {
		if m := vimMode.FindString(l); m != "" && m != "-- INSERT --" {
			return box, "its input is in vim's " + strings.ToLower(strings.Trim(m, "- ")) + " mode"
		}
	}
	return box, ""
}

// pasteInto gives line to the program in pane as a bracketed paste, by way
// of a tmux buffer that it removes. An error is unfinished only when the
// paste may have happened.
func pasteInto(pane, line string, tmux tmuxRunner) error {
	// "--" ends tmux's options, so a line that begins with a dash is text.
	// tmux takes an argument's final ";" as the end of a command, and
	// "\;" as a ";".
	if strings.HasSuffix(line, ";") {
		line = strings.TrimSuffix(line, ";") + `\;`
	}
	buffer := "bay-tell-" + strings.TrimPrefix(pane, "%")
	if _, err := tmux("set-buffer", "-b", buffer, "--", line); err != nil {
		return errors.New(err.Error())
	}
	if _, err := tmux("paste-buffer", "-p", "-d", "-b", buffer, "-t", pane); err != nil {
		_, _ = tmux("delete-buffer", "-b", buffer)
		return err
	}
	return nil
}

// findSessionPane returns the pane of the agent session in the bay ref,
// given as dock/bay, or a zero sessionPane and why there is none.
func findSessionPane(ref string) (s sessionPane, why string) {
	eng, err := newEngine()
	if err != nil {
		return sessionPane{}, err.Error()
	}
	return sessionPaneIn(eng, occupant.RealSystem{}, ref)
}

// sessionPaneIn is findSessionPane on the given engine and system.
func sessionPaneIn(eng *engine.Engine, sys occupant.System, ref string) (s sessionPane, why string) {
	dock, bay, ok := strings.Cut(ref, "/")
	if !ok {
		return sessionPane{}, ref + " is not a bay"
	}
	place, err := findWhoPlace(eng, sys, dock+":"+bay)
	if err != nil {
		return sessionPane{}, err.Error()
	}
	surf, proc, err := place.pickAgent()
	switch {
	case err != nil:
		return sessionPane{}, err.Error()
	case proc == nil:
		return sessionPane{}, "no surface in the bay runs " + agentProgramNames()
	}
	program, _ := agentProgramOf(filepath.Base(proc.Comm))
	s = sessionPane{pane: surf.Tmux.PaneID, program: program}
	if place.agentCount() > 1 {
		s.surface = surf.Name
	}
	return s, ""
}

// inputBox is what an agent program's input box shows.
type inputBox struct {
	// text is the typed text, without spaces and line ends. Dim text is a
	// suggestion that typing replaces, and is left out.
	text string
	// footer is the lines below the box that are not blank.
	footer []string
}

// holds reports whether the box shows line and nothing else.
func (b inputBox) holds(line string, program agentProgram) bool {
	return b.text == unspaced(line) || utf8.RuneCountInString(line) >= longLine &&
		program.longPaste != nil && program.longPaste.MatchString(b.text)
}

// longLine is the fewest characters of a line for which holds accepts the
// program's short form of a long paste. The form does not say whose paste
// it is: when the line's own paste was lost and the person pasted a long
// text at that moment, the person's text passes for the line. The box was
// empty just before the line was pasted, so this is very unlikely. The
// status page's lines are shorter, so for them the form never counts.
const longLine = 400

// keeps reports whether a line that was pasted is still in the box.
func (b inputBox) keeps(line string, program agentProgram) bool {
	return b.shows(line) || b.holds(line, program)
}

// shownMin is the fewest bytes, without spaces, of a line that shows finds
// among other text. A shorter one can be part of what someone typed.
const shownMin = 20

// shows reports whether the whole line is in the box, alone or with other
// text.
func (b inputBox) shows(line string) bool {
	want := unspaced(line)
	return b.text == want || len(want) >= shownMin && strings.Contains(b.text, want)
}

// maxFooter is the most lines, not counting blank ones, that a footer has.
// What follows the text of a permission prompt is longer.
const maxFooter = 3

// menuLine matches a line of a menu: a numbered choice, or the chosen line.
var menuLine = regexp.MustCompile(`^\s*([❯›>]|\d+\.\s)`)

// findInputBox finds the program's input box on a screen captured with its
// styles (tmux capture-pane -e) from a pane width cells wide. The box is the
// lines between the screen's last two rules. The rules fill the pane's
// width, the program's marker begins the line below the first, and only a
// short footer follows the second. ok is false when there is none, as while
// the session waits on a prompt.
func findInputBox(program agentProgram, screen string, width int) (box inputBox, ok bool) {
	lines := strings.Split(strings.TrimRight(screen, "\n"), "\n")
	plain := make([]string, len(lines))
	for k, l := range lines {
		plain[k] = strings.TrimRight(stripStyles(l), " ")
	}
	rule := strings.Repeat("─", width)
	end := len(lines) - 1
	for ; end >= 0 && plain[end] != rule; end-- {
		if strings.TrimSpace(plain[end]) == "" {
			continue
		}
		if len(box.footer) == maxFooter || menuLine.MatchString(plain[end]) {
			return inputBox{}, false
		}
		box.footer = append(box.footer, plain[end])
	}
	start := end - 1
	for start >= 0 && plain[start] != rule && !(program.namedRule && isNamedRule(plain[start], width)) {
		start--
	}
	if start < 0 || end-start < 2 || !strings.HasPrefix(plain[start+1], program.marker) {
		return inputBox{}, false
	}
	// A style lasts over the end of a line, so the box is read whole.
	box.text = undimmed(strings.Replace(strings.Join(lines[start+1:end], "\n"), program.marker, "", 1))
	return box, true
}

// isNamedRule reports whether l is a rule that holds a session's name.
func isNamedRule(l string, width int) bool {
	return strings.HasSuffix(l, " ─") && docket.TextWidth(l) == width
}

// stripStyles removes the SGR escape sequences from s.
func stripStyles(s string) string {
	var b strings.Builder
	walkStyles(s, func(r rune, _ bool) { b.WriteRune(r) })
	return b.String()
}

// undimmed returns the visible text of s drawn without the dim style,
// without spaces and line ends.
func undimmed(s string) string {
	var b strings.Builder
	walkStyles(s, func(r rune, dim bool) {
		if !dim {
			b.WriteRune(r)
		}
	})
	return unspaced(b.String())
}

// unspaced returns s without its white space.
func unspaced(s string) string { return strings.Join(strings.Fields(s), "") }

// walkStyles calls f with each visible rune of s and whether the dim style
// is on for it. It reads SGR sequences (ESC [ ... m) and skips any other
// escape sequence.
func walkStyles(s string, f func(r rune, dim bool)) {
	dim := false
	rs := []rune(s)
	for k := 0; k < len(rs); k++ {
		if rs[k] != '\x1b' {
			f(rs[k], dim)
			continue
		}
		if k+1 >= len(rs) || rs[k+1] != '[' {
			k++
			continue
		}
		j := k + 2
		for j < len(rs) && (rs[j] < '@' || rs[j] > '~') {
			j++
		}
		if j < len(rs) && rs[j] == 'm' {
			dim = sgrDim(string(rs[k+2:j]), dim)
		}
		k = j
	}
}

// sgrDim returns whether the dim style is on after the SGR parameters
// params, given whether it was on before.
func sgrDim(params string, dim bool) bool {
	ps := strings.Split(params, ";")
	for k := 0; k < len(ps); k++ {
		n, _ := strconv.Atoi(ps[k])
		switch {
		case ps[k] == "" || n == 0 || n == 22:
			dim = false
		case n == 2:
			dim = true
		case (n == 38 || n == 48 || n == 58) && k+1 < len(ps):
			// An extended colour: 5;n or 2;r;g;b follows.
			if ps[k+1] == "5" {
				k += 2
			} else if ps[k+1] == "2" {
				k += 4
			}
		}
	}
	return dim
}
