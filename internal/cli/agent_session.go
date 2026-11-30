package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/spf13/cobra"
)

// newAgentSessionCmd is run by Claude's SessionStart and SessionEnd hooks,
// which give a JSON object on standard input. It prints nothing on standard
// output, which Claude would read as context.
func newAgentSessionCmd() *cobra.Command {
	return &cobra.Command{
		Use:       "agent-session start|end",
		Short:     "Record the agent conversation in this pane (run by hooks)",
		Hidden:    true,
		Args:      cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs),
		ValidArgs: []string{"start", "end"},
		RunE: func(cmd *cobra.Command, args []string) error {
			if os.Getenv("TMUX_PANE") == "" {
				return nil
			}
			eng, err := newEngine()
			if err != nil {
				return err
			}
			return runAgentSession(eng, occupant.RealSystem{}, os.Getppid(), args[0], cmd.InOrStdin(), time.Now())
		},
	}
}

// runAgentSession records the conversation in the hook's input against the
// current pane's surface. callerPID is a process that Claude ran. A hook of
// a Claude that another Claude's tool started, such as `claude -p`, records
// nothing: the pane's conversation is the outer one's.
func runAgentSession(eng *engine.Engine, sys occupant.System, callerPID int, event string, in io.Reader, now time.Time) error {
	var hook struct {
		SessionID      string `json:"session_id"`
		TranscriptPath string `json:"transcript_path"`
	}
	if err := json.NewDecoder(in).Decode(&hook); err != nil {
		return fmt.Errorf("reading the hook's input: %w", err)
	}
	if hook.SessionID == "" {
		return fmt.Errorf("the hook's input has no session_id")
	}
	dockName, bayID, surface, err := surfaceOfCurrentPane(eng)
	if err != nil {
		return nil // not a bay pane
	}
	if bayID == "" {
		return nil
	}
	procs, err := sys.Processes()
	if err != nil {
		return err
	}
	proc := occupant.Enclosing(procs, callerPID)
	if proc == nil {
		return fmt.Errorf("not run by claude")
	}
	m, err := eng.LoadManifest()
	if err != nil {
		return err
	}
	dock := m.FindDock(dockName)
	live, err := eng.LiveSurfacePanePIDs(dock, dock.FindBayByID(bayID), surface)
	if err != nil {
		return err
	}
	if outer := occupant.FindClaude(procs, live[surface]); outer == nil || outer.PID != proc.PID {
		return nil
	}
	if event == "end" {
		return eng.EndSession(dockName, bayID, surface, hook.SessionID)
	}
	login, ok := occupant.Login(sys, proc.PID)
	if !ok {
		return fmt.Errorf("cannot tell the login of claude pid %d", proc.PID)
	}
	return eng.RecordSession(dockName, bayID, surface, manifest.AgentSession{
		Program:    agentClaude,
		Login:      login,
		ID:         hook.SessionID,
		Transcript: hook.TranscriptPath,
		PID:        proc.PID,
		Start:      proc.Start.Unix(),
		ReportedAt: now.Unix(),
	})
}
