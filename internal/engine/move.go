package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/quota"
	"github.com/commonfabric/bay/internal/running"
	"github.com/commonfabric/bay/internal/transcript"
)

// SurfaceMoveOptions names an agent pane and the target agent or login
// to move its work to in the same pane.
type SurfaceMoveOptions struct {
	Dock, Bay, Surface string
	// Agent names the target agent (for example "codex" or "antigravity").
	// Empty keeps the current agent if a same-program login is available,
	// or falls back via fallback_agents when all same-program logins are
	// at or above quota.FullAt.
	Agent string
	// Account names the target login in [accounts]. Empty lets the chooser
	// pick the best available login of the target program.
	Account string
	// Fresh allows starting a fresh session with a mechanical handoff
	// extract when moving between logins of the same Claude program.
	Fresh bool
	// Force moves a pane even when it is mid-turn or its login is not at
	// a usage limit or at or above quota.FullAt.
	Force bool
	// DataDir is bay's data directory where handoff files are saved.
	// Defaults to config.DefaultDataDir().
	DataDir string
	Now     time.Time
}

// SurfaceMoveResult describes what SurfaceMove did.
type SurfaceMoveResult struct {
	Item        string
	FromAgent   string
	FromAccount string
	ToAgent     string
	ToAccount   string
	HandoffPath string
	SameProgram bool
}

