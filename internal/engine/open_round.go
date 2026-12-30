package engine

import (
	"cmp"
	"fmt"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/headless"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/running"
)

// OpenRound opens the conversation of the finished headless round r in a new
// agent pane of its bay, and is called under Store.Open. The agent works in
// the bay's folder, under the login that has the conversation and with the
// round's model. When a pane of the bay has the conversation, OpenRound
// selects that pane, and opened is false.
func (e *Engine) OpenRound(r headless.Record) (surface string, opened bool, err error) {
	has, err := e.ConversationPane(r.Dock, r.BayID, r.ConversationID)
	if err != nil {
		return "", false, err
	}
	if has != nil {
		if !e.selectSurface(r.Dock, has) {
			return "", false, fmt.Errorf("the conversation of round %s is open in the pane %s, which cannot be selected", r.ID(), has.Name)
		}
		return has.Name, false, nil
	}
	standard := config.ProgramDefaultFolder(r.Program)
	login := cmp.Or(r.Login, standard)
	account, ok := e.accountOfFolder(r.Program, login)
	if name, free := e.Config.DefaultAccountName(r.Program); !ok && free && login == standard {
		account, ok = name, true
	}
	if !ok {
		return "", false, fmt.Errorf("round %s ran under the login in %s, which the config's [accounts] does not have", r.ID(), login)
	}
	agent := r.Program
	if e.Config.AgentProgram(r.Agent) == r.Program {
		agent = r.Agent
	}
	conversation := &manifest.Conversation{Program: r.Program, Login: login, ID: r.ConversationID}
	if r.Model != "" {
		conversation.Args = append(conversation.Args, "-m", r.Model)
	}
	if r.Effort != "" {
		conversation.Args = append(conversation.Args, "-c", "model_reasoning_effort="+r.Effort)
	}
	if err := e.SurfaceAdd(SurfaceAddOptions{
		DockName: r.Dock, BayName: r.BayID, Type: manifest.SurfaceTypeAgent,
		Name: r.Program + "-" + r.ID(), Agent: agent, Account: account, SplitDir: "h",
		Conversation: conversation,
	}); err != nil {
		return "", false, err
	}
	if has, err = e.ConversationPane(r.Dock, r.BayID, r.ConversationID); err != nil {
		return "", false, err
	}
	if has == nil {
		return "", false, fmt.Errorf("%s ended as soon as its pane for round %s opened", r.Program, r.ID())
	}
	return has.Name, true, nil
}

// conversationArgs are the arguments that a pane's program is given when it
// resumes conversation c in the folder cwd. Codex asks which folder to use
// when a conversation is from another one, unless it is told.
func conversationArgs(c *manifest.Conversation, cwd string) []string {
	var args []string
	if c.Program == running.Codex && cwd != "" {
		args = append(args, "-C", cwd)
	}
	return append(args, c.Args...)
}

// ConversationPane returns the live pane of the bay that bay opened on the
// conversation with the given ID, or nil. The pane counts as having it until
// the pane closes.
func (e *Engine) ConversationPane(dockName, bayID, id string) (*manifest.Surface, error) {
	m, err := e.LoadManifest()
	if err != nil {
		return nil, err
	}
	bay, dock, err := m.ResolveBay(dockName + ":" + bayID)
	if err != nil {
		return nil, err
	}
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
