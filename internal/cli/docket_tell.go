package cli

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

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
// command args did to it, and returns what the status page says about it.
// When the session runs docket follow on the item, that tells it, and
// nothing is typed. Otherwise tell types a line into the session of a bay.
// run runs docket.
func tellEntry(entry docket.PageEntry, args []string, run func(args ...string) (string, error), tell func(ref, line string) string) string {
	ref := tellBay(entry)
	if ref != "" && follows(entry.Item, ref, run) {
		return "the session in " + ref + " follows " + entry.Item + ", so docket tells it in about a minute"
	}
	return tell(ref, tellLine(entry, tellVerb(args)))
}

// follows reports whether a session in the bay ref runs docket follow on
// the item. It reports false when docket cannot say.
func follows(item, ref string, run func(args ...string) (string, error)) bool {
	out, err := run("follows", item, "--json")
	if err != nil {
		return false
	}
	var found []struct {
		Bay string `json:"bay"`
	}
	if json.Unmarshal([]byte(out), &found) != nil {
		return false
	}
	for _, f := range found {
		if f.Bay == ref {
			return true
		}
	}
	return false
}

// tmuxRunner runs tmux with the given arguments and returns its output.
type tmuxRunner func(args ...string) (string, error)

// sessionPane is a pane and the agent program that runs in it.
type sessionPane struct {
	pane    string
	program agentProgram
}

// tellSession types line into the agent session of the bay ref, given as
// dock/bay, and returns what the status page says about it. find returns
// the pane of the bay's session, or a zero sessionPane and why there is none.
func tellSession(ref, line string, find func(ref string) (s sessionPane, why string), tmux tmuxRunner) string {
	if ref == "" {
		return "the entry records no bay and its item has no single bay, so no session was told"
	}
	s, why := find(ref)
	if s.pane == "" {
		return "no session in " + ref + " was told: " + why
	}
	if why, ok := typeInto(s, line, tmux); !ok {
		return "the session in " + ref + " was not told, because " + why + "; the answer waits in docket"
	}
	return "told the session in " + ref
}

// vimMode matches the mode that the footer of Claude Code and Antigravity
// shows while the input uses vim keys. Only insert mode takes typed text as
// text.
var vimMode = regexp.MustCompile(`-- [A-Z][A-Z ]* --`)

// typeInto types line into the agent session in s and presses Enter, and
// reports whether it did; when it did not, why says why. It types nothing
// into a session that is not plainly waiting for a line: a pane in tmux's
// copy mode, a session showing a prompt instead of its input box, an input
// box that holds typed text (a suggestion is not typed text), or input
// whose footer shows any vim mode but insert mode.
func typeInto(s sessionPane, line string, tmux tmuxRunner) (why string, ok bool) {
	pane := s.pane
	screen, err := tmux("capture-pane", "-p", "-e", "-t", pane)
	if err != nil {
		return "its screen cannot be read: " + err.Error(), false
	}
	box, typed, below := inputBoxLines(s.program, screen)
	switch {
	case !box:
		return "it waits on a prompt", false
	case typed:
		return "its input box holds typed text", false
	}
	for _, l := range below {
		if m := vimMode.FindString(stripStyles(l)); m != "" && m != "-- INSERT --" {
			return "its input is in vim's " + strings.ToLower(strings.Trim(m, "- ")) + " mode", false
		}
	}
	mode, err := tmux("display-message", "-p", "-t", pane, "#{pane_in_mode}")
	if err != nil {
		return "its pane cannot be read: " + err.Error(), false
	}
	if strings.TrimSpace(mode) == "1" {
		return "its pane is in tmux's copy mode", false
	}
	// "--" ends tmux's options, so a line that begins with a dash is text.
	// tmux takes an argument's final ";" as the end of a command, and
	// "\;" as a ";".
	if strings.HasSuffix(line, ";") {
		line = strings.TrimSuffix(line, ";") + `\;`
	}
	if s.program.paste {
		err = pasteInto(pane, line, tmux)
	} else {
		_, err = tmux("send-keys", "-t", pane, "-l", "--", line)
	}
	if err != nil {
		return "typing failed: " + err.Error(), false
	}
	if _, err := tmux("send-keys", "-t", pane, "Enter"); err != nil {
		return "Enter could not be pressed: " + err.Error(), false
	}
	return "", true
}

