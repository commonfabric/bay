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
	windowIDPattern = regexp.MustCompile(`^@[0-9]+$`)
	paneIDPattern   = regexp.MustCompile(`^%[0-9]+$`)
)

// runOwned runs a tmux command when the owner's session has the owner's ID,
// and returns what the command printed. The tmux server reads the option and
// runs the command without serving another client between the two. The error
// is ErrNotOwner when the session has another ID or does not exist. An ID
// that could change the meaning of the condition owns nothing.
//
// A format takes a window or pane option of the session's current window
// before the session's own, so the value compared is that option's when the
// current window or pane has one.
func runOwned(o Owner, args ...string) (string, error) {
	if o.Session == "" || !ownerIDPattern.MatchString(o.ID) {
		return "", ErrNotOwner
	}
	out, err := run("if-shell", "-F", "-t", exactSession(o.Session)+":",
		"#{==:#{"+SessionIDOption+"},"+o.ID+"}",
		commandString(args)+" ; display-message -p "+ownedDone,
		"display-message -p "+notOwner)
	if err != nil {
		// The condition was read in another session when this one does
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
		return "", fmt.Errorf("unexpected answer from tmux %s: %q", args[0], out)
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
	target, ok := windowOf(o, windowID)
	if !ok {
		return false, nil
	}
	_, err := runOwned(o, "kill-window", "-t", target)
	return ranOwned(err)
}

func (r *Real) RenameWindowOf(o Owner, windowID string, name string) (bool, error) {
	target, ok := windowOf(o, windowID)
	if !ok {
		return false, nil
	}
	_, err := runOwned(o, "rename-window", "-t", target, name)
	return ranOwned(err)
}

func (r *Real) KillPaneOf(o Owner, windowID string, paneID string) (bool, error) {
	target, ok := paneOf(o, windowID, paneID)
	if !ok {
		return false, nil
	}
	_, err := runOwned(o, "kill-pane", "-t", target)
	return ranOwned(err)
}

func (r *Real) SplitWindowOf(o Owner, windowID string, paneID string, dir string, cwd string, before bool) (string, error) {
	target, ok := splitTargetOf(o, windowID, paneID)
	if !ok {
		return "", fmt.Errorf("no pane %q in window %q", paneID, windowID)
	}
	return runOwned(o, splitWindowArgs(target, dir, cwd, before)...)
}

// KillSessionOf kills the windows one at a time, as KillSession does, and
// checks the owner for each.
func (r *Real) KillSessionOf(o Owner) error {
	out, err := runOwned(o, "list-windows", "-t", exactSession(o.Session), "-F", "#{window_id}")
	if err != nil {
		return err
	}
	for _, id := range ownWindowLast(strings.Fields(out)) {
		if _, err := r.KillWindowOf(o, id); err != nil {
			return err
		}
	}
	// Killing the session's last window ends the session.
	if ok, _ := r.HasSession(o.Session); !ok {
		return nil
	}
	_, err = runOwned(o, "kill-session", "-t", exactSession(o.Session))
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