// SurfaceMove replaces the agent running in an existing pane with a new
// agent (or login) seeded from the item record, git state, a mechanical
// extract of the prior conversation (up to 40,000 characters), and the
// original transcript path.
//
// Quota queries (e.Logins.Choose) and handoff file creation run before
// taking the manifest lock so slow usage requests never block other bay
// commands or the monitor; pane state is re-checked under the dock lock
// before respawning.
func (e *Engine) SurfaceMove(opts SurfaceMoveOptions) (*SurfaceMoveResult, error) {
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	dataDir := opts.DataDir
	if dataDir == "" {
		dataDir = config.DefaultDataDir()
	}

	// Phase 1 (unlocked): inspect state, verify idle/low-quota, choose target,
	// and write the handoff file without holding the manifest lock.
	snap, err := e.LoadManifest()
	if err != nil {
		return nil, err
	}
	dock := snap.FindDock(opts.Dock)
	if dock == nil {
		return nil, fmt.Errorf("unknown dock %q", opts.Dock)
	}
	bay := dock.FindBayByID(opts.Bay)
	if bay == nil {
		return nil, fmt.Errorf("bay %q not found in dock %q", opts.Bay, opts.Dock)
	}
	s := bay.FindSurface(opts.Surface)
	if s == nil {
		return nil, fmt.Errorf("surface %q not found in bay %q", opts.Surface, opts.Bay)
	}
	if s.Type != manifest.SurfaceTypeAgent || s.Agent == nil || *s.Agent == "" {
		return nil, fmt.Errorf("surface %q is not an agent pane", s.Name)
	}

	fromAgent := *s.Agent
	fromAccount := s.Account
	fromProgram := e.Config.AgentProgram(fromAgent)

	pids, err := e.LiveSurfacePanePIDs(dock, bay, s.Name)
	if err != nil {
		return nil, err
	}
	if _, ok := pids[s.Name]; !ok || s.Tmux == nil || s.Tmux.PaneID == "" {
		return nil, fmt.Errorf("surface %q has no live pane; restore the bay's panes first", s.Name)
	}
	paneID := s.Tmux.PaneID
	cwd, ok := recoverBayCWD(dock, bay)
	if !ok {
		return nil, fmt.Errorf("bay %q has no folder on record", bay.ID)
	}

	runAgent := e.runningAgentFor(opts.Dock, opts.Bay, s.Name)
	fromLogin := currentSurfaceLogin(e.Config, fromProgram, s, runAgent)
	transcriptPath := ""
	if runAgent != nil && runAgent.File != "" {
		transcriptPath = runAgent.File
	}

	atLimit := isTranscriptAtLimit(transcriptPath, now)
	if !opts.Force {
		if !atLimit {
			waiting, err := e.Tmux.WaitingOrBellPaneIDs(opts.Dock)
			if err != nil || !waiting[paneID] {
				return nil, fmt.Errorf("surface %q appears to be mid-turn (not stopped at a usage limit or waiting for input); wait for its turn to finish or give --force", s.Name)
			}
			if err := e.requireLowQuota(fromProgram, fromLogin, s.Name, now); err != nil {
				return nil, err
			}
		}
	}

	toAgent, toAccount, err := e.resolveMoveTarget(opts.Dock, fromAgent, fromProgram, fromLogin, opts.Agent, opts.Account, now)
	if err != nil {
		return nil, err
	}
	toProgram := e.Config.AgentProgram(toAgent)
	sameProgram := fromProgram == toProgram
	if sameProgram && fromProgram == "claude" && !opts.Fresh {
		return nil, fmt.Errorf("use bay sf carry-on to resume a Claude conversation under another login, pass --fresh to move with a handoff extract, or --agent <other> to move to another program")
	}
	if !e.takesPrompt(toAgent) {
		return nil, fmt.Errorf("agent %q does not take a first instruction; cannot receive a handoff", toAgent)
	}
	if err := e.checkAccount(toAgent, toAccount); err != nil {
		return nil, err
	}

	handoffPath, err := e.writeMoveHandoff(dataDir, opts.Dock, bay, s, cwd, fromAgent, fromLogin, toAgent, toAccount, transcriptPath, now)
	if err != nil {
		return nil, fmt.Errorf("writing handoff: %w", err)
	}
	extraLoginArgs := e.loginArgs(toAgent, toAccount, cwd)

	// Phase 2 (locked): re-verify pane identity and idle status, respawn in place,
	// and persist the updated surface metadata.
	var res *SurfaceMoveResult
	err = e.withDock(opts.Dock, func(m *manifest.Manifest) error {
		dock := m.FindDock(opts.Dock)
		if dock == nil {
			return fmt.Errorf("unknown dock %q", opts.Dock)
		}
		bay := dock.FindBayByID(opts.Bay)
		if bay == nil {
			return fmt.Errorf("bay %q not found in dock %q", opts.Bay, opts.Dock)
		}
		s := bay.FindSurface(opts.Surface)
		if s == nil {
			return fmt.Errorf("surface %q not found in bay %q", opts.Surface, opts.Bay)
		}
		if s.Type != manifest.SurfaceTypeAgent || s.Agent == nil || *s.Agent != fromAgent || s.Account != fromAccount {
			return fmt.Errorf("surface %q changed while preparing the move; try again", s.Name)
		}
		if s.Tmux == nil || s.Tmux.PaneID != paneID {
			return fmt.Errorf("surface %q pane changed while preparing the move; try again", s.Name)
		}
		if !opts.Force && !atLimit {
			waiting, err := e.Tmux.WaitingOrBellPaneIDs(opts.Dock)
			if err != nil || !waiting[paneID] {
				return fmt.Errorf("surface %q started working while preparing the move; wait for its turn to finish or give --force", s.Name)
			}
		}

		prompt := moveOpeningPrompt(bay.Item, fromAgent, toAgent, handoffPath)
		agentArgs, launchArgs := e.resolvedAgentArgs(opts.Dock, toAgent, m)
		agentArgs = append(append([]string(nil), agentArgs...), extraLoginArgs...)
		agentCmd, err := e.buildAgentCommand(toAgent, agentArgs, launchArgs, prompt, false)
		if err != nil {
			return err
		}
		env, err := e.launchEnv(toAgent, toAccount)
		if err != nil {
			return err
		}
		if err := e.Tmux.RespawnPane(paneID, cwd, unsetPrefix(env.unset)+agentCmd, env.set); err != nil {
			return fmt.Errorf("starting %s in pane %q: %w", toAgent, s.Name, err)
		}

		target := toAgent
		s.Agent = &target
		s.Account = toAccount
		bay.LastActive = now.Unix()

		res = &SurfaceMoveResult{
			Item:        bay.Item,
			FromAgent:   fromAgent,
			FromAccount: fromAccount,
			ToAgent:     toAgent,
			ToAccount:   toAccount,
			HandoffPath: handoffPath,
			SameProgram: sameProgram,
		}
		return nil
	})
	return res, err
}

func (e *Engine) runningAgentFor(dock, bayID, surface string) *running.Agent {
	list := e.runningNow()
	if list == nil {
		return nil
	}
	p := list.Find(dock, bayID, surface)
	if p == nil {
		return nil
	}
	return p.Agent
}

func currentSurfaceLogin(cfg *config.Config, program string, s *manifest.Surface, runAgent *running.Agent) string {
	if runAgent != nil && runAgent.Login != "" {
		return runAgent.Login
	}
	if s.Account != "" {
		if _, dir, ok := cfg.AccountFolder(s.Account); ok {
			return dir
		}
	}
	return config.ProgramDefaultFolder(program)
}

func isTranscriptAtLimit(path string, now time.Time) bool {
	if path == "" {
		return false
	}
	lim := transcript.LastLimit(path, now)
	return lim != nil && (lim.End().IsZero() || now.Before(lim.End()))
}

