// Package engine implements bay's core business logic, coordinating
// config, manifest, tmux, and git operations.
package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/commonfabric/bay/internal/panes"
	"github.com/commonfabric/bay/internal/quota"
	"github.com/commonfabric/bay/internal/running"
)

// Engine is the core coordinator for all bay operations.
type Engine struct {
	// MayClose, when set, is asked before a bay or a dock is closed, and
	// its error is the refusal. Nothing was changed then.
	MayClose func() error

	// MayChangeGit, when set, is asked before a close that removes a
	// worktree changes anything, with the paths of the repository and the
	// worktree. Its error is the refusal.
	MayChangeGit func(paths ...string) error

	Config       *config.Config
	Panes        panes.Host
	Git          git.Interface
	configPath   string
	manifestPath string
	archivePath  string

	// CleanupProblem is why the last SyncAll left dead panes of some docks in
	// the record, or "".
	CleanupProblem string

	// Stderr is where warnings go. Nil is os.Stderr.
	Stderr io.Writer

	// RecoverFrom is the list of what ran in each pane, from which
	// recovery resumes each pane's conversation. With nil, or for a pane
	// the list does not name, an agent pane resumes its latest
	// conversation.
	RecoverFrom *running.List
	// Running returns the newest saved list of what runs in each pane, or
	// nil. Nil reads none.
	Running func() *running.List
	// RunningFresh makes a list of what runs in each pane now. It returns
	// nil when it cannot. Nil makes none.
	RunningFresh func() *running.List

	// DeferStarts makes recovery return the agents it would start in
	// RecoverResult.Starts, without starting them. SendStart starts one.
	DeferStarts bool

	// ItemWork reads docket's items and returns what each one, by name,
	// means for carrying its sessions on without being asked. Nil holds
	// nothing back.
	ItemWork func() (func(item string) ItemWork, error)

	// DocketState is docket's state directory, whose items are read when a
	// bay number is given out. Empty reads none.
	DocketState string

	// startWorker dispatches a detached prepare-worker process. Tests
	// override this to record calls without forking.
	startWorker func(exe string, args []string) error

	// processes returns the processes of the machine.
	processes func() ([]occupant.Process, error)

	// claudeAgent returns the Claude that runs as process pid, with its
	// conversation, or nil when Claude's files do not name it.
	claudeAgent func(pid int) (*running.Agent, error)

	// carryWait is how a carry-on waits for Claude to start.
	carryWait startWait

	// ancestors returns this process and the processes above it.
	ancestors func() (map[int]bool, error)

	// Losing, when set, is told what a forced close of a bay loses, before
	// anything is removed.
	Losing func(dockName, bayID, losses string)

	// FolderLeft, when set, is told of the folder of a worktree that a forced
	// close of a bay could not remove. The bay is closed all the same.
	FolderLeft func(dockName, bayID, path string, err error)

	// BaysClosed, when set, is called with the bays other than home that
	// have been closed, as dock/bay, before their windows are killed. A
	// command that closes several bays calls it once for all of them.
	BaysClosed func(refs []string)

	// ItemCleanup, when set, says what docket has of a bay's item: whether
	// docket marked the item, when it was closed, for cleanup to decide
	// about its bays. An error says that docket could not be read.
	ItemCleanup func(item string) (marked bool, err error)

	// ItemOpen, when set, returns an error when a bay that names the item
	// current is not to be given item, because docket has it as closed. A
	// bay may be given again the item it has, by any of its names.
	ItemOpen func(item, current string) error

	// Logins, when set, chooses the login an agent started with no account
	// runs under. Nil starts it under the program's default login.
	Logins interface {
		Choose(ctx context.Context, cands []quota.Candidate) (quota.Choice, bool)
	}

	// SharedMemory, when set, returns the memory folder a Claude agent
	// under the login in folder login, working in cwd, is to use so that it
	// shares the memories of the login in folder main, or "" for its own.
	// It is called before an agent starts under a login other than the
	// default.
	SharedMemory func(login, main, cwd string) (string, error)

	// closedBatch holds closed bays for BaysClosed while a command that
	// closes several bays runs; see batchClosed.
	closedBatch *[]string
}

// reportClosed passes a closed bay to BaysClosed, or holds it while a
// batch is open.
func (e *Engine) reportClosed(ref string) {
	if e.closedBatch != nil {
		*e.closedBatch = append(*e.closedBatch, ref)
		return
	}
	if e.BaysClosed != nil {
		e.BaysClosed([]string{ref})
	}
}

