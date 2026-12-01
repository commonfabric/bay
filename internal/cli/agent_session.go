package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/commonfabric/bay/internal/config"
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
		Use:    "agent-session start|end",
		Short:  "Record the agent conversation in this pane (run by hooks)",
		Hidden: true,
		// Every Claude on the machine runs it.
		Annotations: map[string]string{noMonitorAutostartAnnotation: "true"},
		Args:        cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs),
		ValidArgs:   []string{"start", "end"},
		RunE: func(cmd *cobra.Command, args []string) error {
			if os.Getenv("TMUX_PANE") == "" {
				return nil
			}
			eng, err := newEngine()
			if err != nil {
				return err
			}
			login, err := claudeLogin()
			if err != nil {
				return err
			}
			return runAgentSession(eng, occupant.RealSystem{}, agentSessionHook{
				CallerPID: os.Getppid(), Event: args[0], Login: login, In: cmd.InOrStdin(), Now: time.Now(), Wait: paneWait,
			})
		},
	}
}

// claudeLogin is the login directory of the Claude that runs a hook, which
// gives the hook its environment.
func claudeLogin() (string, error) {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Abs(dir)
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".claude"), err
}

// paneWait is how long a start waits for bay to save the pane it launched
// the agent in.
const paneWait = 3 * time.Second

// newPaneAge is how long after a pane's first process started the pane can
// still be one that bay has not saved yet.
const newPaneAge = 5 * time.Second

// agentSessionHook is one run of a hook.
type agentSessionHook struct {
	CallerPID int // a process that Claude ran
	Event     string
	Login     string
	In        io.Reader
	Now       time.Time
	Wait      time.Duration // how long to wait for a pane of a bay to be saved
}

// runAgentSession records the conversation in the hook's input against the
// current pane's surface. A hook of a Claude that another agent started,
// such as `claude -p`, records nothing: the pane's conversation is the outer
// one's.
func runAgentSession(eng *engine.Engine, sys occupant.System, h agentSessionHook) error {
	var hook struct {
		SessionID      string `json:"session_id"`
		TranscriptPath string `json:"transcript_path"`
	}
	if err := json.NewDecoder(h.In).Decode(&hook); err != nil {
		return fmt.Errorf("reading the hook's input: %w", err)
	}
	if hook.SessionID == "" {
		return fmt.Errorf("the hook's input has no session_id")
	}
	procs, err := sys.Processes()
	if err != nil {
		return err
	}
	proc := occupant.Enclosing(procs, h.CallerPID)
	if proc == nil {
		return fmt.Errorf("not run by claude")
	}
	if occupant.Enclosing(procs, proc.PPID) != nil || occupant.UnderProgram(procs, proc.PID, otherAgents()) {
		return nil
	}
	session := manifest.AgentSession{
		Program:    agentClaude,
		Login:      h.Login,
		ID:         hook.SessionID,
		Transcript: hook.TranscriptPath,
		PID:        proc.PID,
		Start:      proc.Start.Unix(),
		ReportedAt: h.Now.Unix(),
	}
	dockName, bayID, surface, err := surfaceOfCurrentPane(eng)
	if errors.Is(err, errNotBayPane) {
		if err := recordByAddress(eng, procs, h.Event, session); !errors.Is(err, engine.ErrNoPaneAddress) {
			return err
		}
		dockName, bayID, surface, err = hookPane(eng, procs, h)
	}
	if errors.Is(err, errNotBayPane) {
		return nil
	}
	if err != nil {
		return err
	}
	if bayID == "" {
		return nil
	}
	m, err := eng.LoadManifest()
	if err != nil {
		return err
	}
	dock := m.FindDock(dockName)
	if dock == nil {
		return nil
	}
	bay := dock.FindBayByID(bayID)
	if bay == nil {
		return nil
	}
	live, err := eng.LiveSurfacePanePIDs(dock, bay, surface)
	if err != nil {
		return err
	}
	if outer := occupant.FindClaude(procs, live[surface]); outer == nil || outer.PID != proc.PID {
		return nil
	}
	if h.Event == "end" {
		return eng.EndSession(dockName, bayID, surface, hook.SessionID)
	}
	return eng.RecordSession(dockName, bayID, surface, session)
}

// recordByAddress records the event of a conversation in a pane that recovery
// has made and not saved yet. It returns engine.ErrNoPaneAddress when the pane
// is not one, or the conversation's program is not the pane's.
func recordByAddress(eng *engine.Engine, procs []occupant.Process, event string, session manifest.AgentSession) error {
	pane, err := eng.Tmux.CurrentPaneID()
	if err != nil {
		return engine.ErrNoPaneAddress
	}
	pid, err := eng.Tmux.GetPanePID(pane)
	if err != nil {
		return engine.ErrNoPaneAddress
	}
	if outer := occupant.FindClaude(procs, pid); outer == nil || outer.PID != session.PID {
		return engine.ErrNoPaneAddress
	}
	if event == "end" {
		return eng.EndSessionByAddress(pane, session.ID)
	}
	return eng.RecordSessionByAddress(pane, session)
}

// otherAgents is the programs of the agents bay knows, except Claude.
func otherAgents() map[string]bool {
	programs := map[string]bool{}
	for name, agent := range config.KnownAgents {
		if name != agentClaude {
			programs[agent.Command] = true
		}
	}
	return programs
}

// hookPane is surfaceOfCurrentPane. Bay starts an agent before it saves the
// agent's pane, so a start waits for a pane that is new, that bay
// may have started a command in, and that is not in the manifest.
func hookPane(eng *engine.Engine, procs []occupant.Process, h agentSessionHook) (dock, bay, surface string, err error) {
	deadline := time.Now().Add(h.Wait)
	dock, bay, surface, err = surfaceOfCurrentPane(eng)
	if !errors.Is(err, errNotBayPane) || h.Event != "start" {
		return dock, bay, surface, err
	}
	pane, paneErr := eng.Tmux.CurrentPaneID()
	if paneErr != nil || !isNewPane(eng, pane, procs, h.Now) || !isLaunched(eng, pane) {
		return dock, bay, surface, err
	}
	for errors.Is(err, errNotBayPane) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
		dock, bay, surface, err = surfaceOfPane(eng, pane)
	}
	return dock, bay, surface, err
}

// isNewPane reports whether the pane's first process started within
// newPaneAge of now. A start time up to a second ahead of now counts, as
// some versions of ps give one.
func isNewPane(eng *engine.Engine, pane string, procs []occupant.Process, now time.Time) bool {
	pid, err := eng.Tmux.GetPanePID(pane)
	if err != nil {
		return false
	}
	for _, p := range procs {
		if p.PID == pid {
			age := now.Sub(p.Start)
			return age >= -time.Second && age <= newPaneAge
		}
	}
	return false
}

// isLaunched reports whether bay may have started a command in the pane: the
// pane is marked, or tmux cannot say.
func isLaunched(eng *engine.Engine, pane string) bool {
	value, err := eng.Tmux.GetPaneOption(pane, engine.LaunchedPaneOption)
	return err != nil || value == "1"
}