// pasteInto gives line to the program in pane as a bracketed paste, by way
// of a tmux buffer that it removes.
func pasteInto(pane, line string, tmux tmuxRunner) error {
	buffer := "bay-tell-" + strings.TrimPrefix(pane, "%")
	if _, err := tmux("set-buffer", "-b", buffer, "--", line); err != nil {
		return err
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
	return sessionPane{surf.Tmux.PaneID, program}, ""
}

// inputBox finds the program's input box on a screen captured with its
// styles (tmux capture-pane -e). The box is the lines between two rules
// whose first line begins with the program's marker. box is false when
// there is none, as while the session waits on a prompt. typed reports
// whether the box holds text that is not drawn as a hint: a hint is a
// suggestion that typing replaces.
func inputBox(program agentProgram, screen string) (box, typed bool) {
	box, typed, _ = inputBoxLines(program, screen)
	return box, typed
}

// inputBoxLines is inputBox, and also returns the screen's lines below the
// box's closing rule: the footer. below is nil when there is no box.
func inputBoxLines(program agentProgram, screen string) (box, typed bool, below []string) {
	lines := strings.Split(strings.TrimRight(screen, "\n"), "\n")
	plain := make([]string, len(lines))
	for k, l := range lines {
		plain[k] = strings.TrimSpace(stripStyles(l))
	}
	end := -1
	for k := len(lines) - 1; k >= 0; k-- {
		if !strings.HasPrefix(plain[k], "─") {
			continue
		}
		if end < 0 {
			end = k
			continue
		}
		if program.fullRules && plain[k] != plain[end] {
			return false, false, nil
		}
		if k+1 < end && strings.HasPrefix(plain[k+1], program.marker) {
			// A style lasts over the end of a line, so the box is read whole.
			text := strings.Replace(strings.Join(lines[k+1:end], "\n"), program.marker, "", 1)
			return true, unhinted(text, program.greyHint) != "", lines[end+1:]
		}
		if program.fullRules {
			return false, false, nil
		}
		end = k
	}
	return false, false, nil
}

// stripStyles removes the SGR escape sequences from s.
func stripStyles(s string) string {
	var b strings.Builder
	walkStyles(s, func(r rune, _ textStyle) { b.WriteRune(r) })
	return b.String()
}

// unhinted returns the visible text of s that is not drawn as a hint,
// without spaces and line ends. Dim text is a hint, and so is bright black text when
// greyHint is set.
func unhinted(s string, greyHint bool) string {
	var b strings.Builder
	walkStyles(s, func(r rune, st textStyle) {
		if !st.dim && !(greyHint && st.grey) && r != ' ' && r != '\u00a0' && r != '\n' {
			b.WriteRune(r)
		}
	})
	return b.String()
}

// textStyle is what SGR sequences say about the text that follows them.
type textStyle struct {
	dim  bool
	grey bool // the foreground colour is bright black (90)
}

// walkStyles calls f with each visible rune of s and its style. It reads
// SGR sequences (ESC [ ... m) and skips any other escape sequence.
func walkStyles(s string, f func(r rune, st textStyle)) {
	var st textStyle
	rs := []rune(s)
	for k := 0; k < len(rs); k++ {
		if rs[k] != '\x1b' {
			f(rs[k], st)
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
			st = st.after(string(rs[k+2 : j]))
		}
		k = j
	}
}

// after returns the style after the SGR parameters params.
func (st textStyle) after(params string) textStyle {
	ps := strings.Split(params, ";")
	for k := 0; k < len(ps); k++ {
		n, _ := strconv.Atoi(ps[k])
		switch {
		case ps[k] == "" || n == 0:
			st = textStyle{}
		case n == 22:
			st.dim = false
		case n == 2:
			st.dim = true
		case n == 90:
			st.grey = true
		case n >= 30 && n <= 37 || n == 39 || n >= 91 && n <= 97:
			st.grey = false
		case (n == 38 || n == 48 || n == 58) && k+1 < len(ps):
			if n == 38 {
				st.grey = false
			}
			// An extended colour: 5;n or 2;r;g;b follows.
			if ps[k+1] == "5" {
				k += 2
			} else if ps[k+1] == "2" {
				k += 4
			}
		}
	}
	return st
}