// batchClosed holds the bays closed from now on. The function it returns
// passes them to BaysClosed in one call. Within a batch already open it
// does nothing.
func (e *Engine) batchClosed() (flush func()) {
	if e.closedBatch != nil {
		return func() {}
	}
	var refs []string
	e.closedBatch = &refs
	return func() {
		e.closedBatch = nil
		if len(refs) > 0 && e.BaysClosed != nil {
			e.BaysClosed(refs)
		}
	}
}

// New creates a new Engine.
func New(cfg *config.Config, configPath, manifestPath, archivePath string, p panes.Host, g git.Interface) *Engine {
	e := &Engine{
		Config:       cfg,
		configPath:   configPath,
		manifestPath: manifestPath,
		archivePath:  archivePath,
		Panes:        p,
		Git:          g,
		startWorker:  startWorkerProcess,
		processes:    occupant.RealSystem{}.Processes,
		carryWait:    carryOnWait,
		claudeAgent:  runningClaude,
	}
	e.ancestors = sync.OnceValues(func() (map[int]bool, error) {
		procs, err := e.processes()
		if err != nil {
			return nil, err
		}
		return ancestorsOf(os.Getpid(), procs), nil
	})
	return e
}

// LoadManifest loads the manifest, creating an empty one if it doesn't exist.
// Callers that mutate the manifest should prefer withManifest so the full
// read-modify-write cycle stays atomic under a file lock.
func (e *Engine) LoadManifest() (*manifest.Manifest, error) {
	m, err := manifest.Load(e.manifestPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return manifest.New(), nil
		}
		return nil, err
	}
	return m, nil
}

// withManifest loads the manifest, passes it to fn for modification, and saves.
// The entire read-modify-write cycle is done under a file lock. fn may change
// any part of the manifest; a change to one dock uses withDock.
func (e *Engine) withManifest(fn func(m *manifest.Manifest) error) error {
	return manifest.LockedUpdate(e.manifestPath, fn)
}

// withManifestMaybe loads the manifest, passes it to fn, and saves only if fn reports changes.
func (e *Engine) withManifestMaybe(fn func(m *manifest.Manifest) (bool, error)) error {
	return manifest.LockedUpdateMaybe(e.manifestPath, fn)
}

// withDock is withManifest for a change to the one dock named dock. A
// change to any other part of the manifest is refused.
func (e *Engine) withDock(dock string, fn func(m *manifest.Manifest) error) error {
	return e.withDockMaybe(dock, func(m *manifest.Manifest) (bool, error) {
		return true, fn(m)
	})
}

// withDockMaybe is withManifestMaybe for a change to the one dock named
// dock.
func (e *Engine) withDockMaybe(dock string, fn func(m *manifest.Manifest) (bool, error)) error {
	return manifest.UpdateDock(e.manifestPath, dock, func(m *manifest.Manifest, _ *manifest.Dock) (bool, error) {
		return fn(m)
	})
}

// withDockAndItems is withDock for a change that also keeps a rule that
// spans docks: one primary bay for each docket item, or bay numbers that
// are unique over all docks.
func (e *Engine) withDockAndItems(dock string, fn func(m *manifest.Manifest) error) error {
	return manifest.UpdateDockAndItems(e.manifestPath, dock, func(m *manifest.Manifest, _ *manifest.Dock) (bool, error) {
		return true, fn(m)
	})
}

// SaveConfig writes the current config to disk.
func (e *Engine) SaveConfig() error {
	if e.configPath == "" {
		return nil
	}
	return config.Save(e.configPath, e.Config)
}

// ReloadConfig re-reads the config file into e.Config so a long-running
// process (the monitor) picks up edits — e.g. enabling auto-descriptions
// via `bay setup` — without a restart. On read/parse error or with no
// config path, the existing config is kept.
func (e *Engine) ReloadConfig() error {
	if e.configPath == "" {
		return nil
	}
	cfg, err := config.Load(e.configPath)
	if err != nil {
		return err
	}
	e.Config = cfg
	return nil
}

// resolvedDockAgent returns the effective agent for a dock,
// checking config overrides first, then the manifest default.
func (e *Engine) resolvedDockAgent(dockName string, m *manifest.Manifest) string {
	dock := m.FindDock(dockName)
	manifestDefault := ""
	if dock != nil {
		manifestDefault = dock.Agent
	}
	return e.Config.ResolvedDockAgent(dockName, manifestDefault)
}

