package engine

import (
	"path/filepath"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/running"
)

// runningNow is the newest list of what runs in each pane, with only the
// agents whose process still runs. It is nil when there is no list, or the
// processes cannot be read.
func (e *Engine) runningNow() *running.List {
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

// closedConversation is the conversation that list names for surface s of
// the bay, for the archive of closed bays, or nil when the list names the
// pane with no conversation. For a pane that the list does not name, it is
// the conversation the record already holds for s.
func closedConversation(list *running.List, dock, bay string, s *manifest.Surface) *manifest.Conversation {
	p := list.Find(dock, bay, s.Name)
	if p == nil {
		return s.Conversation
	}
	if p.Agent == nil || p.Agent.Conversation == "" {
		return nil
	}
	a := p.Agent
	return &manifest.Conversation{Program: a.Program, Login: a.Login, ID: a.Conversation, File: a.File}
}
