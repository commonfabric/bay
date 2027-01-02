package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/quota"
	"github.com/commonfabric/bay/internal/running"
)

// StopAgentOptions says which agent StopAgent ends.
type StopAgentOptions struct {
	Dock, Bay    string
	Surface      int    // the surface's ID
	Pane         string // the pane it must be in
	Note         string // what the shell shows
	Conversation *manifest.Conversation
	TurnEnd      time.Time // when the agent's last turn ended
	Now          time.Time
	// Check runs just before the agent is ended. An error of it keeps the
	// agent.
	Check func() error
}

// agentPane finds the surface with the given ID in m. It is an error when
// the surface is not in the pane, the bay is being closed, or tmux does not
// show the pane to be the surface's.
func (e *Engine) agentPane(m *manifest.Manifest, dockName, bayID string, surfaceID int, paneID string) (*manifest.Dock, *manifest.Bay, *manifest.Surface, error) {
	dock := m.FindDock(dockName)
	if dock == nil {
		return nil, nil, nil, fmt.Errorf("unknown dock %q", dockName)
	}
	bay := dock.FindBayByID(bayID)
	if bay == nil {
		return nil, nil, nil, fmt.Errorf("bay %q not found in dock %q", bayID, dockName)
	}
	if beingClosed(bay) {
		return nil, nil, nil, manifest.ErrBayClosing
	}
	s := bay.FindSurfaceByID(surfaceID)
	if s == nil || s.Tmux == nil || paneID == "" || s.Tmux.PaneID != paneID {
		return nil, nil, nil, fmt.Errorf("pane %s is not the recorded pane of bay %s:%s", paneID, dockName, bayID)
	}
	if state := e.standing(bayOwner(dock, bay), surfacePanes(bayID, []manifest.Surface{*s})); state != idsHold {
		return nil, nil, nil, refusal(fmt.Sprintf("the surface %q of %s:%s", s.Name, dockName, bayID), dock, state)
	}
	return dock, bay, s, nil
}

// putBack writes the parts of s that StopAgent and StartStopped change, and
// the bay's stopped lead, back to bay's record, while the surface is still in
// s's pane.
func (e *Engine) putBack(dockName, bayID string, s manifest.Surface, lead *manifest.StoppedLead) error {
	return e.withBay(dockName, bayID, func(bay *manifest.Bay) error {
		if now := bay.FindSurfaceByID(s.ID); now != nil && now.Tmux != nil && now.Tmux.PaneID == s.Tmux.PaneID {
			now.Type, now.Agent, now.Account, now.Lead, now.Conversation, now.State = s.Type, s.Agent, s.Account, s.Lead, s.Conversation, s.State
			bay.StoppedLead = lead
		}
		return nil
	})
}

// StopAgent ends the agent in the pane of a bay's surface and leaves a
// shell there that shows the note. The surface becomes a shell in bay's
// record, and the bay keeps in StoppedLead what StartStopped needs. Recovery
// does not start the agent again, and the bay stays open.
func (e *Engine) StopAgent(opts StopAgentOptions) error {
	var before manifest.Surface
	var folder string
	err := e.withDock(opts.Dock, func(m *manifest.Manifest) error {
		dock, bay, s, err := e.agentPane(m, opts.Dock, opts.Bay, opts.Surface, opts.Pane)
		if err != nil {
			return err
		}
		if s.Type != manifest.SurfaceTypeAgent || s.Agent == nil {
			return fmt.Errorf("pane %s is not an agent's pane of bay %s:%s", opts.Pane, opts.Dock, opts.Bay)
		}
		before, folder = *s, homeSurfaceCWD(dock, bay)
		tmux := *s.Tmux
		before.Tmux = &tmux
		c := opts.Conversation
		if c != nil && s.Conversation != nil && s.Conversation.ID == c.ID {
			c.Args = s.Conversation.Args
		}
		bay.StoppedLead = &manifest.StoppedLead{Surface: s.ID, Agent: *s.Agent, Account: s.Account, Lead: s.Lead, State: s.State,
			Conversation: c, At: opts.Now.Unix(), TurnEnd: opts.TurnEnd.Unix()}
		s.Type, s.Agent, s.Account, s.Lead, s.Conversation, s.State = manifest.SurfaceTypeShell, nil, "", "", nil, ""
		return nil
	})
	if err != nil {
		return err
	}
	if opts.Check != nil {
		err = opts.Check()
	}
	if err == nil {
		shell := shellQuoteAlways(cmp.Or(os.Getenv("SHELL"), "/bin/sh"))
		if err = e.Panes.Restart(opts.Pane, folder, "printf '%s\\n' "+shellQuoteAlways(opts.Note)+"; exec "+shell+" -l", nil); err == nil {
			return nil
		}
		err = fmt.Errorf("ending the agent: %w", err)
	}
	if undo := e.putBack(opts.Dock, opts.Bay, before, nil); undo != nil {
		return fmt.Errorf("%w; its pane is recorded as a shell: %w", err, undo)
	}
	return err
}

// LeadRuns forgets that bay ended the lead of a bay: it runs. When goesOn is
// true it is the agent that bay was about to end, or that a person started
// again in its pane, so the pane is recorded as the agent's. A bay that has
// no pane is scheduled to close.
func (e *Engine) LeadRuns(dockName, bayID string, goesOn bool) error {
	return e.withBay(dockName, bayID, func(bay *manifest.Bay) error {
		if s := bay.StoppedPane(); goesOn && s != nil && s.Type == manifest.SurfaceTypeShell {
			st := bay.StoppedLead
			s.Type, s.Agent, s.Account, s.Lead, s.State = manifest.SurfaceTypeAgent, &st.Agent, st.Account, st.Lead, st.State
		}
		bay.StoppedLead = nil
		if len(bay.Surfaces) == 0 && bay.PendingCloseAt == 0 {
			bay.PendingCloseAt = time.Now().Unix() + orphanGraceSeconds
		}
		return nil
	})
}

