package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/monitor"
	"github.com/spf13/cobra"
)

// tellAreaLimit bounds docket tell-area, which itself stops bay after 15
// minutes.
const tellAreaLimit = 16 * time.Minute

// newAttendWorkerCmd is what the monitor runs to end the holds whose wait is
// over and to report the items that nobody moves.
func newAttendWorkerCmd() *cobra.Command {
	return &cobra.Command{
		Use:         "attend-worker",
		Short:       "Report the front items that nobody moves to the areas above them",
		Hidden:      true,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{noMonitorAutostartAnnotation: "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			paths := bayPaths()
			if !ownData(paths.ManifestFile) {
				return errors.New("bay or docket uses other data than the user's own, so no item is reported")
			}
			// A run that still waits for an area's session does the work.
			release, err := holdLock(filepath.Join(paths.DataDir, "locks", "attend.lock"), 0)
			if errors.Is(err, errLockHeld) {
				return nil
			}
			if err == nil {
				defer release()
				err = runAttend(paths.DataDir, time.Now())
				err = errors.Join(err, runWakeLeads(), runStopLeads(time.Now()))
			}
			if err != nil {
				logWorker(paths.DataDir, "attend.log", err, time.Now())
			}
			return err
		},
	}
}

// errOldDocket is the error of a docket that does not have a command or an
// option that the worker uses.
var errOldDocket = errors.New("the installed docket is too old to report the items that nobody moves; bring it up to date")

// runDocketFor runs docket with args for at most limit.
func runDocketFor(limit time.Duration, args ...string) (string, error) {
	out, err := boundedCommand(limit, "docket", args...)
	return docketResult(string(out), err)
}

// docketResult is a docket command's output and its error, which is
// errOldDocket when docket did not know the command or an option.
func docketResult(out string, err error) (string, error) {
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 2 &&
		(strings.Contains(out, "invalid choice") || strings.Contains(out, "unrecognized arguments")) {
		return "", errOldDocket
	}
	return strings.TrimSpace(out), err
}

// maxAttendStarted is how many area sessions that the worker started in the
// last attendCounts may run at once.
const maxAttendStarted = 3

// attendCounts is how long a session that the worker started counts toward
// maxAttendStarted.
const attendCounts = 4 * time.Hour

// attendHeldBack is how long the reports of an area wait for room to start
// its session. After that they are written, and no session is started.
const attendHeldBack = 4 * time.Hour

// attendState is what the worker keeps between its runs.
type attendState struct {
	LastRun time.Time `json:"last_run"`
	// Started is when the worker started the session of each area.
	Started map[string]time.Time `json:"started,omitempty"`
	// Held is since when the reports of an area wait for room.
	Held map[string]time.Time `json:"held,omitempty"`
	// NoStartsUntil is set when the file was damaged, because the sessions
	// started before are then not known.
	NoStartsUntil time.Time `json:"no_starts_until,omitzero"`
}

// attender reports the items that nobody moves.
type attender struct {
	now    time.Time
	report bool // whether items are reported; holds are ended either way
	find   func(time.Time) ([]docket.Unattended, error)
	// unplaced finds the items that are to be reported as new for too long.
	unplaced func(time.Time) ([]string, error)
	run      func(time.Duration, ...string) (string, error)
	// live reports whether the area has a session.
	live func(area string) (bool, error)
	// quiet reports whether the area was set to start no session for a
	// report.
	quiet func(area string) (bool, error)
	// mayStart returns nil when the machine and the quota have room for
	// another session, and may wait for that.
	mayStart func() error
	state    *attendState
	save     func(attendState) error
}

