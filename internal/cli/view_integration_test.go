//go:build integration

package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/docket"
)

// TestIntegration_TheViewsSessionTakesItsNewName sets up the view on a tmux
// server that runs the view of an earlier version, with a bay's window on
// the right side. The windows and the right side's client stay, and the
// list starts again. The server is the test's own.
func TestIntegration_TheViewsSessionTakesItsNewName(t *testing.T) {
	program, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("no tmux")
	}
	// A socket's path must be short, so the folder is not t.TempDir().
	dir, err := os.MkdirTemp("/tmp", "bayvw-")
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "s")
	run := func(args ...string) (string, error) {
		cmd := exec.Command(program, append([]string{"-u", "-f", "/dev/null", "-S", socket}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "SHELL=/bin/sh", "TERM=xterm-256color"}
		return tmuxOutput(cmd)
	}
	t.Cleanup(func() {
		_, _ = run("kill-server")
		_ = os.RemoveAll(dir)
	})
	tmux := func(args ...string) string {
		t.Helper()
		out, err := run(args...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	tmux("new-session", "-d", "-s", "labs", "-n", "b1", "-x", "160", "-y", "40", "cat")
	bay := tmux("display-message", "-p", "-t", "=labs:b1", "#{window_id}")
	tmux("new-session", "-d", "-s", "_docket-aux", "-n", "record", "cat")
	record := tmux("display-message", "-p", "-t", "=_docket-aux:record", "#{window_id}")
	tmux("link-window", "-s", bay, "-t", "=_docket-aux:")
	list := "sh -c 'exec cat' docket sidebar"
	tmux("new-session", "-d", "-s", "_docket", "-n", "view", "-x", "160", "-y", "40", list)
	tmux("split-window", "-h", "-d", "-t", "=_docket:view", "env -u TMUX "+program+" -S '"+socket+"' attach-session -t '=_docket-aux'")
	clients := func() string { return tmux("list-clients", "-F", "#{client_pid} #{client_session}") }
	for end := time.Now().Add(10 * time.Second); clients() == ""; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the right side's client did not start")
		}
	}
	client, _, _ := strings.Cut(clients(), " ")
	pids := func() []string {
		return strings.Fields(tmux("list-panes", "-t", "=_docket:view", "-F", "#{pane_pid}"))
	}
	before := pids()

	view := &docket.View{Tmux: run, SidebarCommand: list, TmuxCommand: program}
	for range 2 {
		if err := view.Setup(); err != nil {
			t.Fatal(err)
		}
	}

	if got, want := tmux("list-sessions", "-F", "#{session_name}"), "_docket\n_docket-item\nlabs"; got != want {
		t.Errorf("sessions %q, want %q", got, want)
	}
	if got := tmux("display-message", "-p", "-t", "=_docket-item:status", "#{window_id}"); got != record {
		t.Errorf("the status window is %s, want %s, which was named record", got, record)
	}
	if got := tmux("list-windows", "-t", "=_docket-item:", "-F", "#{window_id}"); !strings.Contains(got, bay) {
		t.Errorf("the bay's window is gone from the right side: %s", got)
	}
	if got := clients(); got != client+" _docket-item" {
		t.Errorf("the right side's client: %q, want %s in _docket-item", got, client)
	}
	after := pids()
	if len(before) != 2 || len(after) != 2 || after[0] == before[0] || after[1] != before[1] {
		t.Errorf("panes before %v, after %v; want a new list and the same right side", before, after)
	}
}
