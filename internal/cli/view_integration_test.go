//go:build integration

package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/docket"
)

// privateTmux returns functions that run a command on a tmux server of the
// test's own, and the server's start command.
func privateTmux(t *testing.T) (run func(args ...string) (string, error), tmux func(args ...string) string, client string) {
	t.Helper()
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
	run = func(args ...string) (string, error) {
		cmd := exec.Command(program, append([]string{"-u", "-f", "/dev/null", "-S", socket}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "SHELL=/bin/sh", "TERM=xterm-256color"}
		return tmuxOutput(cmd)
	}
	t.Cleanup(func() {
		_, _ = run("kill-server")
		_ = os.RemoveAll(dir)
	})
	tmux = func(args ...string) string {
		t.Helper()
		out, err := run(args...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	return run, tmux, "env -u TMUX " + program + " -u -S '" + socket + "'"
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%s did not happen", what)
		}
	}
}

// TestIntegration_TheViewsSessionTakesItsNewName sets up the view on a tmux
// server that runs the view of an earlier version, with a bay's window on
// the right side. The windows and the right side's client stay, and the
// list starts again. The server is the test's own.
func TestIntegration_TheViewsSessionTakesItsNewName(t *testing.T) {
	run, tmux, attach := privateTmux(t)
	tmux("new-session", "-d", "-s", "labs", "-n", "b1", "-x", "160", "-y", "40", "cat")
	bay := tmux("display-message", "-p", "-t", "=labs:b1", "#{window_id}")
	tmux("new-session", "-d", "-s", "_docket-aux", "-n", "record", "cat")
	record := tmux("display-message", "-p", "-t", "=_docket-aux:record", "#{window_id}")
	tmux("link-window", "-s", bay, "-t", "=_docket-aux:")
	list := "sh -c 'exec cat' docket sidebar"
	tmux("new-session", "-d", "-s", "_docket", "-n", "view", "-x", "160", "-y", "40", list)
	tmux("split-window", "-h", "-d", "-t", "=_docket:view", attach+" attach-session -t '=_docket-aux'")
	clients := func() string { return tmux("list-clients", "-F", "#{client_pid} #{client_session}") }
	waitFor(t, "the start of the right side's client", func() bool { return clients() != "" })
	client, _, _ := strings.Cut(clients(), " ")
	pids := func() []string {
		return strings.Fields(tmux("list-panes", "-t", "=_docket:view", "-F", "#{pane_pid}"))
	}
	before := pids()

	for _, table := range []string{"docket-aux", "docket-aux-prefix"} {
		tmux("bind-key", "-T", table, "x", "display-message", "old")
	}
	view := &docket.View{Tmux: run, SidebarCommand: list, TmuxCommand: "tmux"}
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
	if keys := tmux("list-keys"); strings.Contains(keys, "docket-aux") {
		t.Errorf("the old key tables still have keys: %s", keys)
	}
}

// TestIntegration_AnOldSessionStaysWhenItsNewNameIsInUse sets up the view
// where both the old and the new session exist and the new one has no status
// window. The old session keeps its name and all of its windows' names.
func TestIntegration_AnOldSessionStaysWhenItsNewNameIsInUse(t *testing.T) {
	run, tmux, _ := privateTmux(t)
	tmux("new-session", "-d", "-s", "_docket-aux", "-n", "record", "-x", "160", "-y", "40", "cat")
	tmux("new-window", "-d", "-t", "=_docket-aux:", "-n", "other", "cat")
	tmux("new-session", "-d", "-s", "_docket-item", "-n", "b1", "-x", "160", "-y", "40", "cat")
	view := &docket.View{Tmux: run, SidebarCommand: "sh -c 'exec cat' docket sidebar", TmuxCommand: "tmux"}
	for range 2 {
		if err := view.Setup(); err != nil {
			t.Fatal(err)
		}
	}
	for session, want := range map[string]string{"_docket-aux": "record\nother", "_docket-item": "b1\nstatus"} {
		if got := tmux("list-windows", "-t", "="+session, "-F", "#{window_name}"); got != want {
			t.Errorf("windows of %s: %q, want %q", session, got, want)
		}
	}
}

// TestIntegration_ADoubleClickReachesTheListAsTwoPresses clicks twice in the
// view's left pane, through a terminal attached to it, and reads what tmux
// passes on to the program there.
func TestIntegration_ADoubleClickReachesTheListAsTwoPresses(t *testing.T) {
	run, tmux, attach := privateTmux(t)
	got := filepath.Join(t.TempDir(), "got")
	list := "sh -c 'stty raw -echo; printf \"\\033[?1000h\\033[?1006h\"; exec cat >" + got + "' docket sidebar"
	view := &docket.View{Tmux: run, SidebarCommand: list, TmuxCommand: "tmux"}
	tmux("new-session", "-d", "-s", "outer", "-x", "160", "-y", "40", "cat")
	if err := view.Setup(); err != nil {
		t.Fatal(err)
	}
	tmux("set-option", "-g", "mouse", "on")
	tmux("respawn-pane", "-k", "-t", "=outer:", attach+" attach-session -t '=_docket'")
	waitFor(t, "the list asking for the mouse", func() bool {
		return tmux("list-clients", "-t", "=_docket", "-F", "x") != "" &&
			tmux("display-message", "-p", "-t", "=_docket:.{left}", "#{mouse_any_flag}") == "1"
	})
	click := "\x1b[<0;5;3M\x1b[<0;5;3m"
	tmux("send-keys", "-l", "-t", "=outer:", click)
	time.Sleep(100 * time.Millisecond)
	tmux("send-keys", "-l", "-t", "=outer:", click)
	// tmux waits for a third press before it is done with the second.
	time.Sleep(time.Second)
	out, err := os.ReadFile(got)
	if err != nil {
		t.Fatal(err)
	}
	names, _ := docket.ParseKeys(string(out))
	var clicks docket.DoubleClicks
	var presses []string
	for _, name := range names {
		if name = clicks.Name(name, time.Now()); strings.HasPrefix(name, "click:") || strings.HasPrefix(name, "double:") {
			presses = append(presses, name)
		}
	}
	if got := strings.Join(presses, " "); got != "click:2:4 double:2:4" {
		t.Errorf("presses %q from %q", got, out)
	}
}

// TestIntegration_TheHeaderShowsTabsAndTakesAClick draws the header in a
// terminal, and clicks on its second tab. The list gets F12, T and b.
func TestIntegration_TheHeaderShowsTabsAndTakesAClick(t *testing.T) {
	run, tmux, attach := privateTmux(t)
	const list = "sh -c 'exec cat' docket sidebar"
	tmux("new-session", "-d", "-s", "labs", "-n", "b1", "-x", "120", "-y", "20", "cat")
	tmux("set-option", "-g", "mouse", "on")
	view := &docket.View{Tmux: run, SidebarCommand: list, TmuxCommand: "tmux -u"}
	if err := view.Setup(); err != nil {
		t.Fatal(err)
	}
	// The terminal the person uses is a window of the same server.
	tmux("new-session", "-d", "-s", "terminal", "-x", "120", "-y", "20", attach+" attach-session -t =_docket")
	waitFor(t, "the start of both clients", func() bool {
		return len(strings.Fields(tmux("list-clients", "-F", "#{client_pid}"))) == 2
	})
	waitFor(t, "the view's size", func() bool { return tmux("display-message", "-p", "-t", "=_docket:view", "#{window_width}") == "120" })
	h := docket.Header{Item: "item", Branch: "a#b-100%", PR: "494", Tabs: []docket.HeaderTab{{Name: "labs", Shown: true}, {Name: "notes", Waits: true}}}
	if err := view.SetHeader(h); err != nil {
		t.Fatal(err)
	}
	// A second setup, as when 'bay docket view' is run again, keeps the
	// header, and drawing the same header again changes nothing.
	if err := view.Setup(); err != nil {
		t.Fatal(err)
	}
	drew := 0
	view.Tmux = func(args ...string) (string, error) {
		if args[0] == "set-option" {
			drew++
		}
		return run(args...)
	}
	if err := view.SetHeader(h); err != nil || drew != 0 {
		t.Errorf("the same header was drawn %d times more: %v", drew, err)
	}
	first := func() string {
		out, err := run("capture-pane", "-p", "-t", "=_docket:view.{right}")
		if err != nil {
			t.Fatal(err)
		}
		line, _, _ := strings.Cut(out, "\n")
		return line
	}
	waitFor(t, "the header", func() bool { return strings.Contains(first(), "labs") })
	if got := strings.Join(strings.Fields(first()), " "); got != "item labs notes ▶ a#b-100% #494" {
		t.Errorf("the header is %q", got)
	}
	left := tmux("display-message", "-p", "-t", "=_docket:view.{right}", "#{pane_left}")
	offset, _ := strconv.Atoi(left)
	// click presses the column so many before the text.
	click := func(text string, before int) {
		at := offset + len([]rune(first()[:strings.Index(first(), text)])) - before + 1
		tmux("send-keys", "-t", "terminal:", "-l", fmt.Sprintf("\x1b[<0;%d;1M\x1b[<0;%d;1m", at, at))
	}
	got := func() string { return tmux("capture-pane", "-p", "-t", "=_docket:view.{left}") }
	click("item", 0)
	click("notes", 1)
	click("labs", 1)
	click("notes", 0)
	waitFor(t, "the clicks", func() bool { return strings.Count(got(), "T") >= 3 })
	if keys := strings.ReplaceAll(got(), "^[[24~", ""); keys != "TbTaTb" {
		t.Errorf("the list got %q, want TbTaTb", keys)
	}
}