// LeadStartsIn records that the bay's stopped lead was started in the
// surface with the given ID.
func (e *Engine) LeadStartsIn(dockName, bayID string, surfaceID int) error {
	return e.withBay(dockName, bayID, func(bay *manifest.Bay) error {
		if bay.StoppedLead != nil {
			bay.StoppedLead.Surface = surfaceID
		}
		return nil
	})
}

// StartStopped starts, in the pane where StopAgent ended it, the lead of the
// bay, with prompt. It resumes the lead's conversation, under the login that
// holds it, when resume is true and the login is not known to be out of
// quota, and otherwise starts a new one. The bay keeps its StoppedLead until
// LeadRuns is called.
func (e *Engine) StartStopped(dockName, bayID, prompt string, resume bool) error {
	m, err := e.LoadManifest()
	if err != nil {
		return err
	}
	dock := m.FindDock(dockName)
	if dock == nil {
		return fmt.Errorf("unknown dock %q", dockName)
	}
	bay := dock.FindBayByID(bayID)
	if bay == nil {
		return fmt.Errorf("bay %q not found in dock %q", bayID, dockName)
	}
	s := bay.StoppedPane()
	if s == nil {
		return errors.New("the pane in which the agent was stopped is gone")
	}
	st, surfaceID, paneID := *bay.StoppedLead, s.ID, s.Tmux.PaneID
	if err := e.validateAgentName(st.Agent); err != nil {
		return err
	}
	if err := e.checkPrompt(st.Agent); err != nil {
		return err
	}
	agent, account, lead := st.Agent, st.Account, st.Lead
	if c := st.Conversation; c != nil && c.Login != "" {
		account, _ = e.accountOfFolder(c.Program, c.Login)
		if account == "" && c.Login != config.ProgramDefaultFolder(c.Program) {
			resume = false
		}
	}
	resume = resume && st.Conversation != nil && !e.outOfQuota(e.Config.AgentProgram(agent), account)
	if !resume {
		asked := cmp.Or(st.Lead, st.Agent)
		agent, account = e.chooseAgentAndAccount(dockName, asked, false, true)
		lead = e.leadFor(asked, agent)
	}
	cwd := homeSurfaceCWD(dock, bay)
	agentArgs, launchArgs := e.resolvedAgentArgs(dockName, agent, m)
	if resume {
		agentArgs = append(running.ResumeArgs(st.Conversation.Program, st.Conversation.ID), agentArgs...)
		launchArgs = conversationArgs(st.Conversation, cwd)
	}

	// The record says that the agent runs before it does. A crash between
	// the two leaves an agent's pane with a shell, which a later start uses.
	var before manifest.Surface
	err = e.withDock(dockName, func(m *manifest.Manifest) error {
		_, bay, s, err := e.agentPane(m, dockName, bayID, surfaceID, paneID)
		if err != nil {
			return err
		}
		if bay.StoppedPane() != s || bay.StoppedLead.At != st.At {
			return errors.New("the pane's agent was started meanwhile")
		}
		before = *s
		tmux := *s.Tmux
		before.Tmux = &tmux
		s.Type, s.Agent, s.Account, s.Lead, s.State = manifest.SurfaceTypeAgent, &agent, account, lead, st.State
		bay.StoppedLead.Tries++
		bay.LastActive = time.Now().Unix()
		bay.PendingCloseAt = 0
		return nil
	})
	if err != nil {
		return err
	}
	_, err = e.launchSurfaceInTmux(paneID, dockName, manifest.SurfaceTypeAgent, agent, account, "", cwd, agentArgs, launchArgs, e.WithHelpers(prompt, cmp.Or(lead, agent)), false)
	if err != nil {
		st.Tries++
		if undo := e.putBack(dockName, bayID, before, &st); undo != nil {
			return fmt.Errorf("%w; its pane is recorded as the agent's: %w", err, undo)
		}
	}
	return err
}

// LeavePane parts the bay's stopped lead from its pane. A shell there gets
// the name shell. The lead then starts in another pane,
// under its own name.
func (e *Engine) LeavePane(dockName, bayID string) error {
	return e.withBay(dockName, bayID, func(bay *manifest.Bay) error {
		if bay.StoppedLead == nil {
			return nil
		}
		if s := bay.StoppedPane(); s != nil && s.Type == manifest.SurfaceTypeShell {
			s.Name = uniqueSurfaceName(bay, "shell")
		}
		bay.StoppedLead.Surface = 0
		bay.StoppedLead.Tries++
		return nil
	})
}

// outOfQuota reports whether the login account of program is known to have
// no room.
func (e *Engine) outOfQuota(program, account string) bool {
	cands := slices.DeleteFunc(LoginCandidates(e.Config, program), func(c quota.Candidate) bool {
		return c.Account != account && (account != "" || c.Login != config.ProgramDefaultFolder(program))
	})
	if e.Logins == nil || len(cands) == 0 {
		return false
	}
	now := time.Now()
	ch, ok := e.Logins.Choose(context.Background(), cands)
	return ok && ch.Reading.Known(now) && !ch.Reading.HasRoom(now)
}
