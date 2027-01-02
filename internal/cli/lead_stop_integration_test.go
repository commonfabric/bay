//go:build integration

// This test stops and resumes the lead of an area in a real tmux. It cannot
// reach the user's tmux, bay, docket or Claude: the first tmux on PATH is a
// script that adds a socket in the test's own folder to every command, HOME
// and the folders bay and docket use are in that folder, and claude is this
// test program, which init turns into a stand-in.

package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/manifest/manifesttest"
)

func init() {
	if filepath.Base(os.Args[0]) == "claude" {
		standInClaude()
	}
}

// standInClaude does what bay looks at in Claude Code: it writes the file of
// its process and its conversation, runs docket follow in a shell of its own
// process group, and draws an empty input box. Its last turn ended 40 minutes
// ago.
func standInClaude() {
	home := os.Getenv("HOME")
	if os.Getenv("TMUX_PANE") == "" {
		// Bay runs it for something else than a session.
		f, err := os.OpenFile(home+"/other-runs", os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err == nil {
			fmt.Fprintf(f, "%q\n", os.Args[1:])
		}
		os.Exit(1)
	}
	id := "conversation-1"
	if i := slices.Index(os.Args, "--resume"); i >= 0 {
		id = os.Args[i+1]
	}
	check := func(err error) {
		if err != nil {
			fmt.Println(err)
			time.Sleep(time.Minute)
			os.Exit(1)
		}
	}
	follow := exec.Command("/bin/sh", "-c", ": /x/shell-snapshots/a.sh; "+home+"/../bin/docket follow loom; true")
	follow.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	check(follow.Start())
	check(os.WriteFile(fmt.Sprintf("%s/follow-%d", home, follow.Process.Pid), nil, 0o644))
	width, err := exec.Command(home+"/../bin/tmux", "display-message", "-p", "-t", os.Getenv("TMUX_PANE"), "#{pane_width}").Output()
	check(err)
	var n int
	_, err = fmt.Sscan(string(width), &n)
	check(err)
	rule := strings.Repeat("─", n)
	fmt.Print("\x1b[?2004h\x1b[2J\x1b[H", rule, "\r\n❯ \r\n", rule, "\r\n  ready\r\n")
	check(os.MkdirAll(home+"/.claude/sessions", 0o755))
	check(os.MkdirAll(home+"/.claude/projects/p", 0o755))
	line, _ := json.Marshal(map[string]any{"content": os.Args[len(os.Args)-1], "timestamp": time.Now().UTC().Format(time.RFC3339Nano)})
	check(os.WriteFile(home+"/.claude/projects/p/"+id+".jsonl", append(line, '\n'), 0o644))
	rec, _ := json.Marshal(map[string]any{"pid": os.Getpid(), "sessionId": id, "status": "shell",
		"statusUpdatedAt": time.Now().Add(-40 * time.Minute).UnixMilli()})
	check(os.WriteFile(fmt.Sprintf("%s/.claude/sessions/%d.json", home, os.Getpid()), rec, 0o644))
	args, _ := json.Marshal(os.Args[1:])
	check(os.WriteFile(fmt.Sprintf("%s/started-%d", home, os.Getpid()), args, 0o644))
	for {
		time.Sleep(time.Hour)
	}
}

func TestIntegration_AnIdleLeadIsStoppedAndResumed(t *testing.T) {
	program, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("no tmux")
	}
	// A socket's path must be short, so the folder is not t.TempDir(). bay
	// compares real paths.
	made, err := os.MkdirTemp("/tmp", "baylead-")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.EvalSymlinks(made)
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "s")
	t.Cleanup(func() {
		_ = exec.Command(program, "-S", socket, "kill-server").Run()
		names, _ := filepath.Glob(filepath.Join(dir, "home", "follow-*"))
		for _, name := range names {
			var pid int
			if _, err := fmt.Sscanf(filepath.Base(name), "follow-%d", &pid); err == nil && pid > 1 {
				_ = syscall.Kill(-pid, syscall.SIGKILL)
			}
		}
		_ = os.RemoveAll(dir)
	})
	write := func(name, text string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// A tmux without bracket_paste_flag gives nothing for it, and bay then
	// keeps the lead. There the script says that the stand-in takes pastes.
	write("bin/tmux", fmt.Sprintf("#!/bin/sh\ncase \"$*\" in *bracket_paste_flag*) %[1]s -S %[2]s \"$@\" | sed 's/^\\([01]\\)  /\\1 1 /'; exit;; esac\n"+
		"exec %[1]s -f /dev/null -S %[2]s \"$@\"\n", program, socket))
	write("bin/docket", "#!/bin/sh\nif [ \"$1\" = missed ]; then cat "+dir+"/news; exit; fi\n[ \"$1\" = follow ] || exit 0\nsleep 300\n")
	write("news", "")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	write("bin/claude", string(data))
	write("config/bay/config.toml", "default_agent = \"claude\"\n[agents.claude]\ncommand = \""+dir+"/bin/claude\"\n[recover]\ngate = [\"true\"]\n")
	write("home/.config/agent-instructions/area-session.md", "Lead the area.\n")
	setArea := func(keep bool) {
		write("docket/items/loom/item.json", fmt.Sprintf(`{"name":"loom","title":"Loom","kind":"area","status":"open","level":"front",`+
			`"created":"2026-12-01T10:00:00","keep_running":%v}`, keep))
	}
	for k, v := range map[string]string{
		"PATH": filepath.Join(dir, "bin") + ":" + os.Getenv("PATH"), "HOME": filepath.Join(dir, "home"), "SHELL": "/bin/sh", "ENV": "",
		"TMUX": "", "TMUX_PANE": "", "TMUX_TMPDIR": dir, "XDG_DATA_HOME": filepath.Join(dir, "data"),
		"XDG_CONFIG_HOME": filepath.Join(dir, "config"), "DOCKET_STATE": filepath.Join(dir, "docket"), "BAY_NO_MONITOR_AUTOSTART": "1",
		"CLAUDE_CONFIG_DIR": "", "GIT_CONFIG_GLOBAL": "/dev/null",
	} {
		t.Setenv(k, v)
	}
	upstream, repo := filepath.Join(dir, "upstream"), filepath.Join(dir, "repo")
	for _, args := range [][]string{{"init", "-q", "-b", "main", upstream},
		{"-C", upstream, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "first"},
		{"clone", "-q", upstream, repo}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	mf := manifest.New()
	mf.Docks = []manifest.Dock{{Name: "lab", Path: repo}}
	path := bayPaths().ManifestFile
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := manifesttest.Save(path, mf); err != nil {
		t.Fatal(err)
	}
	eng, err := newEngine()
	if err != nil {
		t.Fatal(err)
	}
	setArea(true)
	if _, err := eng.BayNew(engine.BayNewOptions{Dock: "lab", Agent: "claude", Item: "loom"}); err != nil {
		t.Fatal(err)
	}
	theBay := func() *manifest.Bay {
		t.Helper()
		m, err := eng.LoadManifest()
		if err != nil {
			t.Fatal(err)
		}
		for i := range m.FindDock("lab").Bays {
			if b := &m.FindDock("lab").Bays[i]; !manifest.IsHomeBay(b) {
				return b
			}
		}
		t.Fatal("no bay")
		return nil
	}
	bayID := theBay().ID
	// started waits for the next start and returns its process and
	// arguments.
	var follows []int // the shells in which the leads run docket follow
	seen := map[string]bool{}
	started := func() (pid int, args []string) {
		t.Helper()
		for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			names, _ := filepath.Glob(filepath.Join(dir, "home", "started-*"))
			for _, name := range names {
				data, err := os.ReadFile(name)
				if seen[name] || err != nil || json.Unmarshal(data, &args) != nil {
					continue
				}
				seen[name] = true
				_, _ = fmt.Sscanf(filepath.Base(name), "started-%d", &pid)
				procs, err := commandProcs()
				if err != nil {
					t.Fatal(err)
				}
				for _, p := range procs {
					if p.PPID == pid && strings.Contains(p.Command, "/shell-snapshots/") {
						follows = append(follows, p.PID)
					}
				}
				return pid, args
			}
		}
		out, _ := exec.Command("tmux", "list-panes", "-a", "-F", "#{pane_id} #{pane_current_command}").CombinedOutput()
		t.Fatalf("the stand-in did not start; panes:\n%s", out)
		return 0, nil
	}
	ends := func(what string, pid int) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); processRunning(pid); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%s still runs", what)
			}
		}
	}

	lead, _ := started()
	if len(follows) != 1 {
		other, _ := os.ReadFile(filepath.Join(dir, "home", "other-runs"))
		t.Fatalf("the lead, process %d, runs %d commands; it runs: %v; other runs of it:\n%s", lead, len(follows), processRunning(lead), other)
	}
	if err := runStopLeads(time.Now()); err != nil || !processRunning(lead) {
		t.Fatalf("a lead that is kept: %v, runs %v", err, processRunning(lead))
	}

	setArea(false)
	pane := theBay().Surfaces[0].Tmux.PaneID
	// A person looks at the lead's window in a terminal of another tmux.
	other := func(args ...string) {
		t.Helper()
		if out, err := exec.Command(program, append([]string{"-f", "/dev/null", "-S", socket + "2"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("tmux %v: %v: %s", args, err, out)
		}
	}
	shown := func(want bool) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			if got, err := windowShown(realTmux, pane); err == nil && got == want {
				return
			} else if time.Now().After(end) {
				t.Fatalf("the lead's window is shown: %v, %v; want %v", got, err, want)
			}
		}
	}
	name, err := exec.Command("tmux", "display-message", "-p", "-t", pane, "#{session_name}").Output()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = exec.Command(program, "-S", socket+"2", "kill-server").Run() })
	other("new-session", "-d", "-s", "person", fmt.Sprintf("env -u TMUX TERM=xterm %s -S %s attach-session -t '=%s'", program, socket, strings.TrimSpace(string(name))))
	shown(true)
	if err := runStopLeads(time.Now()); err != nil || !processRunning(lead) || theBay().StoppedLead != nil {
		t.Fatalf("a lead that a terminal shows: %v, runs %v, %+v", err, processRunning(lead), theBay().StoppedLead)
	}
	other("kill-server")
	shown(false)
	f, _, err := readLead(eng, "loom")
	if err != nil || f == nil {
		t.Fatalf("the lead's facts: %+v, %v", f, err)
	}
	if why := keepsLead(*f, time.Now()); why != "" {
		t.Fatalf("an idle lead is kept: %s; its facts: %+v", why, *f)
	}
	if err := runStopLeads(time.Now()); err != nil {
		t.Fatal(err)
	}
	ends("the lead", lead)
	ends("its docket follow", follows[0])
	b := theBay()
	if len(b.Surfaces) != 1 || b.Surfaces[0].Type != manifest.SurfaceTypeShell || b.Surfaces[0].Tmux.PaneID != pane || b.StoppedLead == nil {
		t.Fatalf("after the stop the bay has %+v", b.Surfaces)
	}
	screen := ""
	for end := time.Now().Add(10 * time.Second); !strings.Contains(screen, "had nothing to do") && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		out, err := exec.Command("tmux", "capture-pane", "-p", "-t", pane).Output()
		if err != nil {
			t.Fatalf("the pane is gone: %v", err)
		}
		screen = string(out)
	}
	if !strings.Contains(screen, "had nothing to do") {
		t.Errorf("the pane shows:\n%s", screen)
	}
	if err := errors.Join(runWakeLeads(), runStopLeads(time.Now())); err != nil {
		t.Errorf("with no lead and no news: %v", err)
	}
	if s, err := findAreaSession("loom"); err != nil || s.Pane != "" || s.Ref != "lab/"+bayID {
		t.Errorf("a stopped area's session is %+v, %v", s, err)
	}

	if err := startLead("lab/"+bayID, "go on"); err != nil {
		t.Fatal(err)
	}
	next, args := started()
	if i := slices.Index(args, "--resume"); i < 0 || args[i+1] != "conversation-1" || args[len(args)-1] != "go on" {
		t.Errorf("the lead was started with %q", args)
	}
	b = theBay()
	if len(b.Surfaces) != 1 || b.Surfaces[0].Type != manifest.SurfaceTypeAgent || b.Surfaces[0].Tmux.PaneID != pane || b.Surfaces[0].Name != "agent" {
		t.Errorf("after the start the bay has %+v", b.Surfaces)
	}
	if err := runWakeLeads(); err != nil || theBay().StoppedLead != nil {
		t.Errorf("a lead that runs again: %v, %+v", err, theBay().StoppedLead)
	}
	if s, err := findAreaSession("loom"); err != nil || s.PID != next || s.Conversation != "conversation-1" {
		t.Errorf("the area's session is %+v, %v; want process %d", s, err, next)
	}

	// bay start, which S in the docket list runs, does the same, and then
	// names the pane in which the lead runs.
	if err := runStopLeads(time.Now()); err != nil {
		t.Fatal(err)
	}
	ends("the lead", next)
	start := func() string {
		t.Helper()
		var out strings.Builder
		s, err := newStarter(&out)
		if err != nil {
			t.Fatal(err)
		}
		item, ref, err := s.ownBay("loom")
		if err != nil {
			t.Fatal(err)
		}
		if err := s.lead(item, ref, ""); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if out := start(); out != "Started an agent on loom in lab/"+bayID+".\n" || theBay().StoppedLead != nil {
		t.Errorf("bay start says %q, and the bay has %+v", out, theBay().StoppedLead)
	}
	next, args = started()
	if i := slices.Index(args, "--resume"); i < 0 || args[i+1] != "conversation-1" || !strings.Contains(args[len(args)-1], "docket area loom") {
		t.Errorf("bay start started the lead with %q", args)
	}
	if out := start(); out != "The lead of loom runs in lab/"+bayID+", pane "+pane+".\n" {
		t.Errorf("bay start of a lead that runs says %q", out)
	}

	if err := runStopLeads(time.Now()); err != nil {
		t.Fatal(err)
	}
	ends("the lead", next)
	write("news", "docket: loom q1 was answered.\n")
	if err := runWakeLeads(); err == nil || theBay().StoppedLead == nil {
		t.Errorf("with no login known to have quota: %v, %+v", err, theBay().StoppedLead)
	}
	woken := make(chan error, 1)
	go func() {
		err := wakeLeads(eng, func() error { return nil })
		if err != nil {
			t.Logf("the wake: %v", err)
		}
		woken <- err
	}()
	last, args := started()
	if err := <-woken; err != nil {
		t.Errorf("the wake: %v", err)
	}
	if got := args[len(args)-1]; !strings.Contains(got, "loom q1 was answered") || !slices.Contains(args, "--resume") {
		t.Errorf("the news started the lead with %q", args)
	}
	if b = theBay(); len(b.Surfaces) != 1 || b.Surfaces[0].Tmux.PaneID != pane || b.StoppedLead != nil || !processRunning(last) {
		t.Errorf("after the wake the bay has %+v, %+v", b.Surfaces, b.StoppedLead)
	}

	// The pane is closed while the lead is stopped. The bay stays, and the
	// next news starts the lead in a new pane.
	if err := runStopLeads(time.Now()); err != nil {
		t.Fatal(err)
	}
	ends("the lead", last)
	session, err := exec.Command("tmux", "display-message", "-p", "-t", pane, "#{session_id}").Output()
	if err != nil {
		t.Fatal(err)
	}
	// Without another window the session ends with the pane.
	if out, err := exec.Command("tmux", "new-window", "-d", "-t", strings.TrimSpace(string(session))+":", "sleep 300").CombinedOutput(); err != nil {
		t.Fatalf("another window: %v: %s", err, out)
	}
	if out, err := exec.Command("tmux", "kill-pane", "-t", pane).CombinedOutput(); err != nil {
		t.Fatalf("closing the pane: %v: %s", err, out)
	}
	eng.SyncAll()
	if b = theBay(); len(b.Surfaces) != 0 || b.PendingCloseAt != 0 || b.StoppedLead == nil {
		t.Fatalf("with its pane closed the bay has %+v, closes at %d, %+v", b.Surfaces, b.PendingCloseAt, b.StoppedLead)
	}
	// wake starts the lead for the news, and checks that the pane in which
	// the person types stays the same.
	wake := func(what string) (pid int) {
		t.Helper()
		types := func() string {
			out, err := exec.Command("tmux", "display-message", "-p", "-t", strings.TrimSpace(string(session))+":", "#{window_id} #{pane_id}").Output()
			if err != nil {
				t.Fatal(err)
			}
			return string(out)
		}
		before := types()
		go func() {
			err := wakeLeads(eng, func() error { return nil })
			if err != nil {
				t.Logf("the wake: %v", err)
			}
			woken <- err
		}()
		pid, args := started()
		if err := <-woken; err != nil {
			t.Errorf("%s: the wake: %v", what, err)
		}
		if got := types(); got != before {
			t.Errorf("%s: the person typed in %sand types in %s", what, before, got)
		}
		if b = theBay(); b.StoppedLead != nil || !strings.Contains(args[len(args)-1], "loom q1 was answered") {
			t.Errorf("%s: %+v, %+v, %q", what, b.Surfaces, b.StoppedLead, args)
		}
		return pid
	}
	last = wake("in a new window")
	if len(b.Surfaces) != 1 {
		t.Fatalf("in a new window: %+v", b.Surfaces)
	}

	// A person runs a command in the shell that is left, so the lead starts
	// beside it.
	if err := runStopLeads(time.Now()); err != nil {
		t.Fatal(err)
	}
	ends("the lead", last)
	pane = theBay().Surfaces[0].Tmux.PaneID
	for _, args := range [][]string{{"select-window", "-t", pane}, {"send-keys", "-t", pane, "sleep 299", "Enter"}} {
		if out, err := exec.Command("tmux", args...).CombinedOutput(); err != nil {
			t.Fatalf("tmux %v: %v: %s", args, err, out)
		}
	}
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		procs, err := commandProcs()
		if err != nil {
			t.Fatal(err)
		}
		shell, err := eng.Panes.ProcessOf(pane)
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(procs, func(p commandProc) bool { return p.PPID == shell && p.Command == "sleep 299" }) {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the command in the shell does not run")
		}
	}
	wake("beside a command")
	if len(b.Surfaces) != 2 || b.Surfaces[0].Name != "shell" || b.Surfaces[0].Tmux.PaneID != pane || b.Surfaces[1].Name != "agent" {
		t.Errorf("beside a command: %+v", b.Surfaces)
	}
	if free, err := shellIsFree(eng, pane); err != nil || free {
		t.Errorf("the person's command was ended: %v", err)
	}
}
