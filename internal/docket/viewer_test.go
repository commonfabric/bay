package docket

import (
	"fmt"
	"strings"
	"testing"
)

// clientTmux answers the reads KeepViewer and OuterClient make: the right
// pane's tty, the attached clients with their sessions, and the current
// client. It records the commands that change a client.
type clientTmux struct {
	viewerTTY string // the right pane's tty; "" when there is no right pane
	current   string // the tty tmux takes as the current client
	sessions  map[string]string
	calls     []string
}

func (c *clientTmux) run(args ...string) (string, error) {
	switch args[0] {
	case "display-message":
		switch args[len(args)-1] {
		case "#{pane_tty}":
			if c.viewerTTY == "" {
				return "", fmt.Errorf("can't find pane")
			}
			return c.viewerTTY + "\n", nil
		case "#{client_tty}":
			return c.current + "\n", nil
		}
	case "list-clients":
		out := ""
		for tty, session := range c.sessions {
			if args[len(args)-1] == "#{client_tty}" {
				out += tty + "\n"
			} else {
				out += tty + "\t" + session + "\n"
			}
		}
		return out, nil
	case "switch-client":
		c.calls = append(c.calls, strings.Join(args, " "))
		c.sessions[args[2]] = strings.Trim(args[4], "=:")
	}
	return "", nil
}

func TestKeepViewerMovesTheRightSideBackToItsSession(t *testing.T) {
	c := &clientTmux{viewerTTY: "/dev/ttys9", sessions: map[string]string{
		"/dev/ttys9": ViewSession, "/dev/ttys1": ViewSession,
	}}
	v := &View{Tmux: c.run}
	moved, err := v.KeepViewer()
	if err != nil {
		t.Fatal(err)
	}
	if moved != ViewSession {
		t.Errorf("KeepViewer reported %q, want %q", moved, ViewSession)
	}
	if len(c.calls) != 1 || c.calls[0] != "switch-client -c /dev/ttys9 -t "+itemTarget {
		t.Errorf("calls = %v, want only the right pane's client moved", c.calls)
	}
	if c.sessions["/dev/ttys1"] != ViewSession {
		t.Errorf("the person's own client was moved")
	}

	// Once it is back, nothing more is done.
	c.calls = nil
	if moved, _ := v.KeepViewer(); moved != "" || len(c.calls) != 0 {
		t.Errorf("second call moved %q: %v", moved, c.calls)
	}
}

func TestKeepViewerDoesNothingWithoutARightPane(t *testing.T) {
	c := &clientTmux{sessions: map[string]string{"/dev/ttys1": "bay"}}
	v := &View{Tmux: c.run}
	if moved, err := v.KeepViewer(); moved != "" || err != nil || len(c.calls) != 0 {
		t.Errorf("KeepViewer = %q, %v; calls %v", moved, err, c.calls)
	}
}

func TestOuterClientRefusesTheRightSide(t *testing.T) {
	sessions := map[string]string{"/dev/ttys9": ItemSession, "/dev/ttys1": ViewSession}
	c := &clientTmux{viewerTTY: "/dev/ttys9", current: "/dev/ttys9", sessions: sessions}
	v := &View{Tmux: c.run}
	if tty, err := v.OuterClient(); err == nil {
		t.Errorf("OuterClient = %q, want an error for the right pane's client", tty)
	}
	c.current = "/dev/ttys1"
	if tty, err := v.OuterClient(); err != nil || tty != "/dev/ttys1" {
		t.Errorf("OuterClient = %q, %v; want /dev/ttys1", tty, err)
	}
	c.current = ""
	if _, err := v.OuterClient(); err == nil {
		t.Errorf("OuterClient with no current client: want an error")
	}
}