// resolvedAgentArgs returns the effective args for a specific agent in
// a dock: persistent args (every invocation) and launch-only args
// (fresh launches, dropped on resume — e.g. --model).
func (e *Engine) resolvedAgentArgs(dockName, agentName string, m *manifest.Manifest) (args, launchArgs []string) {
	dock := m.FindDock(dockName)
	var manifestDefault map[string][]string
	if dock != nil {
		manifestDefault = dock.AgentArgs
	}
	return e.Config.ResolvedAgentArgs(dockName, agentName, manifestDefault),
		e.Config.ResolvedAgentLaunchArgs(dockName, agentName)
}

var validNameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// ValidateName checks that a name matches the naming constraints.
func ValidateName(name string) error {
	if !validNameRe.MatchString(name) {
		return fmt.Errorf("invalid name %q: must match [a-zA-Z0-9_-]+", name)
	}
	return nil
}

// ValidateDockName extends ValidateName by reserving names that begin
// with "_" for tmux sessions that bay makes for itself, such as the docket
// view's. A dock's tmux session has the dock's name.
func ValidateDockName(name string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	if strings.HasPrefix(name, "_") {
		return fmt.Errorf("invalid dock name %q: names beginning with _ are reserved for bay's own tmux sessions", name)
	}
	return nil
}

// ValidateBayName extends ValidateName by reserving generated bay ID
// patterns (^b[1-9]\d*$ and legacy ^w[1-9]\d*$) plus the reserved home
// handle. Bay IDs and Names share the same identifier namespace, so allowing
// a Name to look like an ID or reserved target would create ambiguous CLI
// references. Names like b1 / w1 / home are rejected; b0, w01, my-w1, bay1,
// W1 are fine.
func ValidateBayName(name string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	if manifest.IsBayID(name) {
		return fmt.Errorf("invalid bay name %q: matches a reserved bay ID pattern (^b[1-9]\\d*$ or ^w[1-9]\\d*$); pick a different name", name)
	}
	if manifest.IsReservedBayID(name) {
		return fmt.Errorf("invalid bay name %q: reserved for the dock's home pseudo-bay; pick a different name", name)
	}
	return nil
}

// MaxDescriptionFirstLineLen caps the first line of a bay description.
// The first line is the glanceable label — shown in picker, ls/tree, and the
// M-/ flash — and competes with other metadata for terminal width.
const MaxDescriptionFirstLineLen = 80

// MaxDescriptionLen caps the total description length (first line plus
// optional body). The body is opt-in context for return-to-bay recall
// and is surfaced only via the M-? popup and JSON output.
const MaxDescriptionLen = 2000

// DescriptionFirstLine returns the first line of a description (the part
// before the first newline), or the whole string if it is single-line.
// Used in contexts where descriptions must fit on one row (picker, ls/tree,
// flash).
func DescriptionFirstLine(desc string) string {
	first, _, _ := strings.Cut(desc, "\n")
	return first
}

// ValidateDescription rejects descriptions with disallowed control characters,
// a first line longer than MaxDescriptionFirstLineLen, or total length
// exceeding MaxDescriptionLen. Newlines are allowed (for the optional body);
// carriage returns and tabs are not. An empty string is valid and means
// "clear".
func ValidateDescription(desc string) error {
	if len(desc) > MaxDescriptionLen {
		return fmt.Errorf("description too long (%d > %d)", len(desc), MaxDescriptionLen)
	}
	first := DescriptionFirstLine(desc)
	if len(first) > MaxDescriptionFirstLineLen {
		return fmt.Errorf("description first line too long (%d > %d)", len(first), MaxDescriptionFirstLineLen)
	}
	for _, r := range desc {
		if r == '\r' || r == '\t' {
			return fmt.Errorf("description must not contain tabs or carriage returns")
		}
	}
	return nil
}

func uniqueBayName(dock *manifest.Dock, current *manifest.Bay, base string) string {
	candidate := base
	for i := 2; ; i++ {
		existing := dock.FindBay(candidate)
		if existing == nil || existing == current {
			return candidate
		}
		candidate = fmt.Sprintf("%s-%d", base, i)
	}
}