// runAttend does the worker's work with the user's bay and docket, unless a
// run began less than about monitor.AttendInterval ago.
func runAttend(dataDir string, now time.Time) error {
	eng, err := newEngine()
	if err != nil {
		return err
	}
	path := filepath.Join(dataDir, "attend.json")
	state, damaged := readAttendState(path, now)
	// The monitor's own clock and the start of the worker differ a little.
	if since := now.Sub(state.LastRun); since >= 0 && since < monitor.AttendInterval-time.Minute {
		return nil
	}
	save := func(s attendState) error {
		data, err := json.Marshal(s)
		if err != nil {
			return err
		}
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, data, 0o644); err != nil {
			return err
		}
		return os.Rename(tmp, path)
	}
	err = attender{
		now: now, report: eng.Config.Docket.EffectiveAttend(), find: findUnattended, unplaced: findUnplaced, run: runDocketFor,
		live: func(area string) (bool, error) {
			s, err := findAreaSession(area)
			return s.Pane != "", err
		},
		quiet:    areaIsQuiet,
		mayStart: func() error { return roomForSession(eng) },
		state:    &state, save: save,
	}.attend()
	return errors.Join(damaged, err)
}

// roomForSession says why the monitor may not start a session now, or
// returns nil. It can wait for the machine.
func roomForSession(eng *engine.Engine) error {
	if !eng.HasLoginWithRoom(claudeProgram.comm) {
		return errors.New("no Claude login is known to have quota left")
	}
	ctx, cancel := context.WithTimeout(context.Background(), gateWait)
	defer cancel()
	return passGate(ctx, eng.Config.Recover.Gate, gate, gateRetry)
}

// readAttendState reads what the worker kept. A file that is damaged gives a
// state in which no session is started for attendCounts, and the error.
func readAttendState(path string, now time.Time) (attendState, error) {
	var state attendState
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return state, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &state)
	}
	if err != nil {
		return attendState{NoStartsUntil: now.Add(attendCounts)},
			fmt.Errorf("%s cannot be read, so no session is started for %s: %w", path, attendCounts, err)
	}
	return state, nil
}

// areaIsQuiet reports whether docket set area --start-on-report off was
// given for the area.
func areaIsQuiet(area string) (bool, error) {
	stateDir, err := docket.StateDir()
	if err != nil {
		return false, err
	}
	items, err := docket.LoadItems(stateDir)
	if err != nil {
		return false, err
	}
	start := items[area].StartOnReport
	return start != nil && !*start, nil
}

// attend ends the holds whose wait is over. Then it reports the items that
// have been unattended for docket.UnattendedAfter and were not reported
// since something last happened on them. It goes through their areas, the one
// with the item that has waited longest first, and stops after it has told
// one area's session, or started one. The items of an area whose session
// cannot be looked up or started now are not reported, so that a later run
// does it. Once the area has waited for attendHeldBack, they are reported
// without a start.
func (a attender) attend() error {
	const limit = time.Minute
	a.state.LastRun = a.now
	saved := a.save(*a.state)
	var errs []error
	if out, err := a.run(limit, "end-holds"); errors.Is(err, errOldDocket) {
		return err
	} else if err != nil {
		errs = append(errs, fmt.Errorf("docket end-holds: %w: %s", err, out))
	}
	if saved != nil {
		// Without the file, sessions could be started in every run.
		return errors.Join(append(errs, saved)...)
	}
	if !a.report {
		return errors.Join(errs...)
	}
	if err := a.reportUnplaced(limit); err != nil {
		errs = append(errs, err)
	}
	found, err := a.find(a.now)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	due := slices.DeleteFunc(slices.Clone(found), func(u docket.Unattended) bool { return !u.Due(a.now) })
	slices.SortStableFunc(due, func(x, y docket.Unattended) int { return x.Since.Compare(y.Since) })
	var noStart error // why no session can be started in this run
	asked := false
	seen := map[string]bool{}
	held := map[string]time.Time{}
	for _, u := range due {
		if seen[u.Area] {
			continue
		}
		seen[u.Area] = true
		live, err := a.live(u.Area)
		quiet := false
		if err == nil && !live {
			quiet, err = a.quiet(u.Area)
		}
		tell := live
		wait := err // why the area's session can be neither told nor started
		if err != nil {
			tell = false
			errs = append(errs, fmt.Errorf("%s: %w", areaLabel(u.Area), err))
		} else if !live && !quiet {
			if !asked {
				asked, noStart = true, a.roomToStart()
			}
			wait, tell = noStart, noStart == nil
		}
		if wait != nil {
			since, ok := a.state.Held[u.Area]
			if !ok {
				since = a.now
			}
			if a.now.Sub(since) < attendHeldBack {
				held[u.Area] = since
				continue
			}
		}
		reported := false
		for _, v := range due {
			if v.Area != u.Area {
				continue
			}
			out, err := a.run(limit, "report", v.Item, "--unattended", unattendedText(v, a.now))
			if errors.Is(err, errOldDocket) {
				return errors.Join(append(errs, err)...)
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("docket report %s: %w: %s", v.Item, err, out))
				continue
			}
			reported = true
		}
		if !reported || !tell {
			continue
		}
		if !live {
			if a.state.Started == nil {
				a.state.Started = map[string]time.Time{}
			}
			a.state.Started[u.Area] = a.now
			if err := a.save(*a.state); err != nil {
				errs = append(errs, err)
			}
		}
		if out, err := a.run(tellAreaLimit, "tell-area", u.Area); err != nil {
			errs = append(errs, fmt.Errorf("docket tell-area %s: %w: %s", u.Area, err, out))
		}
		break
	}
	if noStart != nil {
		errs = append(errs, fmt.Errorf("no area's session is started now: %w", noStart))
	}
	// An area that this run did not come to goes on waiting.
	for _, u := range due {
		if since, ok := a.state.Held[u.Area]; ok && !seen[u.Area] {
			held[u.Area] = since
		}
	}
	a.state.Held = held
	if err := a.save(*a.state); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// reportUnplaced reports each item whose place nobody has chosen for
