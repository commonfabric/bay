package docket

import (
	"slices"
	"strconv"
	"strings"
)

// placement is a window that the right side is to show: a bay's window, or
// the status window, in which command draws a page.
type placement struct {
	window  string // the window's id, or "" for the status window
	dock    string // the dock whose window it is, or ""
	tab     string // the bay whose window it is, as dock/bay, or ""
	dir     string // the bay's folder, or ""
	command string // what draws the page in the status window, or ""
}

// quickShow makes the right side show p with two calls of tmux: one reads
// what the view has, and one changes it, the header included. It returns
// false when it did not finish, as when a part of the view is not there or
// the window rings its bell. The caller then shows p step by step, which
// also repairs the view.
func (v *View) quickShow(row Row, p placement, focus bool) (window string, ok bool) {
	args := slices.Concat(
		append([]string(nil), "display-message", "-p", "-t", viewerPane, "view #{pane_tty} #{pane_width} #{pane_dead}"),
		[]string{";", "list-clients", "-F", "client #{client_tty} #{client_session}"},
		[]string{";", "list-windows", "-a", "-F", "window #{window_id} #{window_bell_flag} =#{session_name}:#{window_name}"})
	if p.window != "" {
		args = append(args, ";", "list-panes", "-t", p.window, "-F", "pane #{pane_id}")
	}
	out, err := v.Tmux(args...)
	if err != nil {
		return "", false
	}
	tty, width, client := "", 0, false
	var panes, held []string
	status, found, bell := "", false, false
	for line := range strings.SplitSeq(out, "\n") {
		kind, rest, _ := strings.Cut(line, " ")
		first, rest, _ := strings.Cut(rest, " ")
		switch kind {
		case "view":
			columns, dead, _ := strings.Cut(rest, " ")
			if width, err = strconv.Atoi(columns); err != nil || strings.TrimSpace(dead) == "1" {
				return "", false
			}
			tty = first
		case "client":
			client = client || (first == tty && rest == ItemSession)
		case "window":
			rang, name, _ := strings.Cut(rest, " ")
			if strings.HasPrefix(name, itemTarget) {
				held = append(held, first)
			}
			if name == statusTarget {
				status = first
			}
			if p.dock != "" && first == p.window && strings.HasPrefix(name, "="+p.dock+":") {
				found, bell = true, rang == "1"
			}
		case "pane":
			panes = append(panes, first)
		}
	}
	if tty == "" || !client || status == "" || (p.window != "" && (!found || bell)) {
		return "", false
	}

	window = p.window
	var do [][]string
	if window == "" {
		window = status
		do = append(do, []string{"respawn-window", "-k", "-t", statusTarget, p.command})
	} else if !slices.Contains(held, window) {
		do = append(do, []string{"link-window", "-d", "-s", window, "-t", itemTarget})
	}
	do = append(do, []string{"switch-client", "-c", tty, "-t", itemTarget + window})
	if v.HeaderFor != nil {
		do = append(do, []string{"set-option", "-t", itemTarget, headerOption, v.HeaderFor(row, p.tab).Format(width)})
	}
	do = append(do, bayDirCommand(p.dir))
	if focus {
		do = append(do, []string{"select-pane", "-t", viewerPane})
	}
	if p.window != "" {
		do = append(do, []string{"set-option", "-wu", "-t", "=" + p.dock + ":" + window, "@bay-waiting"})
		for _, pane := range panes {
			do = append(do, []string{"set-option", "-pu", "-t", pane, "@bay-waiting"})
		}
	}
	// A window that only the view holds cannot be taken out, and ends the
	// commands. It is the last thing they do.
	for _, id := range held {
		if id != window && id != status {
			do = append(do, []string{"unlink-window", "-t", itemTarget + id})
		}
	}
	if _, err := v.Tmux(joinCommands(do)...); err != nil {
		return "", false
	}
	return window, true
}

// joinCommands makes one tmux command line of several commands. tmux ends a
// command at an argument whose last character is ";", so that one is
// escaped.
func joinCommands(commands [][]string) []string {
	var args []string
	for k, command := range commands {
		if k > 0 {
			args = append(args, ";")
		}
		for _, arg := range command {
			if before, ok := strings.CutSuffix(arg, ";"); ok {
				arg = before + `\;`
			}
			args = append(args, arg)
		}
	}
	return args
}
