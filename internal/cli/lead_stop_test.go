package cli

import (
	"strings"
	"testing"
	"time"
)

func TestKeepsLead(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	const shell = "/bin/zsh -c source /Users/x/.claude/shell-snapshots/snapshot-zsh-a.sh && eval 'docket follow loom'"
	lead := commandProc{PID: 10, PPID: 1, Command: "claude"}
	helper := commandProc{PID: 11, PPID: 10, Command: "node some-mcp-server"}
	sh := commandProc{PID: 20, PPID: 10, Group: 20, Command: shell}
	follow := commandProc{PID: 21, PPID: 20, Group: 20, Command: "/x/Python.app/Contents/MacOS/Python /Users/x/.local/bin/docket follow loom"}
	for _, c := range []struct {
		name   string
		change func(*leadFacts)
		why    string // part of the reason, or "" when the lead is stopped
	}{
		{"idle", func(f *leadFacts) {}, ""},
		{"only docket follow runs", func(f *leadFacts) { f.Status = "shell"; f.Procs = append(f.Procs, sh, follow) }, ""},
		{"a terminal shows it", func(f *leadFacts) { f.Shown = true }, "terminal"},
		{"kept by the setting", func(f *leadFacts) { f.Keep = true }, "setting"},
		{"a headless round", func(f *leadFacts) { f.Rounds = true }, "round"},
		{"busy", func(f *leadFacts) { f.Status = "busy" }, "busy"},
		{"no status", func(f *leadFacts) { f.Status = "" }, "status"},
		{"a new status", func(f *leadFacts) { f.Status = "waiting" }, "waiting"},
		{"no time", func(f *leadFacts) { f.TurnEnd = time.Time{} }, "not known"},
		{"too early", func(f *leadFacts) { f.TurnEnd = now.Add(-29 * time.Minute) }, "less than"},
		{"an agent inside it wrote lately", func(f *leadFacts) { f.AgentAt = now.Add(-29 * time.Minute) }, "agent inside"},
		{"an agent inside it wrote long ago", func(f *leadFacts) { f.AgentAt = now.Add(-leadIdle) }, ""},
		{"at a usage limit", func(f *leadFacts) { f.AtLimit = true }, "usage limit"},
		{"a job in the shell it was typed into", func(f *leadFacts) {
			f.Root = 5
			f.Procs = []commandProc{{PID: 5, PPID: 1, Command: "-zsh"}, {PID: 10, PPID: 5, Command: "claude"}, {PID: 6, PPID: 5, Command: "npm run dev"}}
		}, "npm run dev"},
		{"typed text", func(f *leadFacts) { f.Input = "draft" }, "typed text"},
		{"a prompt", func(f *leadFacts) { f.InputWhy = onPrompt }, "prompt"},
		{"a build beside docket follow", func(f *leadFacts) {
			f.Status = "shell"
			f.Procs = append(f.Procs, sh, follow, commandProc{PID: 30, PPID: 10, Group: 30, Command: shell}, commandProc{PID: 31, PPID: 30, Command: "go test ./..."})
		}, "go test"},
		{"a build after docket follow in one shell", func(f *leadFacts) {
			f.Procs = append(f.Procs, sh, follow, commandProc{PID: 22, PPID: 20, Command: "sleep 900"})
		}, "sleep 900"},
		{"a shell with no child", func(f *leadFacts) { f.Procs = append(f.Procs, sh) }, "shell-snapshots"},
		{"docket follow in its shell's place", func(f *leadFacts) {
			f.Status = "shell"
			f.Procs = append(f.Procs, commandProc{PID: 40, PPID: 10, Group: 40, Command: "/x/Python /x/docket follow loom"})
		}, ""},
		{"another command in its shell's place, beside docket follow", func(f *leadFacts) {
			f.Status = "shell"
			f.Procs = append(f.Procs, sh, follow, commandProc{PID: 40, PPID: 10, Group: 40, Command: "/x/Python /x/wait.py checks"})
		}, "wait.py"},
		{"a shell without the snapshot file", func(f *leadFacts) {
			f.Status = "shell"
			f.Procs = append(f.Procs, commandProc{PID: 40, PPID: 10, Group: 40, Command: "/bin/zsh -c -l make"}, commandProc{PID: 41, PPID: 40, Group: 40, Command: "make"})
		}, "make"},
		{"the watcher of a git folder", func(f *leadFacts) {
			f.Procs = append(f.Procs, commandProc{PID: 40, PPID: 10, Group: 40, Command: `/bin/sh -c exec 3<&0; "$@" & watcher=$!`})
		}, ""},
		{"a command that is not found", func(f *leadFacts) { f.Status = "shell" }, "cannot be found"},
		{"no process", func(f *leadFacts) { f.Procs = nil }, "process table"},
	} {
		f := leadFacts{Status: "idle", TurnEnd: now.Add(-leadIdle), PID: 10, Root: 10, Procs: []commandProc{lead, helper}}
		c.change(&f)
		why := keepsLead(f, now)
		if (why == "") != (c.why == "") || !strings.Contains(why, c.why) {
			t.Errorf("%s: %q, want a reason with %q", c.name, why, c.why)
		}
	}
}

func TestIsDocketFollow(t *testing.T) {
	for command, want := range map[string]bool{
		"docket follow loom":                   true,
		"python3 /x/bin/docket follow loom":    true,
		"python3 /x/bin/docket tell-area loom": false,
		"docket":                               false,
		"tail -f docket follow":                false,
		"":                                     false,
	} {
		if got := isDocketFollow(command); got != want {
			t.Errorf("%q: %v", command, got)
		}
	}
}