// isPlaceholderName reports whether a bay's Name is a placeholder
// — empty, meaning Name has never been set. Sync's auto-rename fills
// from the branch only when Name is a placeholder; user-set Names are
// sticky.
//
// We also treat generated ID-shaped names (^b[1-9]\d*$ or legacy
// ^w[1-9]\d*$) as placeholders so that
// any pre-Phase-6 manifest still in the wild (where unbranched bays
// got w<N> Names from the old path-basename default) gets its Name filled
// from the branch on next sync, rather than carrying a stale ID-shaped
// label that ValidateBayName would now reject for new entries.
func isPlaceholderName(name string) bool {
	return name == "" || manifest.IsBayID(name)
}

// abbreviateBranch strips common prefixes from branch names for display.
// The result is sanitized to be a valid display name.
func abbreviateBranch(branch string) string {
	prefixes := []string{
		"feature/", "fix/", "chore/", "bugfix/", "hotfix/",
		"release/", "refactor/", "docs/", "test/", "ci/",
	}
	name := branch
	for _, p := range prefixes {
		if strings.HasPrefix(branch, p) {
			name = branch[len(p):]
			break
		}
	}
	// Sanitize: replace invalid characters with hyphens
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteRune('-')
		}
	}
	result := b.String()
	// Trim leading/trailing hyphens and collapse multiple hyphens
	for strings.Contains(result, "--") {
		result = strings.ReplaceAll(result, "--", "-")
	}
	result = strings.Trim(result, "-")
	if result == "" {
		return branch // fallback to raw branch if sanitization empties it
	}
	// Names that match a reserved generated bay ID pattern (^b[1-9]\d*$,
	// legacy ^w[1-9]\d*$) or a reserved bay target are rejected by
	// ValidateBayName, so branches like fix/b1, fix/w1, or feature/home
	// would otherwise produce an unnameable bay.
	// Prefix so the result is always a legal Name.
	if manifest.IsBayID(result) || manifest.IsReservedBayID(result) {
		result = branchAbbrevReservedPrefix + result
	}
	return result
}

// branchAbbrevReservedPrefix is prepended to abbreviateBranch results that
// would otherwise collide with a reserved bay ID pattern. "br-"
// reads as a hint that the Name was branch-derived.
const branchAbbrevReservedPrefix = "br-"

// launchSurfaceInTmux launches the appropriate command in a tmux pane
// based on the surface type and returns a populated Surface.
// Used by bay creation and surface add operations. When resume is
// true and the surface is an agent, the agent is launched with its
// configured resume_args so the prior session is picked up.
func (e *Engine) launchSurfaceInTmux(tmuxPaneID, dockName string, surfaceType manifest.SurfaceType, agent, account, cmd, cwd string, agentArgs, launchArgs []string, prompt string, resume bool) (manifest.Surface, error) {
	s := manifest.Surface{
		Type:    surfaceType,
		Backend: manifest.SurfaceBackendTmux,
		Tmux:    &manifest.TmuxAttrs{},
	}

	switch surfaceType {
	case manifest.SurfaceTypeAgent:
		s.Agent = &agent
		s.Account = account
		agentArgs = append(slices.Clip(agentArgs), e.loginArgs(agent, account, cwd)...)
		agentCmd, err := e.buildAgentCommand(agent, agentArgs, launchArgs, prompt, resume)
		if err != nil {
			return manifest.Surface{}, err
		}
		env, err := e.launchEnv(agent, account)
		if err != nil {
			return manifest.Surface{}, err
		}
		if err := e.Panes.Restart(tmuxPaneID, cwd, unsetPrefix(env.unset)+agentCmd, env.set); err != nil {
			return manifest.Surface{}, fmt.Errorf("starting the agent: %w", err)
		}
	case manifest.SurfaceTypeCmd:
		s.Command = &cmd
		if err := e.Panes.Restart(tmuxPaneID, cwd, cmd, nil); err != nil {
			return manifest.Surface{}, fmt.Errorf("starting the command: %w", err)
		}
	case manifest.SurfaceTypeShell:
		// Shell — no command to send.
	case manifest.SurfaceTypeEditor:
		if cmd != "" {
			s.Command = &cmd
			// Use RespawnPane so the pane dies when the editor exits,
			// rather than falling back to a shell.
			if err := e.Panes.Restart(tmuxPaneID, cwd, cmd, nil); err != nil {
				return manifest.Surface{}, fmt.Errorf("starting the editor: %w", err)
			}
		}
	}

	return s, nil
}

// mayClose is MayClose, or nil when that is not set.
func (e *Engine) mayClose() error {
	if e.MayClose == nil {
		return nil
	}
	return e.MayClose()
}