// docket.UnplacedAfter, once. It tells no session and starts none.
func (a attender) reportUnplaced(limit time.Duration) error {
	names, err := a.unplaced(a.now)
	if err != nil {
		return err
	}
	var errs []error
	for _, name := range names {
		text := fmt.Sprintf("This item has been new for a day: nobody has chosen its place among the items beside it, which is its priority. Choose it with docket set %s --before or --after and the name of one of them, or with --first or --last.", name)
		out, err := a.run(limit, "report", name, "--unplaced", text)
		if errors.Is(err, errOldDocket) {
			return err
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("docket report %s: %w: %s", name, err, out))
		}
	}
	return errors.Join(errs...)
}

// findUnplaced reads docket's files for the items that reportUnplaced is to
// report at now.
func findUnplaced(now time.Time) ([]string, error) {
	stateDir, err := docket.StateDir()
	if err != nil {
		return nil, err
	}
	items, err := docket.LoadItems(stateDir)
	if err != nil {
		return nil, err
	}
	reports, err := docket.LoadSentReports(stateDir, items)
	if err != nil {
		return nil, err
	}
	return docket.UnplacedDue(items, reports, now), nil
}

// roomToStart says why the worker may not start a session now, or returns
// nil. It forgets the sessions it started that have ended or no longer count.
func (a attender) roomToStart() error {
	if a.now.Before(a.state.NoStartsUntil) {
		return fmt.Errorf("the file of the started sessions was damaged; the next start is after %s", a.state.NoStartsUntil.Local().Format("15:04"))
	}
	var running []string
	for area, at := range a.state.Started {
		live, err := a.live(area)
		if a.now.Sub(at) >= attendCounts || !live && err == nil {
			delete(a.state.Started, area)
			continue
		}
		running = append(running, area)
	}
	slices.Sort(running)
	if len(running) >= maxAttendStarted {
		return fmt.Errorf("%d that were started for such reports still run: %s", len(running), strings.Join(running, ", "))
	}
	return a.mayStart()
}

// unattendedText is the report of an item that nobody moves.
func unattendedText(u docket.Unattended, now time.Time) string {
	return fmt.Sprintf("Nobody has moved this item for %s, since %s: no agent works on it, and it has no open question, trial, report or hold. Continue it, hold it, pause it or close it.",
		ago(now, u.Since), u.Since.Local().Format("2006-01-02 15:04"))
}
