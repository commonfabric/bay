package tmux

import (
	"os"
	"os/exec"
	"strings"
)

// OnScreenPanes returns the panes that a client shows now: each pane of a
// window that is current in an attached session. It is nil
// when tmux cannot be asked.
func OnScreenPanes() map[string]bool {
	out, err := exec.Command("tmux", "list-panes", "-a", "-F", "#{pane_id} #{session_attached} #{window_active}").Output()
	if err != nil {
		return nil
	}
	res := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[1] != "0" && fields[2] == "1" {
			res[fields[0]] = true
		}
	}
	return res
}

// Attach attaches this process's terminal to target, and returns when the
// client detaches.
func Attach(target string) error {
	attach := exec.Command("tmux", CommandLine([]string{"attach-session", "-t", target})...)
	attach.Stdin, attach.Stdout, attach.Stderr = os.Stdin, os.Stdout, os.Stderr
	return attach.Run()
}
