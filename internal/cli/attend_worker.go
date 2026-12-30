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

// maxAttendStarted is how many area sessions that the worker started may
// run at once.
const maxAttendStarted = 3

// attendState is what the worker keeps between its runs.
type attendState struct {
	LastRun time.Time `json:"last_run"`
	Started []string  `json:"started"` // the areas whose session the worker started and that still runs
}

// attender reports the items that nobody moves.
type attender struct {
	now    time.Time
	report bool // whether items are reported; holds are ended either way
	find   func(time.Time) ([]docket.Unattended, error)
	run    func(time.Duration, ...string) (string, error)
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
	var state attendState
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &state)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("reading what the last run did: %w", err)
	}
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
	state.LastRun = now
	if err := save(state); err != nil {
		return err
	}
	return attender{
		now: now, report: eng.Config.Docket.EffectiveAttend(), find: findUnattended, run: runDocketFor,
		live: func(area string) (bool, error) {
			s, err := findAreaSession(area)
			return s.Pane != "", err
		},
		quiet: areaIsQuiet,
		mayStart: func() error {
			if !eng.HasLoginWithRoom(claudeProgram.comm) {
				return errors.New("no Claude login is known to have quota left")
			}
			ctx, cancel := context.WithTimeout(context.Background(), gateWait)
			defer cancel()
			return passGate(ctx, eng.Config.Recover.Gate, gate, gateRetry)
		},
		state: &state, save: save,
	}.attend()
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
// cannot be started now are not reported, so that a later run does it.
func (a attender) attend() error {
	const limit = time.Minute
	var errs []error
	if out, err := a.run(limit, "end-holds"); errors.Is(err, errOldDocket) {
		return err
	} else if err != nil {
		errs = append(errs, fmt.Errorf("docket end-holds: %w: %s", err, out))
	}
	if !a.report {
		return errors.Join(errs...)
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
	for _, u := range due {
		if seen[u.Area] {
			continue
		}
		seen[u.Area] = true
		live, err := a.live(u.Area)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", areaLabel(u.Area), err))
			continue
		}
		tell := live
		if !live {
			quiet, err := a.quiet(u.Area)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if !quiet {
				if !asked {
					asked, noStart = true, a.roomToStart()
				}
				if noStart != nil {
					continue
				}
				tell = true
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
			a.state.Started = append(a.state.Started, u.Area)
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
	return errors.Join(errs...)
}

// roomToStart says why the worker may not start a session now, or returns
// nil. It forgets the sessions it started that have ended.
func (a attender) roomToStart() error {
	var running []string
	for _, area := range a.state.Started {
		if live, err := a.live(area); live || err != nil {
			running = append(running, area)
		}
	}
	a.state.Started = running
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
