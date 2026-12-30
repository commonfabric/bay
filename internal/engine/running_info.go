package engine

import (
	"os"
	"path/filepath"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/running"
)

// freshRunning makes a list of what runs in each pane now, or gives nil when
// it cannot.
func (e *Engine) freshRunning() *running.List {
	if e.RunningFresh == nil {
		return nil
	}
	return e.RunningFresh()
}

// runningNow is a list of what runs in each pane now. When one cannot be
// made, it is the newest saved list, with only the agents whose process
// still runs. It is nil when there is no list, or the processes cannot be
// read.
func (e *Engine) runningNow() *running.List {
	if fresh := e.freshRunning(); fresh != nil {
		return fresh
	}
	if e.Running == nil {
		return nil
	}
	list := e.Running()
	if list == nil {
		return nil
	}
	procs, err := e.processes()
	if err != nil {
		return nil
	}
	program := map[int]string{}
	for _, p := range procs {
		program[p.PID] = filepath.Base(p.Comm)
	}
	now := *list
	now.Panes = make([]running.Pane, len(list.Panes))
	for i, p := range list.Panes {
		if p.Agent != nil && program[p.Agent.PID] != p.Agent.Program {
			p.Agent = nil
		}
		now.Panes[i] = p
	}
	return &now
}

// addRunning sets on each surface of the bays of dock the agent that list
// names for its pane. list can be nil.
func addRunning(list *running.List, dock string, bays ...*BayInfo) {
	if list == nil {
		return
	}
	for _, b := range bays {
		for i := range b.Surfaces {
			s := &b.Surfaces[i]
			if p := list.Find(dock, b.ID, s.Name); p != nil {
				s.Running = p.Agent
			}
		}
	}
}

// closedConversation is the conversation of surface s of the bay, for the
// archive of closed bays. It is the one that fresh, a list made as the
// close began, names for the pane. When fresh names none, because the agent
// has exited or the bay is not recovered yet, it is the one that saved, the
// newest saved list, names, or nil when saved names the pane with no
// conversation. For a pane that saved does not name, it is the conversation
// the record already holds for s. Both lists can be nil.
func closedConversation(fresh, saved *running.List, dock, bay string, s *manifest.Surface) *manifest.Conversation {
	if c := conversationOf(fresh.Find(dock, bay, s.Name)); c != nil {
		return c
	}
	p := saved.Find(dock, bay, s.Name)
	if p == nil {
		return s.Conversation
	}
	return conversationOf(p)
}

// conversationOf is the conversation of the agent in p, or nil when p is
// nil or names none.
func conversationOf(p *running.Pane) *manifest.Conversation {
	if p == nil || p.Agent == nil || p.Agent.Conversation == "" {
		return nil
	}
	a := p.Agent
	return &manifest.Conversation{Program: a.Program, Login: a.Login, ID: a.Conversation, File: a.File}
}

// runningClaude is the Claude that runs as process pid, as Claude's own
// files name it, or nil when they do not.
func runningClaude(pid int) (*running.Agent, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return running.ClaudeOf(running.RealSystem{}, home, pid)
}
