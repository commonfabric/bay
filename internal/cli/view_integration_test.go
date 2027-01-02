//go:build integration

package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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

// TestIntegration_AMoveTakesTwoTmuxCommands shows bays' windows and a status
// page, counts the calls of tmux, and compares the outcome with that of the
// longer way, which a part of the view that is missing makes the view take.
func TestIntegration_AMoveTakesTwoTmuxCommands(t *testing.T) {
	run, tmux, attach := privateTmux(t)
	tmux("new-session", "-d", "-s", "labs", "-n", "home", "-x", "120", "-y", "20", "cat")
	windows := map[string]string{}
	for _, name := range []string{"b1", "b2"} {
		windows["labs/"+name] = tmux("new-window", "-d", "-P", "-F", "#{window_id}", "-t", "=labs:", "-n", name, "cat")
	}
	view := &docket.View{
		Tmux: run, SidebarCommand: "sh -c 'exec cat' docket sidebar", TmuxCommand: "tmux -u",
		BayWindow:     func(ref string) (string, bool) { id, ok := windows[ref]; return id, ok },
		BayDir:        func(ref string) (string, bool) { return "/tmp/" + ref + ";", true },
		StatusCommand: func(item string) string { return "echo page of " + item + "; exec cat" },
		HeaderFor: func(row docket.Row, tab string) docket.Header {
			return docket.Header{Item: row.Name, Tabs: []docket.HeaderTab{{Name: "tab " + tab, Shown: true}}}
		},
	}
	if err := view.Setup(); err != nil {
		t.Fatal(err)
	}
	tmux("new-session", "-d", "-s", "terminal", "-x", "120", "-y", "20", attach+" attach-session -t =_docket")
	waitFor(t, "the start of both clients", func() bool {
		return len(strings.Fields(tmux("list-clients", "-F", "#{client_pid}"))) == 2
	})
	calls := 0
	view.Tmux = func(args ...string) (string, error) { calls++; return run(args...) }
	show := func(what string, row docket.Row, window string, quick bool) {
		t.Helper()
		calls = 0
		if note, err := view.Show(row, false); err != nil || note != "" {
			t.Fatalf("%s: %q %v", what, note, err)
		}
		if quick != (calls == 2) {
			t.Errorf("%s took %d calls of tmux", what, calls)
		}
		status := tmux("display-message", "-p", "-t", "=_docket-item:status", "#{window_id}")
		if window == "" {
			window = status
		}
		for _, line := range strings.Split(tmux("list-windows", "-t", "=_docket-item:", "-F", "#{window_id} #{window_active}"), "\n") {
			id, active, _ := strings.Cut(line, " ")
			if (id == window) != (active == "1") || (id != window && id != status) {
				t.Errorf("%s: the right side has window %s, shown %s; want %s shown", what, id, active, window)
			}
		}
		if quick {
			if got := tmux("show-options", "-qv", "-t", "=_docket-item:", "status-format[0]"); !strings.Contains(got, row.Name) || !strings.Contains(got, "tab "+view.Tab()) {
				t.Errorf("%s: the header is %q", what, got)
			}
		}
		dir := ""
		if tab := view.Tab(); tab != "" {
			dir = "/tmp/" + tab + ";"
		}
		if got := tmux("show-options", "-gqv", "@docket-bay-dir"); got != dir {
			t.Errorf("%s: the folder is %q, want %q", what, got, dir)
		}
	}
	one, two := docket.Row{Name: "one", Bays: []string{"labs/b1"}}, docket.Row{Name: "two", Bays: []string{"labs/b2"}}
	show("the first bay", one, windows["labs/b1"], true)
	tmux("set-option", "-w", "-t", windows["labs/b2"], "@bay-waiting", "1")
	tmux("set-option", "-p", "-t", windows["labs/b2"], "@bay-waiting", "1")
	show("another bay", two, windows["labs/b2"], true)
	for _, scope := range []string{"-wqv", "-pqv"} {
		if got := tmux("show-options", scope, "-t", windows["labs/b2"], "@bay-waiting"); got != "" {
			t.Errorf("the window shown still has the mark %q", got)
		}
	}
	show("the same bay again", two, windows["labs/b2"], true)
	show("an item with no bay", docket.Row{Name: "three"}, "", true)
	waitFor(t, "the page", func() bool {
		return strings.Contains(tmux("capture-pane", "-p", "-t", "=_docket-item:status"), "page of three")
	})
	// Without its status window the view is repaired first.
	tmux("kill-window", "-t", "=_docket-item:status")
	show("a bay, with no status window", one, windows["labs/b1"], false)
	show("a bay after the repair", two, windows["labs/b2"], true)
	// A window that only the view holds stays in it, and keeps running.
	tmux("unlink-window", "-t", "=labs:"+windows["labs/b2"])
	if note, err := view.Show(one, false); err != nil || !strings.Contains(note, "held only by the view") {
		t.Errorf("leaving a window that only the view holds: %q %v", note, err)
	}
	if got := tmux("list-windows", "-t", "=_docket-item:", "-F", "#{window_id}"); !strings.Contains(got, windows["labs/b2"]) {
		t.Errorf("the window is gone: %s", got)
	}
}