func (e *Engine) requireLowQuota(program, login, surface string, now time.Time) error {
	if e.Logins != nil && login != "" {
		ch, ok := e.Logins.Choose(context.Background(), []quota.Candidate{{Program: program, Login: login}})
		if ok && ch.Reading.UsedAt(now) >= quota.FullAt {
			return nil
		}
	}
	return fmt.Errorf("surface %q is not stopped at a usage limit or at %.0f%%+ quota; give --force to move it anyway", surface, quota.FullAt)
}

func (e *Engine) resolveMoveTarget(dockName, fromAgent, fromProgram, fromLogin, reqAgent, reqAccount string, now time.Time) (string, string, error) {
	if reqAgent != "" {
		if err := e.validateAgentName(reqAgent); err != nil {
			return "", "", err
		}
		account := reqAccount
		if account == "" {
			_, account = e.chooseAgentAndAccount(dockName, reqAgent, true, true)
		}
		return reqAgent, account, nil
	}
	if reqAccount != "" {
		prog, _, ok := e.Config.AccountFolder(reqAccount)
		if !ok {
			return "", "", fmt.Errorf("account %q is not configured; add [accounts.%s] to the config", reqAccount, reqAccount)
		}
		if prog == fromProgram {
			return fromAgent, reqAccount, nil
		}
		return prog, reqAccount, nil
	}
	// Neither --agent nor --account specified: prefer another login of the
	// same program below FullAt, then walk fallback_agents.
	if e.Logins != nil {
		var otherSame []quota.Candidate
		for _, c := range LoginCandidates(e.Config, fromProgram) {
			if c.Login != fromLogin {
				otherSame = append(otherSame, c)
			}
		}
		if len(otherSame) > 0 {
			if ch, ok := e.Logins.Choose(context.Background(), otherSame); ok && ch.Reading.UsedAt(now) < quota.FullAt {
				return fromAgent, ch.Account, nil
			}
		}
		for _, fb := range e.Config.ResolvedFallbackAgents(dockName, fromAgent) {
			if !e.takesPrompt(fb) {
				continue
			}
			cands := LoginCandidates(e.Config, e.Config.AgentProgram(fb))
			if len(cands) == 0 {
				continue
			}
			if ch, ok := e.Logins.Choose(context.Background(), cands); ok && ch.Reading.UsedAt(now) < quota.FullAt {
				return fb, ch.Account, nil
			}
		}
	}
	return "", "", fmt.Errorf("no alternate login or fallback agent with quota below %.0f%% found; specify --agent or --account", quota.FullAt)
}

func (e *Engine) writeMoveHandoff(dataDir, dockName string, bay *manifest.Bay, s *manifest.Surface, cwd, fromAgent, fromLogin, toAgent, toAccount, transcriptPath string, now time.Time) (string, error) {
	var extract transcript.HandoffExtract
	if transcriptPath != "" {
		if ext, err := transcript.ExtractClaudeHandoff(transcriptPath, transcript.MaxHandoffChars); err == nil {
			extract = ext
		}
	}
	if len(extract.Messages) == 0 && extract.Summary == "" {
		conv := transcript.Reader{}.Gather(cwd)
		if !conv.IsEmpty() {
			extract = transcript.ExtractConversationHandoff(conv, transcript.MaxHandoffChars)
		}
	}

	branch, _ := e.Git.CurrentBranch(cwd)
	head, _ := e.Git.Head(cwd)
	dirty, _ := e.Git.IsDirty(cwd)
	changed, _ := e.Git.StatusCount(cwd)

	doc := transcript.FormatHandoffDoc(transcript.HandoffDocInput{
		Dock:           dockName,
		BayID:          bay.ID,
		Surface:        s.Name,
		Item:           bay.Item,
		CWD:            cwd,
		FromAgent:      fromAgent,
		FromLogin:      fromLogin,
		ToAgent:        toAgent,
		ToAccount:      toAccount,
		Branch:         branch,
		Head:           head,
		Dirty:          dirty,
		ChangedFiles:   changed,
		TranscriptPath: transcriptPath,
		Extract:        extract,
	})

	dir := filepath.Join(dataDir, "handoffs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	safeName := strings.NewReplacer("/", "-", ":", "-", " ", "-").Replace(fmt.Sprintf("%s-%s-%s-%d.md", dockName, bay.ID, s.Name, now.Unix()))
	path := filepath.Join(dir, safeName)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(doc), 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		return "", err
	}
	return path, nil
}

func moveOpeningPrompt(item, fromAgent, toAgent, handoffPath string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Continue the work in this bay (moved from %s to %s because of quota). Read the handoff file %s first — it has the git state, an extract of the earlier conversation, and the full transcript path.", fromAgent, toAgent, handoffPath)
	if item != "" {
		fmt.Fprintf(&b, " Then run `docket show %s` and continue from its record.", item)
	}
	return b.String()
}
