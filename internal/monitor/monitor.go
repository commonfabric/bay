// Package monitor provides background detection of agent panes waiting for user input.
// It reads the manifest to find windows with agent/cmd panes, captures their content,
// checks for configured patterns, and sets tmux window styles/options to highlight waiting windows.
//
// This is the legacy approach to waiting detection. Agents that send a terminal bell
// (codex natively, claude via a PermissionRequest hook) are detected directly by tmux's
// window_bell_flag without needing the monitor. The monitor remains useful as a fallback
// for agents that don't send bells. It may be removed if all supported agents adopt
// bell-based signaling.
package monitor

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/commonfabric/bay/internal/backup"
	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/panes"
	"github.com/commonfabric/bay/internal/running"
)

// ansiRE matches ANSI escape sequences: CSI sequences, OSC sequences, and simple escapes.
var ansiRE = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]|\x1b\].*?\x07|\x1b[^[\]]`)

const (
	// captureLinesCount is how many lines to capture from each pane.
	captureLinesCount = 20

	// MergeCheckCycles is how many check cycles between merge detection runs.
	// With a default 3-second interval, 100 cycles = ~5 minutes.
	MergeCheckCycles = 100

	// DescribeCheckCycles is how many check cycles between auto-description
	// dispatch rounds (~5 minutes at the default interval). See
	// docs/design/auto-descriptions.md.
	DescribeCheckCycles = 100

	// RunningCheckCycles is how many check cycles between checks of
	// whether the list of what runs in each pane is due (~1 minute at the
	// default interval).
	RunningCheckCycles = 20

	// describeMinInterval is the base cadence for re-describing a bay: the
	// floor when the user has touched it since the last run, and the
	// starting interval for probing agent-only activity the monitor can't
	// see. It bounds the cheap transcript reads each dispatched worker does.
	describeMinInterval = 10 * 60

	// describeMaxInterval caps the backoff: a bay that keeps coming back
	// unchanged is re-probed at most this often (until it falls out of the
	// activity window), instead of every describeMinInterval forever.
	describeMaxInterval = 60 * 60

	// describeMaxPerCycle caps describe workers dispatched per round, so a
	// monitor restart with many eligible bays doesn't spawn a herd.
	describeMaxPerCycle = 4

	// activityWindow is how long a bay must have been active to
	// trigger fetch + merge checks (2 hours in seconds).
	activityWindow = 2 * 60 * 60

	prepareLogRetention     = 14 * 24 * time.Hour
	prepareLogPruneInterval = 23 * time.Hour
)

// Monitor watches agent panes for input prompts and highlights their tmux windows.
// It also periodically detects PR numbers for bays with branches.
type Monitor struct {
	host         panes.Host
	git          git.Interface
	manifestPath string
	patternsPath string
	pidPath      string
	intervalSecs int
	// configFile is the config file that Start passes to the monitor it
	// starts. Empty starts it without --config.
	configFile string
	// noServerSince is when tmux first reported no server in the current
	// run of such reports. Zero while the server runs.
	noServerSince time.Time
	// noSessionsSince is when no recorded dock was first found to have its
	// tmux session, in the current run of such checks. Zero while one has.
	noSessionsSince time.Time
	// sessionsCheckedAt is when the docks' sessions were last looked for.
	sessionsCheckedAt time.Time

	runtimeStatusPath string
	runtimeVersion    string
	runtimeStatus     RuntimeStatus

	// engine, if set, has its SyncAll() called at the start of every
	// CheckOnce cycle so that branch changes (and the resulting tmux
	// window renames) propagate without waiting for a CLI command.
	// Optional — when nil, the monitor still does prompt detection
	// and PR/merge probing on its own cadence.
	engine *engine.Engine
	// cleanupProblem is the engine's CleanupProblem that was logged last.
	cleanupProblem string
	log            io.Writer // the monitor's error output

	// cleanup, if set, closes the bays of closed items. It runs git and
	// gh, so it runs apart from the prompt checks, one run at a time.
	cleanup   func()
	cleaning  atomic.Bool
	cleanupAt time.Time

	// stopping is set once the monitor is to stop. changes counts the
	// changes that a cleanup is making; none is added once stopping is set.
	stopMu   sync.Mutex
	stopping bool
	changes  sync.WaitGroup

	// attend, if set, starts the program that reports the items nobody
	// moves. attendAt is when it was last started, and attendProblem why it
	// could not be, as it was written to the log.
	attend        func() error
	attendAt      time.Time
	attendProblem string

	// lock is the file Lock locked. Holding it here keeps the file from
	// being closed, and the lock let go, when it is garbage collected.
	lock *os.File

	// carryOnProblem is the last error of finishing carry-ons that was
	// written to the log.
	carryOnProblem string
	// carryOnTried is when a carry-on was last started for each stopped
	// pane, keyed by the pane and its notice.
	carryOnTried map[string]time.Time
	// carryOnHeld is why stopped panes were last not carried on, as it was
	// written to the log.
	carryOnHeld string
	// ownerProblem is why it was last not known whose bays the tmux server
	// has, as it was written to the log.
	ownerProblem string

	// tracked records which windows currently carry the monitor's red
	// window-status-style, so we skip re-applying the style and know which
	// windows to clear when their prompt goes away. It does NOT gate the
	// @bay-waiting flag: that is re-asserted every cycle because the
	// after-select-window hook clears it behind our back (see setHighlight).
	tracked map[string]bool
	// owners has, for each tracked window, the owner it was marked as a
	// window of. The mark is cleared only while the window is still that
	// owner's.
	owners map[string]panes.Owner

	// cycle counts check cycles for cadence-gated operations.
	cycle int

	// binaryMTime is the mtime of the bay executable at monitor start.
	// If a later tick sees a different mtime, the binary has been
	// replaced (e.g., by `go install` or a package upgrade) and the
	// monitor exec's itself in place to load the new code. Zero means
	// "not yet recorded."
	binaryMTime time.Time
}

// New creates a new Monitor without git support (PR detection disabled).
func New(h panes.Host, manifestPath, patternsPath, pidPath string, intervalSecs int) *Monitor {
	return &Monitor{
		host:         h,
		manifestPath: manifestPath,
		patternsPath: patternsPath,
		pidPath:      pidPath,
		intervalSecs: intervalSecs,
		tracked:      make(map[string]bool),
		owners:       make(map[string]panes.Owner),
	}
}

// NewWithGit creates a Monitor with git support for background PR detection.
func NewWithGit(h panes.Host, g git.Interface, manifestPath, patternsPath, pidPath string, intervalSecs int) *Monitor {
	m := New(h, manifestPath, patternsPath, pidPath, intervalSecs)
	m.git = g
	return m
}

// SetEngine attaches an engine whose SyncAll() will run at the start of
// every CheckOnce cycle. Pass nil to disable. Used by the CLI to wire
// background branch detection into the same process that already does
// prompt-waiting detection.
func (m *Monitor) SetEngine(e *engine.Engine) {
	m.engine = e
}

// CleanupInterval is the least time from the start of one cleanup of closed
// items' bays to the start of the next. It is less than the monitor's tick
// of 3 seconds, so that with that tick a cleanup can start at every tick.
const CleanupInterval = 2 * time.Second

// SetCleanup sets what closes the bays of closed items. Nothing does when
// it is not set.
func (m *Monitor) SetCleanup(run func()) { m.cleanup = run }

// Stopping reports whether the monitor was asked to stop. A cleanup that
// runs then begins no further bay.
func (m *Monitor) Stopping() bool {
	m.stopMu.Lock()
	defer m.stopMu.Unlock()
	return m.stopping
}

// Change runs do, which changes something for a cleanup, and Run does not
// return until do has. Once the monitor is stopping, Change does nothing.
// What a cleanup does outside Change changes no bay, and the monitor exits
// without waiting for it.
func (m *Monitor) Change(do func()) {
	m.stopMu.Lock()
	if m.stopping {
		m.stopMu.Unlock()
		return
	}
	m.changes.Add(1)
	m.stopMu.Unlock()
	defer m.changes.Done()
	do()
}

// beginStop makes Stopping report true and Change do nothing.
func (m *Monitor) beginStop() {
	m.stopMu.Lock()
	defer m.stopMu.Unlock()
	m.stopping = true
}

// AttendInterval is how long after a start of the program that reports the
// items nobody moves the next is.
const AttendInterval = 10 * time.Minute

// SetAttend sets what starts the program that reports the items nobody
// moves.
func (m *Monitor) SetAttend(start func() error) { m.attend = start }

// dispatchAttendIfDue starts that program when AttendInterval has passed.
func (m *Monitor) dispatchAttendIfDue(now time.Time) {
	if m.attend == nil || now.Sub(m.attendAt) < AttendInterval {
		return
	}
	m.attendAt = now
	m.logChange(&m.attendProblem, "reports of unattended items", m.attend())
}

// dispatchCleanup starts the cleanup unless one runs or ran lately.
func (m *Monitor) dispatchCleanup(now time.Time) {
	if m.cleanup == nil || m.Stopping() || now.Sub(m.cleanupAt) < CleanupInterval || !m.cleaning.CompareAndSwap(false, true) {
		return
	}
	m.cleanupAt = now
	go func() {
		defer m.cleaning.Store(false)
		m.cleanup()
	}()
}

// logCleanupProblem writes the engine's cleanup problem when it changes.
func (m *Monitor) logCleanupProblem() {
	problem := m.engine.CleanupProblem
	if problem == m.cleanupProblem {
		return
	}
	m.cleanupProblem = problem
	if problem == "" {
		problem = "works again"
	}
	w := m.log
	if w == nil {
		w = os.Stderr
	}
	fmt.Fprintf(w, "%s cleanup: %s\n", time.Now().Format(time.RFC3339), problem)
}

// logChange writes err to the log under the name what when it differs from
// last, which it sets.
func (m *Monitor) logChange(last *string, what string, err error) {
	problem := ""
	if err != nil {
		problem = strings.ReplaceAll(err.Error(), "\n", "; ")
	}
	if problem == *last {
		return
	}
	*last = problem
	if problem == "" {
		problem = "works again"
	}
	w := m.log
	if w == nil {
		w = os.Stderr
	}
	fmt.Fprintf(w, "%s %s: %s\n", time.Now().Format(time.RFC3339), what, problem)
}

// SetConfigFile sets the config file that Start passes to the monitor it
// starts with --config.
func (m *Monitor) SetConfigFile(path string) { m.configFile = path }

// NoServerLimit is how long tmux must go on reporting no server before
// Run returns. The next bay command that starts the monitor starts it
// again.
var NoServerLimit = 2 * time.Minute

// ErrNoServer is returned by Run when tmux has reported no server for
// NoServerLimit.
var ErrNoServer = errors.New("the tmux server is gone")

// serverGone reports whether tmux has reported no server at every check
// since at least NoServerLimit before now. A check that tmux answers with
// another error neither starts nor ends that time.
func (m *Monitor) serverGone(now time.Time) bool {
	running, err := m.host.Running()
	if err != nil {
		return false
	}
	if running {
		m.noServerSince = time.Time{}
		return false
	}
	if m.noServerSince.IsZero() {
		m.noServerSince = now
	}
	return now.Sub(m.noServerSince) >= NoServerLimit
}

// NoSessionsLimit is how long no recorded dock may have its tmux session
// before Run returns.
var NoSessionsLimit = 10 * time.Minute

// sessionsCheckInterval is the least time between two looks for the docks'
// sessions.
const sessionsCheckInterval = time.Minute

// ErrNoSessions is returned by Run when no recorded dock has had its tmux
// session for NoSessionsLimit.
var ErrNoSessions = errors.New("no dock has a tmux session")

// ErrDataFolderGone is returned by Run when bay's data folder was removed
// or replaced.
var ErrDataFolderGone = errors.New("bay's data folder is gone")

// EndedItself reports whether err is one that Run returns when the monitor
// has nothing to watch.
func EndedItself(err error) bool {
	return ofOtherOwner(err) || errors.Is(err, ErrNoServer) || errors.Is(err, ErrNoSessions) || errors.Is(err, ErrDataFolderGone)
}

// sessionsGone reports whether no recorded dock has had its tmux session at
// every check since at least NoSessionsLimit before now. A check that the
// manifest or tmux does not answer neither starts nor ends that time.
func (m *Monitor) sessionsGone(now time.Time) bool {
	if m.manifestPath == "" || now.Sub(m.sessionsCheckedAt) < sessionsCheckInterval {
		return false
	}
	m.sessionsCheckedAt = now
	mf, err := manifest.Load(m.manifestPath)
	if err != nil {
		return false
	}
	unanswered := false
	for i := range mf.Docks {
		runs, err := engine.DockSessionRuns(m.host, &mf.Docks[i])
		if runs {
			m.noSessionsSince = time.Time{}
			return false
		}
		unanswered = unanswered || err != nil
	}
	// has-session fails in the same way for a missing session and for a
	// server that cannot be reached, so the server is asked too.
	if running, err := m.host.Running(); unanswered || err != nil || !running {
		return false
	}
	if m.noSessionsSince.IsZero() {
		m.noSessionsSince = now
	}
	return now.Sub(m.noSessionsSince) >= NoSessionsLimit
}

// dataFolder is the folder that has the PID file and the lock.
func (m *Monitor) dataFolder() string { return filepath.Dir(m.pidPath) }

// dataFolderGone reports whether the data folder does not exist, or is
// another folder than started, which is what it was when Run began. An
// error other than that it does not exist is not taken to mean either.
func (m *Monitor) dataFolderGone(started os.FileInfo) bool {
	if m.pidPath == "" {
		return false
	}
	info, err := os.Stat(m.dataFolder())
	if err != nil {
		return errors.Is(err, fs.ErrNotExist)
	}
	return started != nil && !os.SameFile(started, info)
}

// nothingToWatch returns why the monitor ends itself now, or nil.
func (m *Monitor) nothingToWatch(folder os.FileInfo, now time.Time) error {
	switch {
	case m.dataFolderGone(folder):
		return ErrDataFolderGone
	case m.serverGone(now):
		return ErrNoServer
	case m.sessionsGone(now):
		return ErrNoSessions
	}
	return nil
}

// SetRuntimeStatus enables monitor-owned runtime metadata.
func (m *Monitor) SetRuntimeStatus(path, version string) {
	m.runtimeStatusPath = path
	m.runtimeVersion = version
}

// Run is the main loop. It periodically checks all windows. It returns
// when ctx is cancelled. It returns ErrNoServer once tmux has reported no
// server for NoServerLimit, ErrNoSessions once no recorded dock has had its
// tmux session for NoSessionsLimit, and ErrDataFolderGone once the data
// folder was removed or replaced. It returns an OtherOwnerError, before it
// checks any window, when the tmux server has the bays of another data
// folder. In each case a cleanup that runs begins no further change, and Run
// returns once a change that has begun is finished. It does not wait for
// the cleanup's checks, so the process is to exit after Run returns. The
// runtime status file is removed only while it names this process.
func (m *Monitor) Run(ctx context.Context) error {
	if err := m.CheckOwner(); ofOtherOwner(err) {
		return err
	}
	if m.runtimeStatusPath != "" {
		defer m.removeOwnRuntimeStatus()
	}
	defer func() {
		m.beginStop()
		m.changes.Wait()
	}()
	// A cleanup is told of the stop at once, and not only after the check
	// cycle that runs beside it.
	defer context.AfterFunc(ctx, m.beginStop)()
	folder, _ := os.Stat(m.dataFolder())
	// Resolve and stash the executable path once. Record the mtime
	// baseline before the loop so a replacement landing during the
	// first interval isn't silently adopted as the new baseline.
	exe, _ := os.Executable()
	if exe != "" {
		m.recordBinaryMTime(exe)
		m.initializeRuntimeStatus(exe, time.Now())
	}
	interval := time.Duration(m.intervalSecs) * time.Second
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			// A tick can be ready together with the cancellation.
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := m.nothingToWatch(folder, time.Now()); err != nil {
				return err
			}
			// The server can be another one than at the last check.
			ownerErr := m.CheckOwner()
			if ofOtherOwner(ownerErr) {
				return ownerErr
			}
			before := m.ownerProblem
			m.logChange(&m.ownerProblem, "nothing is checked while it is not known whose bays the tmux server has", ownerErr)
			if m.ownerProblem != before {
				m.noteIdle(exe, m.ownerProblem, time.Now())
			}
			// If the bay binary has been replaced, exec the new one
			// in place. syscall.Exec preserves the PID and falls
			// through on failure (ENOENT mid-swap, etc.) so the next
			// tick retries. Workers still running would keep this PID
			// as their parent but lose the goroutines waiting on them,
			// and stay defunct once they exit, so hold the exec until
			// they have been reaped.
			if exe != "" && m.hasBinaryChanged(exe) && engine.WorkersInFlight() == 0 && !m.cleaning.Load() {
				_ = syscall.Exec(exe, os.Args, os.Environ())
			}
			// Errors during a check cycle are non-fatal; we log and continue.
			// Nothing is checked while it is not known whose bays the
			// server has.
			if ownerErr == nil {
				_ = m.CheckOnce()
			}
			m.refreshRuntimeStatusIfDue(exe, time.Now())
		}
	}
}

// recordBinaryMTime stats path and stores its mtime as the baseline.
// Stat errors leave the baseline zeroed, and hasBinaryChanged then
// returns false until a later recordBinaryMTime call succeeds.
func (m *Monitor) recordBinaryMTime(path string) {
	info, err := os.Stat(path)
	if err != nil {
		return
	}
	m.binaryMTime = info.ModTime()
}

// hasBinaryChanged reports whether path's current mtime differs from
// the baseline set by recordBinaryMTime. Returns false before the
// baseline is recorded or on transient stat errors, so a flaky moment
// can't trigger a spurious restart.
func (m *Monitor) hasBinaryChanged(path string) bool {
	if m.binaryMTime.IsZero() {
		return false
	}
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	return !info.ModTime().Equal(m.binaryMTime)
}

func (m *Monitor) initializeRuntimeStatus(exe string, now time.Time) {
	if m.runtimeStatusPath == "" || m.runtimeVersion == "" {
		return
	}
	pid := os.Getpid()
	startedAt := now
	generation := 1
	if previous, err := ReadRuntimeStatus(m.runtimeStatusPath); err == nil && previous.PID == pid {
		if !previous.StartedAt.IsZero() {
			startedAt = previous.StartedAt
		}
		if previous.Generation > 0 {
			generation = previous.Generation + 1
		}
	}
	m.runtimeStatus = RuntimeStatus{
		Schema:     runtimeStatusSchema,
		PID:        pid,
		Version:    m.runtimeVersion,
		StartedAt:  startedAt,
		LastSeenAt: now,
		Generation: generation,
	}
	_ = m.writeRuntimeStatus(exe, now)
}

// removeOwnRuntimeStatus removes the runtime status file if it names this
// process. A file another monitor wrote is left in place.
func (m *Monitor) removeOwnRuntimeStatus() {
	status, err := ReadRuntimeStatus(m.runtimeStatusPath)
	if err != nil || status.PID != os.Getpid() {
		return
	}
	_ = os.Remove(m.runtimeStatusPath)
}

// noteIdle writes why nothing is checked, or "", to the runtime status file.
func (m *Monitor) noteIdle(exe, why string, now time.Time) {
	m.runtimeStatus.Idle = why
	if m.runtimeStatusPath == "" || exe == "" || m.runtimeStatus.PID == 0 {
		return
	}
	_ = m.writeRuntimeStatus(exe, now)
}

func (m *Monitor) refreshRuntimeStatusIfDue(exe string, now time.Time) {
	if m.runtimeStatusPath == "" || exe == "" || m.runtimeStatus.PID == 0 {
		return
	}
	if now.Sub(m.runtimeStatus.LastSeenAt) < RuntimeStatusHeartbeat {
		return
	}
	_ = m.writeRuntimeStatus(exe, now)
}

func (m *Monitor) writeRuntimeStatus(exe string, now time.Time) error {
	identity, err := CurrentBinaryIdentity(exe)
	if err != nil {
		return err
	}
	m.runtimeStatus.LastSeenAt = now
	m.runtimeStatus.BinaryIdentity = identity
	return WriteRuntimeStatusAtomic(m.runtimeStatusPath, m.runtimeStatus)
}

// CheckOnce runs a single check cycle: reload patterns, read manifest, check all windows.
func (m *Monitor) CheckOnce() error {
	// Branch sync first, so the manifest we load below reflects any
	// branch changes the user just made (and so the tmux windows have
	// already been renamed by the time we iterate them for prompt
	// detection). Cheap — engine.SyncAll's per-bay probe is one
	// local git call.
	if m.engine != nil {
		m.engine.SyncAll()
		m.logCleanupProblem()
		m.logChange(&m.carryOnProblem, "carry-on", m.engine.FinishCarryOns())
	}
	_ = m.prunePrepareLogsIfDue(time.Now())

	patterns, err := LoadPatterns(m.patternsPath)
	if err != nil {
		return fmt.Errorf("loading patterns: %w", err)
	}

	mf, err := manifest.Load(m.manifestPath)
	if err != nil {
		return fmt.Errorf("loading manifest: %w", err)
	}

	// Collect the set of windows we visit this cycle, so we can clear stale entries.
	visited := make(map[string]bool)

	// The recorded window IDs are of a dock's windows only while its
	// session is the one they were recorded in. Otherwise they may name
	// windows of other bays, which are not read or marked.
	held := engine.SessionsHeld(m.host, mf.Docks)
	waitingWindows, allRead := m.waitingWindows(monitoredWindows(mf, held), patterns)

	for i := range mf.Docks {
		dock := &mf.Docks[i]
		for j := range dock.Bays {
			bay := &dock.Bays[j]
			owner := engine.OwnerOfBay(dock, bay)
			for _, s := range bay.Surfaces {
				if !hasMonitorableSurface(s) {
					continue
				}
				if !held[dock.Name] {
					m.forget(s.Tmux.WindowID)
					continue
				}

				visited[s.Tmux.WindowID] = true
				if waitingWindows[s.Tmux.WindowID] {
					if err := m.setHighlight(owner, s.Tmux.WindowID); err != nil {
						continue
					}
				} else if allRead {
					if err := m.clearHighlight(owner, s.Tmux.WindowID); err != nil {
						continue
					}
				}
			}
		}
	}

	// Clear highlight on windows we previously tracked but no longer appear in manifest.
	for wid := range m.tracked {
		if !visited[wid] {
			_ = m.clearHighlight(m.owners[wid], wid)
		}
	}

	m.dispatchCleanup(time.Now())
	m.dispatchAttendIfDue(time.Now())

	// Periodic background tasks (slower cadence than prompt checking).
	m.cycle++
	if m.git != nil && m.cycle%MergeCheckCycles == 0 {
		if merged := m.detectMerges(mf); len(merged) > 0 {
			_ = recordMerges(m.manifestPath, merged)
		}
	}

	if m.engine != nil && m.cycle%RunningCheckCycles == 0 {
		m.dispatchRunningIfDue(time.Now())
		m.dispatchCarryOnIfDue(time.Now())
	}

	// Auto-description dispatch (detached workers; reads mf, never
	// mutates it here — the workers update the manifest themselves).
	// Reload config first so enabling the backstop (e.g. via `bay setup`)
	// takes effect within one gate interval, without a monitor restart.
	if m.engine != nil && m.cycle%DescribeCheckCycles == 0 {
		_ = m.engine.ReloadConfig()
		m.dispatchDescribeWorkers(mf, time.Now().Unix())
		m.dispatchBackupIfDue(time.Now())
	}

	return nil
}

// dispatchRunningIfDue starts a save of the list of what runs in each pane
// when the newest saved list is running.Interval old.
func (m *Monitor) dispatchRunningIfDue(now time.Time) {
	if m.manifestPath == "" {
		return
	}
	if running.Due(filepath.Dir(m.manifestPath), now, running.Interval) {
		_ = m.engine.DispatchRunningWorker()
	}
}

// carryOnRetry is how long after a carry-on of a stopped pane was started
// the next is, when the pane is still stopped: another login may have quota
// again by then.
const carryOnRetry = 10 * time.Minute

// dispatchCarryOnIfDue starts a carry-on of the Claude panes that are
// stopped at a usage limit, when one is due.
func (m *Monitor) dispatchCarryOnIfDue(now time.Time) {
	panes, err := m.engine.StoppedPanes(now)
	if m.carryOnDue(panes, now) {
		err = errors.Join(err, m.engine.DispatchCarryOnWorker())
	}
	m.logChange(&m.carryOnHeld, "automatic carry-on", err)
}

// carryOnDue reports whether a carry-on of one of panes was not started in
// the last carryOnRetry, and notes the ones that now are.
func (m *Monitor) carryOnDue(panes []engine.StoppedPane, now time.Time) bool {
	tried, due := map[string]time.Time{}, false
	for _, p := range panes {
		key := fmt.Sprintf("%s/%s:%s@%d", p.Dock, p.Bay, p.Surface, p.Notice.Unix())
		at, ok := m.carryOnTried[key]
		if !ok || now.Sub(at) >= carryOnRetry {
			at, due = now, true
		}
		tried[key] = at
	}
	m.carryOnTried = tried
	return due
}

// dispatchBackupIfDue starts a copy of bay's state when a repository is
// configured and the last attempt is an interval old.
func (m *Monitor) dispatchBackupIfDue(now time.Time) {
	if m.engine == nil || m.engine.Config == nil || m.manifestPath == "" {
		return
	}
	if backupDue(m.engine.Config.Backup, filepath.Dir(m.manifestPath), now) {
		_ = m.engine.DispatchBackupWorker()
	}
}

// backupDue reports whether a copy is due: a repository is configured and
// the last attempt is an interval old.
func backupDue(cfg config.BackupConfig, dataDir string, now time.Time) bool {
	if !cfg.Enabled() {
		return false
	}
	st, err := backup.ReadStatus(dataDir)
	return err == nil && st.Due(now, cfg.EffectiveInterval())
}

// dispatchDescribeWorkers fires detached describe workers for eligible
// bays on the slow cadence. The selection is coarse and reads no
// transcripts; each worker decides precisely whether to (re)summarize.
func (m *Monitor) dispatchDescribeWorkers(mf *manifest.Manifest, now int64) {
	if m.engine == nil || m.engine.Config == nil || !m.engine.Config.Describe.EffectiveEnabled() {
		return
	}
	for _, c := range selectDescribeCandidates(mf, now, describeMaxPerCycle) {
		_ = m.engine.DispatchDescribeWorker(c.dock, c.bay)
	}
}

type describeCandidate struct {
	dock string
	bay  string
}

// selectDescribeCandidates returns bays due for an auto-description refresh.
// Never-described bays and failed empty descriptions form a bounded backlog
// even after their activity window expires. Successfully probed quiet bays and
// auto-description refreshes still require recent activity. Candidates are
// oldest-summarized first, capped at max.
func selectDescribeCandidates(mf *manifest.Manifest, now int64, max int) []describeCandidate {
	type scored struct {
		describeCandidate
		summarizedAt int64
	}
	var cands []scored
	for i := range mf.Docks {
		dock := &mf.Docks[i]
		for j := range dock.Bays {
			bay := &dock.Bays[j]
			if bay.ID == manifest.HomeBayID || bay.Type == manifest.BayTypeHome || bay.Path == "" {
				continue
			}
			if bay.Description != "" && bay.DescriptionSource != manifest.DescriptionSourceAuto {
				continue // user-set or legacy — never auto-overwrite
			}
			recentlyActive := bay.LastActive != 0 && now-bay.LastActive <= activityWindow
			needsBackfill := bay.Description == "" &&
				(bay.DescriptionSummarizedAt == 0 || bay.DescriptionStableStreak == 0)
			if !recentlyActive && !needsBackfill {
				continue
			}
			if bay.DescriptionSummarizedAt != 0 {
				// Already described once. Re-dispatch only when due. If the
				// user has touched the bay since (LastActive newer than the
				// last run), refresh at the base cadence; otherwise we're
				// only probing for agent-only activity the monitor can't
				// see without reading logs, so back off a quiet bay.
				interval := int64(describeMinInterval)
				if bay.LastActive < bay.DescriptionSummarizedAt {
					interval = describeBackoff(bay.DescriptionStableStreak)
				}
				if now-bay.DescriptionSummarizedAt < interval {
					continue // described recently enough
				}
			}
			cands = append(cands, scored{describeCandidate{dock.Name, bay.ID}, bay.DescriptionSummarizedAt})
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		return cands[i].summarizedAt < cands[j].summarizedAt
	})
	if max > 0 && len(cands) > max {
		cands = cands[:max]
	}
	out := make([]describeCandidate, len(cands))
	for i, c := range cands {
		out[i] = c.describeCandidate
	}
	return out
}

// describeBackoff returns how long to wait before re-probing a bay that
// has come back unchanged for `streak` consecutive worker runs: the base
// min-interval doubled per stable run, capped at describeMaxInterval. A
// streak of 0 (just changed, or never stable) yields the base interval.
func describeBackoff(streak int) int64 {
	iv := int64(describeMinInterval)
	for i := 0; i < streak && iv < describeMaxInterval; i++ {
		iv *= 2
	}
	if iv > describeMaxInterval {
		iv = describeMaxInterval
	}
	return iv
}

func (m *Monitor) prunePrepareLogsIfDue(now time.Time) error {
	if m.manifestPath == "" {
		return nil
	}
	return prunePrepareLogs(filepath.Join(filepath.Dir(m.manifestPath), "logs"), now)
}

func prunePrepareLogs(logsRoot string, now time.Time) error {
	if logsRoot == "" {
		return nil
	}
	sentinel := filepath.Join(logsRoot, ".last-prune")
	if info, err := os.Stat(sentinel); err == nil && now.Sub(info.ModTime()) < prepareLogPruneInterval {
		return nil
	}
	if err := os.MkdirAll(logsRoot, 0o755); err != nil {
		return err
	}
	docks, err := os.ReadDir(logsRoot)
	if err != nil {
		return err
	}
	for _, dockEntry := range docks {
		if !dockEntry.IsDir() {
			continue
		}
		dockPath := filepath.Join(logsRoot, dockEntry.Name())
		days, err := os.ReadDir(dockPath)
		if err != nil {
			continue
		}
		for _, dayEntry := range days {
			if !dayEntry.IsDir() {
				continue
			}
			day, err := time.ParseInLocation("2006-01-02", dayEntry.Name(), now.Location())
			if err != nil {
				continue
			}
			if now.Sub(day) > prepareLogRetention {
				_ = os.RemoveAll(filepath.Join(dockPath, dayEntry.Name()))
			}
		}
	}
	if err := os.WriteFile(sentinel, []byte(now.Format(time.RFC3339)), 0o644); err != nil {
		return err
	}
	// Stamp mtime from the caller's clock, not the kernel's, so the
	// throttle gate (info.ModTime() comparison above) honors a fake
	// `now` in tests.
	return os.Chtimes(sentinel, now, now)
}

// detectPRs checks bays with a branch but no PR and tries to find one.
// Uses the PRCheckedAt timestamp + manifest.PRCheckTTL to avoid re-hammering
// bays that have already been checked. The TTL ensures that PRs opened
// after the first check are eventually picked up.
//
// Returns true if any bay's PR state changed.
func (m *Monitor) detectPRs(mf *manifest.Manifest) bool {
	now := time.Now().Unix()
	changed := false
	for i := range mf.Docks {
		dock := &mf.Docks[i]
		for j := range dock.Bays {
			bay := &dock.Bays[j]
			if bay.Path == "" || !bay.Worktree.NeedsPRCheck(now) {
				continue
			}
			pr, err := m.git.PRForBranch(bay.Path, bay.Worktree.Branch)
			if err != nil {
				// gh unavailable or transient — leave PRCheckedAt
				// unchanged so we retry next cycle.
				continue
			}
			// Definitive answer: either a PR number, or confirmed no PR.
			bay.Worktree.PR = pr
			bay.Worktree.PRCheckedAt = time.Now().Unix()
			changed = true
		}
	}
	return changed
}

// mergedBay names a bay whose branch was found merged into the default branch.
type mergedBay struct {
	dock, id, name, branch string
}

// detectMerges checks active bays for branches merged into default.
// Only checks bays with recent activity (within activityWindow).
// Performs git fetch before merge check. Marks the bays merged in mf and
// returns them, for recordMerges to write to the manifest.
func (m *Monitor) detectMerges(mf *manifest.Manifest) []mergedBay {
	now := time.Now().Unix()
	var merged []mergedBay

	// Collect repos that need fetching (deduplicate).
	fetched := map[string]bool{}

	for i := range mf.Docks {
		dock := &mf.Docks[i]
		for j := range dock.Bays {
			bay := &dock.Bays[j]
			// Each fetch asks a remote.
			if m.Stopping() {
				return merged
			}
			if bay.Worktree == nil || bay.Worktree.Branch == "" || bay.Path == "" {
				continue
			}
			if bay.Worktree.Merged {
				continue
			}
			// Activity gate: skip bays not active recently.
			if bay.LastActive == 0 || (now-bay.LastActive) > activityWindow {
				continue
			}

			// The worktrees of one repository share what a fetch gets.
			repo := git.CommonDir(bay.Path)
			if repo == "" {
				repo = bay.Path
			}
			if !fetched[repo] {
				_ = m.git.FetchOrigin(bay.Path)
				fetched[repo] = true
			}

			isMerged, err := m.git.IsMergedIntoDefault(bay.Path, bay.Worktree.Branch)
			if err != nil || !isMerged {
				continue
			}

			bay.Worktree.Merged = true
			merged = append(merged, mergedBay{dock: dock.Name, id: bay.ID, name: bay.Name, branch: bay.Worktree.Branch})
		}
	}
	return merged
}

// recordMerges marks the given bays merged in the manifest on disk. It
// reads the manifest under the lock, so changes other commands made since
// the monitor's own read are kept. A bay that has since closed, or whose
// branch has changed, is left alone.
func recordMerges(path string, merged []mergedBay) error {
	return manifest.LockedUpdateMaybe(path, func(mf *manifest.Manifest) (bool, error) {
		changed := false
		for _, b := range merged {
			dock := mf.FindDock(b.dock)
			if dock == nil {
				continue
			}
			bay := dock.FindBayByID(b.id)
			if b.id == "" {
				bay = dock.FindBay(b.name)
			}
			if bay == nil || bay.Worktree == nil || bay.Worktree.Branch != b.branch || bay.Worktree.Merged {
				continue
			}
			bay.Worktree.Merged = true
			changed = true
		}
		return changed, nil
	})
}

// hasMonitorableSurface returns true if the surface is an agent or cmd in a
// window, which should be monitored.
func hasMonitorableSurface(s manifest.Surface) bool {
	if s.Tmux == nil || s.Tmux.WindowID == "" {
		return false
	}
	return s.Type == manifest.SurfaceTypeAgent || s.Type == manifest.SurfaceTypeCmd
}

// monitoredWindows returns the windows of the docks that are held which have
// a monitorable surface.
func monitoredWindows(mf *manifest.Manifest, held map[string]bool) map[string]bool {
	windows := map[string]bool{}
	for i := range mf.Docks {
		if !held[mf.Docks[i].Name] {
			continue
		}
		for _, bay := range mf.Docks[i].Bays {
			for _, s := range bay.Surfaces {
				if hasMonitorableSurface(s) {
					windows[s.Tmux.WindowID] = true
				}
			}
		}
	}
	return windows
}

// waitingWindows reads every pane of the windows and returns the windows
// that have a pane that matches a pattern. When allRead is false, the holder
// did not answer in full, and a window that is not returned may wait too.
func (m *Monitor) waitingWindows(windows map[string]bool, patterns []*regexp.Regexp) (waiting map[string]bool, allRead bool) {
	if len(patterns) == 0 || len(windows) == 0 {
		return nil, true
	}
	all, err := m.host.ListAllPanes()
	if err != nil {
		return nil, false
	}
	windowOf := map[string]string{}
	var ids []string
	for _, pane := range all {
		// A window that is in several sessions is listed for each.
		if _, listed := windowOf[pane.ID]; !listed && windows[pane.TabID] {
			windowOf[pane.ID] = pane.TabID
			ids = append(ids, pane.ID)
		}
	}
	content, err := m.host.ReadAll(ids, captureLinesCount)
	waiting = map[string]bool{}
	for id, text := range content {
		if CheckPane(StripANSI(text), patterns) {
			waiting[windowOf[id]] = true
		}
	}
	return waiting, err == nil
}

// setHighlight marks a window as waiting by setting the tmux user option and style.
//
// The @bay-waiting flag is re-asserted on every call, even for a window we
// already track. We are not its only writer: setup installs an
// after-select-window hook that clears @bay-waiting on focus (see
// bayClearWaitingHook). So a window the agent is still blocking on has its
// flag cleared out from under us the moment the user merely glances at the
// tab — and if we short-circuited on m.tracked we'd never set it back, leaving
// the tab styled red (the style does not self-clear on focus) but invisible to
// `bay go --next-waiting`. Re-asserting each cycle keeps the flag in sync with
// what the pattern still sees. The style is idempotent and gated on tracked
// purely to avoid a redundant tmux call.
//
// Each option is set by a tmux command that checks the window is still the
// owner's. A window that is not is forgotten.
func (m *Monitor) setHighlight(owner panes.Owner, windowID string) error {
	if ok, err := m.host.SetTabMarkerOf(owner, windowID, panes.WaitingMarker, "1"); !ok {
		m.forget(windowID)
		return notOwnerIsNil(err)
	}
	if m.tracked[windowID] {
		return nil // style already applied
	}
	if ok, err := m.host.HighlightTabOf(owner, windowID, true); !ok {
		return notOwnerIsNil(err)
	}
	m.tracked[windowID] = true
	m.owners[windowID] = owner
	return nil
}

// forget drops a window without changing it in tmux.
func (m *Monitor) forget(windowID string) {
	delete(m.tracked, windowID)
	delete(m.owners, windowID)
}

func notOwnerIsNil(err error) error {
	if errors.Is(err, panes.ErrNotOwner) {
		return nil
	}
	return err
}

// clearHighlight removes the waiting flag and resets the window style.
func (m *Monitor) clearHighlight(owner panes.Owner, windowID string) error {
	if !m.tracked[windowID] {
		return nil // not highlighted
	}
	if ok, err := m.host.SetTabMarkerOf(owner, windowID, panes.WaitingMarker, "0"); !ok {
		m.forget(windowID)
		return notOwnerIsNil(err)
	}
	if ok, err := m.host.HighlightTabOf(owner, windowID, false); !ok {
		m.forget(windowID)
		return notOwnerIsNil(err)
	}
	m.forget(windowID)
	return nil
}

// Start forks the monitor as a background process. The child (bay
// monitor run) writes its own PID file.
//
// The child does not share the caller's stdin or stdout: they read from
// and write to /dev/null. Its stderr is appended to LogPath when that is
// a regular file that can be opened, and goes to /dev/null otherwise. A
// command whose output is being captured, as in x=$(bay ls --json),
// therefore sees end-of-file when that command exits, not when the
// monitor does.
func (m *Monitor) Start() error {
	if err := m.CheckOwner(); ofOtherOwner(err) {
		return err
	}
	exe, err := executable()
	if err != nil {
		return fmt.Errorf("finding executable: %w", err)
	}
	return startDetached(exe, m.RunArgs(exe), m.LogPath())
}

// RunArgs is the argument list, program first, of the monitor that Start
// starts.
func (m *Monitor) RunArgs(exe string) []string {
	argv := []string{exe}
	if m.configFile != "" {
		argv = append(argv, "--config", m.configFile)
	}
	return append(argv, "monitor", "run")
}

// executable locates the bay binary that Start runs.
var executable = os.Executable

// LogPath is the file the background monitor's stderr is appended to,
// in the same directory as the PID file.
func (m *Monitor) LogPath() string {
	return filepath.Join(filepath.Dir(m.pidPath), "monitor.log")
}

// startDetached starts argv[0]=exe with stdin and stdout on /dev/null
// and stderr on openLog(logPath). The child outlives the caller. While the
// caller runs, it reaps the child when the child exits.
func startDetached(exe string, argv []string, logPath string) error {
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("opening %s: %w", os.DevNull, err)
	}
	defer devNull.Close()
	stderr := devNull
	if logFile := openLog(logPath); logFile != nil {
		defer logFile.Close()
		stderr = logFile
	}

	attr := &os.ProcAttr{
		Dir:   "/",
		Env:   os.Environ(),
		Files: []*os.File{devNull, devNull, stderr},
	}
	proc, err := os.StartProcess(exe, argv, attr)
	if err != nil {
		return fmt.Errorf("starting monitor process: %w", err)
	}
	go func() { _, _ = proc.Wait() }()
	return nil
}

// openLog opens path for appending, creating it if needed. It returns nil
// when the file can't be opened or is not a regular file. The open is
// non-blocking, so a named pipe at path returns at once.
func openLog(path string) *os.File {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND|syscall.O_NONBLOCK, 0o644)
	if err != nil {
		return nil
	}
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil
	}
	return f
}

// StopWait is the longest time Stop waits for the monitor to exit.
var StopWait = 10 * time.Second

// ErrNotRunning is returned by Stop when no monitor runs.
var ErrNotRunning = errors.New("the monitor is not running")

// Stop sends SIGINT to the running monitor and waits up to StopWait for it
// to exit, that is, until Running reports false. It then removes the PID file
// if the file still names that process. A monitor that has not exited by
// then keeps its PID file, and Stop returns an error that says so. When no
// monitor runs, Stop signals nothing, removes a PID file left behind, and
// returns ErrNotRunning.
func (m *Monitor) Stop() error {
	pid, pidErr := ReadPIDFile(m.pidPath)
	if !Running(m.pidPath) {
		if pidErr == nil {
			_ = m.removePIDFileOf(pid)
		}
		return ErrNotRunning
	}
	if pidErr != nil {
		return fmt.Errorf("a monitor runs, but its PID file cannot be read: %w", pidErr)
	}
	if err := syscall.Kill(pid, syscall.SIGINT); err != nil {
		return fmt.Errorf("sending signal to process %d: %w", pid, err)
	}
	deadline := time.Now().Add(StopWait)
	for Running(m.pidPath) {
		if time.Now().After(deadline) {
			return fmt.Errorf("monitor (pid %d) was asked to stop and has not exited after %s; "+
				"run 'bay monitor stop' again to end it at once", pid, StopWait)
		}
		time.Sleep(20 * time.Millisecond)
	}
	return m.removePIDFileOf(pid)
}

// removePIDFileOf removes the PID file if it names pid. A file that names
// another process, such as a monitor started meanwhile, is left in place.
func (m *Monitor) removePIDFileOf(pid int) error {
	if current, err := ReadPIDFile(m.pidPath); err != nil || current != pid {
		return nil
	}
	return RemovePIDFile(m.pidPath)
}

// LockPath is the file a running monitor holds locked, in the same
// directory as the PID file.
func (m *Monitor) LockPath() string { return lockPathFor(m.pidPath) }

func lockPathFor(pidPath string) string {
	return filepath.Join(filepath.Dir(pidPath), "monitor.lock")
}

// ErrAnotherMonitor is returned by Lock when another monitor holds the
// lock.
var ErrAnotherMonitor = errors.New("another monitor is running")

// lockUnsupported reports whether err says the file system cannot lock
// files.
func lockUnsupported(err error) bool {
	return errors.Is(err, syscall.ENOTSUP) || errors.Is(err, syscall.EOPNOTSUPP) || errors.Is(err, syscall.ENOLCK)
}

// Lock takes the lock that only one running monitor holds, waiting up to
// wait for a monitor that is exiting to let it go. The lock is held until
// the process exits or execs. Lock returns ErrAnotherMonitor if the lock
// is still held after wait. Where the file system cannot lock files, Lock
// writes a line saying so to the monitor's error output and returns nil,
// and whether a monitor runs is then read from the PID file.
func (m *Monitor) Lock(wait time.Duration) error {
	path := m.LockPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("creating lock directory: %w", err)
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return fmt.Errorf("opening %s: %w", path, err)
	}
	deadline := time.Now().Add(wait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		switch {
		case err == nil:
			m.lock = f
			return nil
		case lockUnsupported(err):
			f.Close()
			w := m.log
			if w == nil {
				w = os.Stderr
			}
			fmt.Fprintf(w, "%s %s cannot be locked (%v); running without the lock, and the PID file says whether a monitor runs\n",
				time.Now().Format(time.RFC3339), path, err)
			return nil
		case !errors.Is(err, syscall.EWOULDBLOCK):
			f.Close()
			return fmt.Errorf("locking %s: %w", path, err)
		case time.Now().After(deadline):
			f.Close()
			return fmt.Errorf("%w: %s is locked", ErrAnotherMonitor, path)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Running reports whether a monitor runs: whether a process holds the lock
// beside pidPath. The kernel lets the lock go when its holder exits, so a
// monitor that has exited and not yet been reaped does not count. Where the
// lock cannot be read, Running reports whether the process the PID file
// names is alive.
//
// A monitor that holds no lock, such as one from a bay that did not take
// it, or one on a file system that cannot lock files, also counts when the
// PID file and the runtime status file beside it name the same live
// process. A monitor removes its status file as it exits.
func Running(pidPath string) bool {
	f, err := os.Open(lockPathFor(pidPath))
	if errors.Is(err, fs.ErrNotExist) {
		return unlockedMonitor(pidPath)
	}
	if err != nil {
		return pidAlive(pidPath)
	}
	defer f.Close()
	// A shared lock does not hold back another check, only a monitor
	// taking its lock, which retries.
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
	switch {
	case err == nil:
		return unlockedMonitor(pidPath)
	case errors.Is(err, syscall.EWOULDBLOCK):
		return true
	default:
		return pidAlive(pidPath)
	}
}

// StatusPathFor is the runtime status file beside pidPath.
func StatusPathFor(pidPath string) string {
	return filepath.Join(filepath.Dir(pidPath), "monitor-status.json")
}

// startSlack is how much later than the status file's start time a
// monitor's process may be found to have started. It covers the rounding
// of the process start time.
const startSlack = time.Second

// unlockedMonitor reports whether the PID file and the runtime status file
// beside it name the same live process, and that process started no later
// than the monitor the status file describes. A process given the PID of a
// monitor that died without removing its files started later. Where the
// start of a process cannot be read, the process is not taken for a
// monitor.
func unlockedMonitor(pidPath string) bool {
	pid, err := ReadPIDFile(pidPath)
	if err != nil {
		return false
	}
	status, err := ReadRuntimeStatus(StatusPathFor(pidPath))
	if err != nil || status.PID != pid || status.StartedAt.IsZero() {
		return false
	}
	if syscall.Kill(pid, syscall.Signal(0)) != nil {
		return false
	}
	started, err := processStart(pid)
	return err == nil && !started.After(status.StartedAt.Add(startSlack))
}

// pidAlive reports whether the process the PID file names is alive.
func pidAlive(pidPath string) bool {
	pid, err := ReadPIDFile(pidPath)
	if err != nil {
		return false
	}
	return syscall.Kill(pid, syscall.Signal(0)) == nil
}

// Status reports whether a monitor runs, and the PID its PID file names.
func (m *Monitor) Status() (running bool, pid int, err error) {
	pid, _ = ReadPIDFile(m.pidPath)
	return Running(m.pidPath), pid, nil
}

// StripANSI removes ANSI escape sequences from a string.
func StripANSI(s string) string {
	return ansiRE.ReplaceAllString(s, "")
}

// LoadPatterns reads a patterns file (one regex per line, # comments, blank lines ignored).
// Returns nil (no patterns) if the file does not exist.
func LoadPatterns(path string) ([]*regexp.Regexp, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("opening patterns file: %w", err)
	}
	defer f.Close()

	var patterns []*regexp.Regexp
	scanner := bufio.NewScanner(f)
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		re, err := regexp.Compile(line)
		if err != nil {
			return nil, fmt.Errorf("invalid regex on line %d (%q): %w", lineNum, line, err)
		}
		patterns = append(patterns, re)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("reading patterns file: %w", err)
	}
	return patterns, nil
}

// CheckPane returns true if the content matches any of the patterns.
func CheckPane(content string, patterns []*regexp.Regexp) bool {
	for _, p := range patterns {
		if p.MatchString(content) {
			return true
		}
	}
	return false
}

// WritePIDFile writes a PID to a file.
func WritePIDFile(path string, pid int) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("creating PID file directory: %w", err)
	}
	return os.WriteFile(path, []byte(strconv.Itoa(pid)), 0o644)
}

// ReadPIDFile reads a PID from a file.
func ReadPIDFile(path string) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0, fmt.Errorf("invalid PID in %s: %w", path, err)
	}
	return pid, nil
}

// RemovePIDFile removes the PID file.
func RemovePIDFile(path string) error {
	return os.Remove(path)
}

// exit ends the process.
var exit = os.Exit

// CancelOnSignal calls cancel at the first SIGINT or SIGTERM. At a second
// one it removes the runtime status file if the file names this process,
// and ends the process at once with status 1. A removal that a second
// signal cuts short was marked before it began, and a later cleanup pass
// finishes it. The returned function stops listening for the signals.
func (m *Monitor) CancelOnSignal(cancel context.CancelFunc, log io.Writer) (stop func()) {
	ch := make(chan os.Signal, 2)
	signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		select {
		case <-ch:
		case <-done:
			return
		}
		cancel()
		select {
		case sig := <-ch:
			fmt.Fprintf(log, "%s %v while stopping: exiting at once\n", time.Now().Format(time.RFC3339), sig)
			if m.runtimeStatusPath != "" {
				m.removeOwnRuntimeStatus()
			}
			exit(1)
		case <-done:
		}
	}()
	return func() {
		signal.Stop(ch)
		close(done)
	}
}
