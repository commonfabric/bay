package tmux

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// ownedDone follows the output of an owner-checked command that ran, and
// notOwner is printed in place of running it.
const (
	ownedDone = "bay-owned-done"
	notOwner  = "bay-not-owner"
)

var (
	ownerIDPattern  = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	stampPattern    = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[0-9]+$`)
	sessionPattern  = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	windowIDPattern = regexp.MustCompile(`^@[0-9]+$`)
	paneIDPattern   = regexp.MustCompile(`^%[0-9]+$`)
)

// witnesses returns the owner's recorded panes that can show the window, or
// the pane of it when paneID is set, to be the owner's. A session name, ID or
// stamp that could change the meaning of a condition shows nothing.
func (o Owner) witnesses(windowID, paneID string) []RecordedPane {
	var out []RecordedPane
	if !sessionPattern.MatchString(o.Session) {
		return nil
	}
	for _, p := range o.Panes {
		if (windowID != "" && p.WindowID != windowID) || (paneID != "" && p.PaneID != paneID) {
			continue
		}
		if !windowIDPattern.MatchString(p.WindowID) || !paneIDPattern.MatchString(p.PaneID) || !stampPattern.MatchString(p.Stamp) {
			continue
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

// runOwned runs a tmux command when the session has the owner's ID, or when
// one of the witnesses is in its recorded window of the session with its
// stamp. It returns what the command printed. The tmux server reads the
// options and runs the command without serving another client between the
// two. The error is ErrNotOwner when neither holds or the session does not
// exist.
//
// A format takes a window or pane option of the session's current window
// before the session's own, so the ID compared is that option's when the
// current window or pane has one.
func runOwned(o Owner, witnesses []RecordedPane, args ...string) (string, error) {
	return runOwnedCommands(o, witnesses, commandString(args))
}

// runOwnedCommands is runOwned for commands already written in tmux's
// command syntax.
func runOwnedCommands(o Owner, witnesses []RecordedPane, commands string) (string, error) {
	if o.Session == "" {
		return "", ErrNotOwner
	}
	command := commands + " ; display-message -p " + ownedDone
	refuse := strings.Fields("display-message -p " + notOwner)
	if ownerIDPattern.MatchString(o.ID) {
		out, err := runChecked(commands, "if-shell", "-F", "-t", exactSession(o.Session)+":",
			"#{==:#{"+SessionIDOption+"},"+o.ID+"}", command, commandString(refuse))
		if err != ErrNotOwner {
			return out, err
		}
	}
	if len(witnesses) == 0 {
		return "", ErrNotOwner
	}
	// The witnesses are tried in turn: each one's command for a false
	// condition is the next check.
	chain := refuse
	for i := len(witnesses) - 1; i >= 0; i-- {
		w := witnesses[i]
		chain = []string{"if-shell", "-F", "-t", sessionWindow(o.Session, w.WindowID) + "." + w.PaneID,
			"#{&&:#{&&:#{==:#{session_name}," + o.Session + "},#{==:#{window_id}," + w.WindowID + "}}," +
				"#{&&:#{==:#{pane_id}," + w.PaneID + "},#{==:#{" + PaneSurfaceOption + "}," + w.Stamp + "}}}",
			command, commandString(chain)}
	}
	out, err := runChecked(commands, chain...)
	if absent(err) {
		// tmux found no such pane to read a stamp from. The command
		// has the window of a witness as its target, so it is not the
		// command that found nothing.
		return "", ErrNotOwner
	}
	return out, err
}

// runChecked runs a check that prints notOwner or runs the commands, and
// returns what the commands printed.
func runChecked(commands string, check ...string) (string, error) {
	out, err := run(check...)
	if err != nil {
		// A condition was read in another session when this one does
		// not exist, and the command then finds no session.
		if strings.Contains(err.Error(), "can't find session") {
			return "", ErrNotOwner
		}
		return "", err
	}
	if out == notOwner {
		return "", ErrNotOwner
	}
	out, done := strings.CutSuffix(out, ownedDone)
	if !done {
		return "", fmt.Errorf("unexpected answer from tmux to %q: %q", commands, out)
	}
	return strings.TrimSpace(out), nil
}

// commandString writes args as one command in tmux's command syntax.
func commandString(args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(quoted, " ")
}

// windowOf returns a target for the window in the owner's session. tmux
// finds nothing for it when the session does not have the window. ok is false
// for an ID that is not a window's.
func windowOf(o Owner, windowID string) (target string, ok bool) {
	return sessionWindow(o.Session, windowID), windowIDPattern.MatchString(windowID)
}

// paneOf is windowOf for the pane of a window.
func paneOf(o Owner, windowID, paneID string) (target string, ok bool) {
	window, ok := windowOf(o, windowID)
	return window + "." + paneID, ok && paneIDPattern.MatchString(paneID)
}

// splitTargetOf is paneOf, or windowOf when there is no pane ID. tmux splits
// the active pane of a window.
func splitTargetOf(o Owner, windowID, paneID string) (target string, ok bool) {
	if paneID == "" {
		return windowOf(o, windowID)
	}
	return paneOf(o, windowID, paneID)
}

// absent reports whether err is tmux finding no such window or pane.
func absent(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "can't find window") || strings.Contains(err.Error(), "can't find pane"))
}

// ranOwned turns the result of an owner-checked command on a window or pane
// into whether the command ran.
func ranOwned(err error) (bool, error) {
	if absent(err) {
		return false, nil
	}
	return err == nil, err
}

func (r *Real) KillWindowOf(o Owner, windowID string) (bool, error) {
	return r.onWindowOf(o, windowID, "kill-window", "-t")
}

func (r *Real) RenameWindowOf(o Owner, windowID string, name string) (bool, error) {
	return r.onWindowOf(o, windowID, "rename-window", "-t", name)
}

func (r *Real) SetWindowOptionOf(o Owner, windowID string, option string, value string) (bool, error) {
	return r.onWindowOf(o, windowID, "set-option", "-w", "-t", option, value)
}

func (r *Real) UnsetWindowOptionOf(o Owner, windowID string, option string) (bool, error) {
	return r.onWindowOf(o, windowID, "set-option", "-w", "-u", "-t", option)
}

// onWindowOf runs a command on the window when it is the owner's. The
// window's target follows the argument "-t".
func (r *Real) onWindowOf(o Owner, windowID string, args ...string) (bool, error) {
	target, ok := windowOf(o, windowID)
	if !ok {
		return false, nil
	}
	k := slices.Index(args, "-t") + 1
	_, err := runOwned(o, o.witnesses(windowID, ""), slices.Insert(slices.Clone(args), k, target)...)
	return ranOwned(err)
}

func (r *Real) KillPaneOf(o Owner, windowID string, paneID string) (bool, error) {
	target, ok := paneOf(o, windowID, paneID)
	if !ok {
		return false, nil
	}
	_, err := runOwned(o, o.witnesses(windowID, paneID), "kill-pane", "-t", target)
	return ranOwned(err)
}

func (r *Real) RespawnPaneOf(o Owner, windowID string, paneID string, cwd string, command string, env []string) (bool, error) {
	target, ok := paneOf(o, windowID, paneID)
	if !ok {
		return false, nil
	}
	_, err := runOwned(o, o.witnesses(windowID, paneID), respawnArgs(target, cwd, command, env)...)
	return ranOwned(err)
}

func (r *Real) SplitWindowOf(o Owner, windowID string, paneID string, dir string, cwd string, before bool) (string, error) {
	target, ok := splitTargetOf(o, windowID, paneID)
	if !ok {
		return "", fmt.Errorf("no pane %q in window %q", paneID, windowID)
	}
	return runOwned(o, o.witnesses(windowID, paneID), splitWindowArgs(target, dir, cwd, before)...)
}

// KillSessionOf kills the windows one at a time, as KillSession does. One
// tmux command checks the owner and kills them all, because the pane that
// shows the session to be the owner's is in one of them.
func (r *Real) KillSessionOf(o Owner) error {
	witnesses := o.witnesses("", "")
	out, err := runOwned(o, witnesses, "list-windows", "-t", exactSession(o.Session), "-F", "#{window_id}")
	if err != nil {
		return err
	}
	var kills []string
	for _, id := range ownWindowLast(strings.Fields(out)) {
		if target, ok := windowOf(o, id); ok {
			kills = append(kills, commandString([]string{"kill-window", "-t", target}))
		}
	}
	if len(kills) == 0 {
		return nil
	}
	if _, err := runOwnedCommands(o, witnesses, strings.Join(kills, " ; ")); err != nil && !absent(err) {
		return err
	}
	// Killing the session's last window ends the session.
	if ok, _ := r.HasSession(o.Session); !ok {
		return nil
	}
	_, err = runOwned(o, nil, "kill-session", "-t", exactSession(o.Session))
	return err
}

// ownWindowLast moves the window whose pane runs this process to the end of
// ids, because killing it ends the process.
func ownWindowLast(ids []string) []string {
	if own := ownWindowID(); own != "" {
		if k := slices.Index(ids, own); k >= 0 {
			ids = append(append(ids[:k:k], ids[k+1:]...), own)
		}
	}
	return ids
}
