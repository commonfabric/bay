package cleanup

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
)

// shells are the programs whose pane is idle while they run nothing.
var shells = map[string]bool{"zsh": true, "bash": true, "sh": true, "fish": true}

// languageServers are the programs an idle Claude keeps running that are
// not work. A Claude whose shell command runs in the background has a
// shell as a child, and another status than idle.
var languageServers = map[string]bool{"gopls": true, "pyright": true, "pyright-langserver": true,
	"typescript-language-server": true, "rust-analyzer": true, "clangd": true}

// program is a process's name, without the dash of a login shell.
func program(p occupant.Process) string {
	return strings.TrimPrefix(filepath.Base(p.Comm), "-")
}

// ended reports whether a process has ended and only its entry is left.
func ended(p occupant.Process) bool {
	return strings.Contains(p.Comm, "<defunct>") || strings.HasPrefix(p.Comm, "(")
}

func session(format string, args ...any) *manifest.CloseBlock {
	return &manifest.CloseBlock{Kind: manifest.BlockSession, Detail: fmt.Sprintf(format, args...)}
}

// The reasons of a session that is working or starting, which end by
// themselves, usually soon.
const (
	sessionWorking = "session working"
	codexWorking   = "Codex working"
	windowStarting = "window starting"
)

// endsSoon reports whether a reason is a session that is working or
// starting.
func endsSoon(b *manifest.CloseBlock) bool {
	return b.Kind == manifest.BlockSession &&
		(b.Detail == sessionWorking || b.Detail == codexWorking || b.Detail == windowStarting)
}

func running(p occupant.Process) *manifest.CloseBlock {
	return session("running %.16s", program(p))
}

// Sessions returns a reason to keep the bay when anything runs in a pane
// of one of its windows, recorded by bay or not, or when it cannot be told
// that nothing does. An idle shell and an idle agent do not count.
// Everything is read anew.
func (c *Cleaner) Sessions(dock *manifest.Dock, bay *manifest.Bay) *manifest.CloseBlock {
	return c.sessions(dock, bay, nil)
}

// pass is what one pass over the bays has read. It serves the first look at
// each bay, and never the last one before a removal.
type pass struct {
	procs []occupant.Process
	files map[string][]string // the rollouts under each Codex folder
}

func (c *Cleaner) sessions(dock *manifest.Dock, bay *manifest.Bay, p *pass) *manifest.CloseBlock {
	unknown := func(format string, args ...any) *manifest.CloseBlock {
		return &manifest.CloseBlock{Kind: manifest.BlockError, Detail: fmt.Sprintf(format, args...)}
	}
	if len(bay.PendingSurfaces) > 0 {
		return session(windowStarting)
	}
	panes, err := c.Engine.BayPanes(dock, bay)
	if err != nil {
		return unknown("the bay's panes cannot be read: %v", err)
	}
	if panes.Foreign != "" {
		return session("session unknown")
	}
	var procs []occupant.Process
	if p != nil {
		procs = p.procs
	}
	if procs == nil {
		if procs, err = c.System.Processes(); err != nil {
			return unknown("the processes cannot be listed: %v", err)
		}
		if p != nil {
			p.procs = procs
		}
	}
	t := newTree(procs)
	var codex []occupant.Process
	for _, pid := range panes.PIDs {
		root, ok := t.byPID[pid]
		if !ok {
			return session("session unknown")
		}
		if b := c.pane(t, root, &codex); b != nil {
			return b
		}
	}
	return c.codex(bay, procs, codex, p, unknown)
}

// codex looks at the turns of Codex sessions that began in the bay. inBay
// are the Codex processes in its panes.
func (c *Cleaner) codex(bay *manifest.Bay, procs, inBay []occupant.Process, p *pass, unknown func(string, ...any) *manifest.CloseBlock) *manifest.CloseBlock {
	logs, err := c.codexLogs(bay.Path, procs, p)
	if err != nil {
		return unknown("Codex's sessions cannot be read: %v", err)
	}
	for _, log := range logs {
		if !log.unfinished {
			continue
		}
		// A turn that no running Codex can be in was cut off.
		for _, p := range procs {
			if isCodex(p) && !p.Start.After(log.written) {
				return session(codexWorking)
			}
		}
	}
	for _, p := range inBay {
		found := false
		for _, log := range logs {
			// ps gives the start in whole seconds.
			found = found || !log.written.Before(p.Start.Truncate(time.Second))
		}
		if !found {
			return session("Codex unknown")
		}
	}
	return nil
}

type tree struct {
	byPID    map[int]occupant.Process
	children map[int][]occupant.Process
	procs    []occupant.Process
}

func newTree(procs []occupant.Process) *tree {
	t := &tree{byPID: map[int]occupant.Process{}, children: map[int][]occupant.Process{}, procs: procs}
	for _, p := range procs {
		t.byPID[p.PID] = p
		if p.PID != p.PPID && !ended(p) {
			t.children[p.PPID] = append(t.children[p.PPID], p)
		}
	}
	return t
}

// pane looks at a process that a pane was started with, and at what runs
// below it. The Codex processes it finds are added to codex.
func (c *Cleaner) pane(t *tree, p occupant.Process, codex *[]occupant.Process) *manifest.CloseBlock {
	switch name := program(p); {
	case ended(p):
		return nil
	case name == "login":
		for _, kid := range t.children[p.PID] {
			if b := c.pane(t, kid, codex); b != nil {
				return b
			}
		}
		return nil
	case shells[name]:
		for _, kid := range t.children[p.PID] {
			// An interactive zsh keeps a forked copy of itself.
			if kid.Comm == p.Comm && strings.HasPrefix(kid.Comm, "-") && len(t.children[kid.PID]) == 0 {
				continue
			}
			if b := c.agent(t, kid, codex); b != nil {
				return b
			}
		}
		return nil
	}
	return c.agent(t, p, codex)
}

// agent looks at a process that is not an idle pane's own shell. Only an
// idle agent passes.
func (c *Cleaner) agent(t *tree, p occupant.Process, codex *[]occupant.Process) *manifest.CloseBlock {
	kids := t.children[p.PID]
	if claude := occupant.FindClaude(t.procs, p.PID); claude != nil && claude.PID == p.PID {
		// The status is read from the session's record. A missing
		// messaging socket is an error that does not matter here.
		o, _ := occupant.Describe(c.System, p)
		switch {
		case o == nil || o.Status == "":
			return session("session unknown")
		case o.Status != "idle":
			return session(sessionWorking)
		}
		for _, kid := range kids {
			if !languageServers[program(kid)] {
				return running(kid)
			}
		}
		return nil
	}
	if isCodex(p) {
		*codex = append(*codex, p)
		for _, kid := range kids {
			if !isCodex(kid) && !languageServers[program(kid)] {
				return running(kid)
			}
			if isCodex(kid) {
				if b := c.agent(t, kid, codex); b != nil {
					return b
				}
			}
		}
		return nil
	}
	// Codex installed with npm is started by node.
	if program(p) == "node" && len(kids) == 1 && isCodex(kids[0]) {
		return c.agent(t, kids[0], codex)
	}
	return running(p)
}