// TestIntegration_TheListIsToldOfEachClose sends the signs of two closes at
// once to a list that takes them, and takes one back.
func TestIntegration_TheListIsToldOfEachClose(t *testing.T) {
	run, tmux, _ := privateTmux(t)
	view := &docket.View{Tmux: run, SidebarCommand: "sh -c 'exec cat' docket sidebar", TmuxCommand: "tmux"}
	tmux("new-session", "-d", "-s", "outer", "cat")
	if err := view.Setup(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX", tmux("display-message", "-p", "#{socket_path}")+",1,0")
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	list := "=_docket:view.{left}"
	pane := tmux("display-message", "-p", "-t", list, "#{pane_id}")
	drawn := func() int { return strings.Count(tmux("capture-pane", "-p", "-t", list), "X") }

	tellListClosing("labs/b1", true)
	if got := tabsClosing(run); len(got) != 0 || drawn() != 0 {
		t.Fatalf("a list that does not take closes was told: %v, %d", got, drawn())
	}
	tmux("set-option", "-g", closingOption+"labs/b9", "1")
	takeClosing(run, tmux("split-window", "-d", "-P", "-F", "#{pane_id}", "-t", "=outer:", "cat"))()
	if got := tabsClosing(run); !slices.Equal(got, []string{"labs/b9"}) {
		t.Errorf("a list outside the view left %v", got)
	}
	takeClosing(run, pane)
	tmux("respawn-pane", "-k", "-t", pane, "sh -c 'exec cat' docket sidebar")
	tellListClosing("labs/b1", true)
	if got := tabsClosing(run); len(got) != 0 || drawn() != 0 {
		t.Fatalf("a list that took the place of a killed one was told: %v, %d", got, drawn())
	}
	tmux("set-option", "-g", closingOption+"labs/b9", "1")
	end := takeClosing(run, pane)
	tellListClosing("labs/b1", true)
	tellListClosing("loom/b2.x", true)
	if got := tabsClosing(run); !slices.Equal(got, []string{"labs/b1", "loom/b2.x"}) {
		t.Errorf("closing %v", got)
	}
	tellListClosing("labs/b1", false)
	if got := tabsClosing(run); !slices.Equal(got, []string{"loom/b2.x"}) {
		t.Errorf("closing %v after one was taken back", got)
	}
	waitFor(t, "the signs", func() bool { return drawn() == 3 })
	// A list that ends leaves what the next list in its pane has said.
	taken := func() string { return tmux("display-message", "-p", "-t", pane, "#{"+listTakesOption+"}") }
	mine, next := taken(), "1 "+strconv.Itoa(os.Getppid())
	tmux("set-option", "-p", "-t", pane, listTakesOption, next)
	if end(); taken() != next {
		t.Errorf("the next list's option is %q, want %q", taken(), next)
	}
	tmux("set-option", "-p", "-t", pane, listTakesOption, mine)
	if end(); taken() != "" {
		t.Errorf("the list left its option, %q", taken())
	}
	tellListClosing("labs/b3", true)
	if got := tabsClosing(run); !slices.Equal(got, []string{"loom/b2.x"}) || drawn() != 3 {
		t.Errorf("closing %v after the list ended", got)
	}
}

// TestIntegration_SetupRestartsAListOfAnotherBuild sets up the view beside
// lists of this build and of others. The keys that Setup binds are for a list
// of its own build.
func TestIntegration_SetupRestartsAListOfAnotherBuild(t *testing.T) {
	run, tmux, _ := privateTmux(t)
	tmux("new-session", "-d", "-s", "labs", "cat")
	// tmux prints each of these characters in its own way.
	command := "sh -c 'exec cat' '$x \"a\\b\" #c' docket sidebar"
	list := command
	setup := func(build string) *docket.View {
		t.Helper()
		view := &docket.View{
			Tmux: run, SidebarCommand: list, TmuxCommand: "tmux",
			Build: func() string { return build },
		}
		if err := view.Setup(); err != nil {
			t.Fatal(err)
		}
		return view
	}
	running := func() (pane, pid string) {
		pane, pid, _ = strings.Cut(tmux("display-message", "-p", "-t", "=_docket:view.{left}", "#{pane_id} #{pane_pid}"), " ")
		return pane, pid
	}
	first := setup("one")
	pane, started := running()
	first.MarkBuild(pane)
	step := func(what, build string, restarts bool) {
		t.Helper()
		_, before := running()
		view := setup(build)
		now, after := running()
		if now != pane || (after != before) != restarts {
			t.Errorf("%s: pane %s had %s and pane %s has %s; restarts should be %v", what, pane, before, now, after, restarts)
		}
		if view.Notice == "" {
			view.MarkBuild(now)
		}
	}
	if _, pid := running(); pid != started {
		t.Fatalf("the list %s is now %s", started, pid)
	}
	step("the same build", "one", false)
	step("a build that is not known", "", false)
	step("another build", "two", true)
	step("the same build again", "two", false)
	tmux("respawn-pane", "-k", "-t", pane, command)
	step("a list that does not name its build, in the pane of one that did", "two", true)
	first.MarkBusy(pane, "closing #1 100%")
	step("a busy list", "three", false)
	if view := setup("three"); !strings.Contains(view.Notice, "closing #1 100%") {
		t.Errorf("notice %q", view.Notice)
	}
	first.MarkBuild(pane)
	first.MarkBusy(pane, "")
	list = "sh -c 'exec cat' other docket sidebar"
	step("a list of another program", "three", false)
	list = command
	step("a list that is no longer busy", "three", true)
}
