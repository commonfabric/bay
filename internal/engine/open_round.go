package engine

import (
	"cmp"
	"fmt"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/headless"
	"github.com/commonfabric/bay/internal/manifest"
)

// OpenRound opens the conversation of the finished headless round r, which
// Store.Openable gave, in a new agent pane of its bay. The agent works in
// the bay's folder, under the login that has the conversation and with the
// round's model. When a pane of the bay has the conversation, OpenRound
// selects that pane, and opened is false.
func (e *Engine) OpenRound(r headless.Record) (surface string, opened bool, err error) {
	open := func() error {
		// A pane that was just closed may still be in the record.
		e.SyncAll()
		m, err := e.LoadManifest()
		if err != nil {
			return err
		}
		bay, dock, err := m.ResolveBay(r.Dock + ":" + r.BayID)
		if err != nil {
			return err
		}
		has, err := e.ConversationPane(dock, bay, r.ConversationID)
		if err != nil {
			return err
		}
		if has != nil {
			surface = has.Name
			if !e.selectSurface(dock.Name, has) {
				return fmt.Errorf("the conversation of round %s is open in the pane %s, which cannot be selected", r.ID(), has.Name)
			}
			return nil
		}
		login := cmp.Or(r.Login, config.ProgramDefaultFolder(r.Program))
		account, ok := e.accountOfFolder(r.Program, login)
		if name, free := e.Config.DefaultAccountName(r.Program); !ok && free && login == config.ProgramDefaultFolder(r.Program) {
			account, ok = name, true
		}
		if !ok {
			return fmt.Errorf("round %s ran under the login in %s, which the config's [accounts] does not have", r.ID(), login)
		}
		agent := r.Program
		if e.Config.AgentProgram(r.Agent) == r.Program {
			agent = r.Agent
		}
		with := []string{"-C", homeSurfaceCWD(dock, bay)}
		if r.Model != "" {
			with = append(with, "-m", r.Model)
		}
		if r.Effort != "" {
			with = append(with, "-c", "model_reasoning_effort="+r.Effort)
		}
		conversation := &manifest.Conversation{Program: r.Program, Login: login, ID: r.ConversationID}
		if err := e.SurfaceAdd(SurfaceAddOptions{
			DockName: dock.Name, BayName: bay.ID, Type: manifest.SurfaceTypeAgent,
			Name: r.Program + "-" + r.ID(), Agent: agent, Account: account, SplitDir: "h",
			Conversation: conversation, ResumeWith: with,
		}); err != nil {
			return err
		}
		opened = true
		if m, err = e.LoadManifest(); err != nil {
			return err
		}
		if bay, dock, err = m.ResolveBay(r.Dock + ":" + r.BayID); err != nil {
			return err
		}
		if has, err = e.ConversationPane(dock, bay, r.ConversationID); err == nil && has != nil {
			surface = has.Name
		}
		return err
	}
	// One conversation is opened at a time, so that two panes do not get it.
	err = manifest.WithLock(e.carryOnLockPath(), open)
	return surface, opened, err
}

// ConversationPane returns the live pane of the bay that bay opened on the
// conversation with the given ID, or nil.
func (e *Engine) ConversationPane(dock *manifest.Dock, bay *manifest.Bay, id string) (*manifest.Surface, error) {
	for i := range bay.Surfaces {
		s := &bay.Surfaces[i]
		if s.Conversation == nil || s.Conversation.ID != id {
			continue
		}
		pids, err := e.LiveSurfacePanePIDs(dock, bay, s.Name)
		if err != nil {
			return nil, err
		}
		if _, live := pids[s.Name]; live {
			return s, nil
		}
	}
	return nil, nil
}
