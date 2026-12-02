package cli

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/commonfabric/bay/internal/docket"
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

// tmuxRunner runs tmux with the given arguments and returns its output.
type tmuxRunner func(args ...string) (string, error)

// tellSession types line into the Claude session of the bay ref, given as
// dock/bay, and returns what the status page says about it. find returns
// the pane of the bay's Claude session, or "" and why there is none.
func tellSession(ref, line string, find func(ref string) (pane, why string), tmux tmuxRunner) string {
	if ref == "" {
		return "the entry records no bay and its item has no single bay, so no session was told"
	}
	pane, why := find(ref)
	if pane == "" {
		return "no session in " + ref + " was told: " + why
	}
	screen, err := tmux("capture-pane", "-p", "-e", "-t", pane)
	if err != nil {
		return "no session in " + ref + " was told: " + err.Error()
	}
	switch box, typed := inputBox(screen); {
	case !box:
		return "the session in " + ref + " waits on a prompt, so it was not told; the answer waits in docket"
	case typed:
		return "the input box in " + ref + " holds typed text, so the session was not told; the answer waits in docket"
	}
	if _, err := tmux("send-keys", "-t", pane, "-l", line); err != nil {
		return "no session in " + ref + " was told: " + err.Error()
	}
	if _, err := tmux("send-keys", "-t", pane, "Enter"); err != nil {
		return "no session in " + ref + " was told: " + err.Error()
	}
	return "told the session in " + ref
}

// findSessionPane returns the tmux pane of the Claude session in the bay
// ref, given as dock/bay, or "" and why there is none.
func findSessionPane(ref string) (pane, why string) {
	dock, bay, ok := strings.Cut(ref, "/")
	if !ok {
		return "", ref + " is not a bay"
	}
	eng, err := newEngine()
	if err != nil {
		return "", err.Error()
	}
	res, err := runWho(eng, occupant.RealSystem{}, dock+":"+bay)
	if err != nil {
		return "", err.Error()
	}
	if !res.Occupied || res.Pane == "" {
		return "", res.Reason
	}
	return res.Pane, ""
}

// inputBox finds Claude Code's input box on a screen captured with its
// styles (tmux capture-pane -e). The box is the lines between two rules
// whose first line begins with ❯. box is false when there is none, as
// while the session waits on a prompt. typed reports whether the box holds
// text drawn without the dim style: a dim line is a suggestion that typing
// replaces.
func inputBox(screen string) (box, typed bool) {
	box, typed, _ = inputBoxLines(screen)
	return box, typed
}

// inputBoxLines is inputBox, and also returns the screen's lines below the
// box's closing rule: the footer. below is nil when there is no box.
func inputBoxLines(screen string) (box, typed bool, below []string) {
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
		if k+1 < end && strings.HasPrefix(plain[k+1], "❯") {
			for _, l := range lines[k+1 : end] {
				if undimmed(strings.Replace(l, "❯", "", 1)) != "" {
					return true, true, lines[end+1:]
				}
			}
			return true, false, lines[end+1:]
		}
		end = k
	}
	return false, false, nil
}

// stripStyles removes the SGR escape sequences from s.
func stripStyles(s string) string {
	var b strings.Builder
	walkStyles(s, func(r rune, _ bool) { b.WriteRune(r) })
	return b.String()
}

// undimmed returns the visible text of s drawn without the dim style,
// without spaces.
func undimmed(s string) string {
	var b strings.Builder
	walkStyles(s, func(r rune, dim bool) {
		if !dim && r != ' ' && r != ' ' {
			b.WriteRune(r)
		}
	})
	return b.String()
}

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
