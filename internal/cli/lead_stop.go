package cli

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
)

// leadIdle is how long after its last turn the lead of an area is stopped.
const leadIdle = 30 * time.Minute

// leadFacts is what decides whether the lead of an area is stopped.
type leadFacts struct {
	Keep         bool      // a setting of the area keeps its lead running
	Rounds       bool      // a headless round runs or waits in its bay
	Shown        bool      // a tmux client shows its window
	Status       string    // what Claude's file of the process says
	TurnEnd      time.Time // when Status last changed; zero when unknown
	AgentAt      time.Time // when an agent inside the session last wrote; zero when none did
	Input        string    // what the input box holds
	Conversation *manifest.Conversation
	InputWhy     string // why the input box takes no line, or ""
	Procs        []commandProc
	PID          int       // the lead's Claude process
	Root         int       // the pane's own process, which is a shell when Claude was typed into one
	LogAt        time.Time // when its conversation was last written
	AtLimit      bool      // it is stopped at a usage limit, and bay carries it on
}

// commandProc is a process with its whole command line.
type commandProc struct {
	PID, PPID, Group int
	Command          string
}

// keepsLead says why the lead with these facts is not stopped at now, or
// returns "" when it is to be stopped. What is not known keeps it.
func keepsLead(f leadFacts, now time.Time) string {
	switch {
	case f.Keep:
		return "a setting keeps it running"
	case f.Rounds:
		return "a headless round runs in its bay"
	case f.Shown:
		return "a terminal shows it"
	case f.Status != "idle" && f.Status != "shell":
		return fmt.Sprintf("its status is %q", f.Status)
	case f.TurnEnd.IsZero():
		return "the end of its last turn is not known"
	case now.Sub(f.TurnEnd) < leadIdle:
		return "its last turn ended less than " + leadIdle.String() + " ago"
	case now.Sub(f.AgentAt) < leadIdle:
		return "an agent inside it wrote less than " + leadIdle.String() + " ago"
	case f.AtLimit:
		return "it is stopped at a usage limit"
	case f.InputWhy != "":
		return f.InputWhy
	case f.Input != "":
		return "its input box holds typed text"
	}
	if !slices.ContainsFunc(f.Procs, func(p commandProc) bool { return p.PID == f.PID }) {
		return "its process is not in the process table"
	}
	if beside := besideIt(f.Procs, f.Root, f.PID); beside != "" {
		return "its pane also runs " + beside
	}
	commands, work := startedCommands(f.Procs, f.PID)
	switch {
	case work != "":
		return "a command it started still runs: " + work
	case f.Status == "shell" && len(commands) == 0:
		return "a command it started still runs, and cannot be found"
	}
	return ""
}

// startedCommands returns the processes of the commands that the Claude
// process pid started and that still run, and the command line of one that
// does more than docket follow, or "". Claude starts each command in a shell
// that leads a process group of its own; some commands take the shell's
// place. Its helpers share its group, except those isClaudeHelper knows.
func startedCommands(procs []commandProc, pid int) (commands []commandProc, work string) {
	for _, c := range procs {
		if c.PPID != pid || c.Group != c.PID || isClaudeHelper(c.Command) {
			continue
		}
		commands = append(commands, c)
		if isDocketFollow(c.Command) {
			continue
		}
		children := 0
		for _, p := range procs {
			if p.PPID != c.PID {
				continue
			}
			children++
			if work == "" && !isDocketFollow(p.Command) {
				work = p.Command
			}
		}
		if children == 0 && work == "" {
			work = c.Command
		}
	}
	return commands, work
}

// besideIt returns the command line of a process beneath root that is not
// pid, beneath pid or above it, or "". Root is a shell. Its own helpers,
// which are shells with the same command line, and ended processes that were
// not collected do not count.
func besideIt(procs []commandProc, root, pid int) string {
	if root == pid {
		return ""
	}
	above := map[int]bool{}
	parent := map[int]int{}
	for _, p := range procs {
		parent[p.PID] = p.PPID
	}
	for p := pid; p != 0 && !above[p]; p = parent[p] {
		above[p] = true
	}
	var shell string
	if i := slices.IndexFunc(procs, func(p commandProc) bool { return p.PID == root }); i >= 0 {
		shell = shellName(procs[i].Command)
	}
	seen := map[int]bool{}
	var walk func(at int) string
	walk = func(at int) string {
		seen[at] = true
		for _, p := range procs {
			if p.PPID != at || p.PID == pid || seen[p.PID] {
				continue
			}
			ended := strings.HasSuffix(p.Command, "<defunct>") || strings.HasPrefix(p.Command, "(")
			if !above[p.PID] && !ended && (shell == "" || shellName(p.Command) != shell) {
				return p.Command
			}
			if work := walk(p.PID); work != "" {
				return work
			}
		}
		return ""
	}
	return walk(root)
}

// shellName returns the name of the shell that a command line starts for a
// person, with options at most, or "".
func shellName(command string) string {
	f := strings.Fields(command)
	if len(f) == 0 || slices.ContainsFunc(f[1:], func(arg string) bool { return !strings.HasPrefix(arg, "-") || strings.Contains(arg, "c") }) {
		return ""
	}
	name := strings.TrimPrefix(filepath.Base(f[0]), "-")
	if !slices.Contains([]string{"sh", "bash", "zsh", "fish", "dash", "ksh"}, name) {
		return ""
	}
	return name
}

// isClaudeHelper reports whether a command line is that of a program which
// Claude keeps running for itself in a process group of its own: the shell
// that watches a git folder.
func isClaudeHelper(command string) bool {
	return strings.HasPrefix(command, `/bin/sh -c exec 3<&0; "$@" & watcher=`)
}

// isDocketFollow reports whether a command line runs docket follow, by
// itself or through the program that runs the docket script.
func isDocketFollow(command string) bool {
	words := strings.Fields(command)
	for i, w := range words[:min(len(words), 2)] {
		if filepath.Base(w) == "docket" {
			return i+1 < len(words) && words[i+1] == "follow"
		}
	}
	return false
}
