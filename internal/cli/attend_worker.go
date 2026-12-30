package cli

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/docket"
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
				err = attend(time.Now(), findUnattended, runDocketFor)
			}
			if err != nil {
				logWorker(paths.DataDir, "attend.log", err, time.Now())
			}
			return err
		},
	}
}

// runDocketFor runs docket with args for at most limit.
func runDocketFor(limit time.Duration, args ...string) (string, error) {
	out, err := boundedCommand(limit, "docket", args...)
	return strings.TrimSpace(string(out)), err
}

// attend ends the holds whose wait is over. Then it reports the items that
// have been unattended for docket.UnattendedAfter and were not reported
// since something last happened on them. It reports the items of one area,
// the one with the item that has waited longest, and tells that area's
// session, or starts one. The items of the other areas are reported by
// later runs.
func attend(now time.Time, find func(time.Time) ([]docket.Unattended, error), run func(time.Duration, ...string) (string, error)) error {
	const limit = time.Minute
	var errs []error
	if out, err := run(limit, "end-holds"); err != nil {
		errs = append(errs, fmt.Errorf("docket end-holds: %w: %s", err, out))
	}
	found, err := find(now)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	var first *docket.Unattended
	for i, u := range found {
		if u.Due(now) && (first == nil || u.Since.Before(first.Since)) {
			first = &found[i]
		}
	}
	if first == nil {
		return errors.Join(errs...)
	}
	reported := false
	for _, u := range found {
		if !u.Due(now) || u.Area != first.Area {
			continue
		}
		if out, err := run(limit, "report", u.Item, "--unattended", unattendedText(u, now)); err != nil {
			errs = append(errs, fmt.Errorf("docket report %s: %w: %s", u.Item, err, out))
			continue
		}
		reported = true
	}
	if reported {
		if out, err := run(tellAreaLimit, "tell-area", first.Area); err != nil {
			errs = append(errs, fmt.Errorf("docket tell-area %s: %w: %s", first.Area, err, out))
		}
	}
	return errors.Join(errs...)
}

// unattendedText is the report of an item that nobody moves.
func unattendedText(u docket.Unattended, now time.Time) string {
	return fmt.Sprintf("Nobody has moved this item for %s, since %s: no agent works on it, and it has no open question, trial, report or hold. Continue it, hold it, pause it or close it.",
		ago(now, u.Since), u.Since.Local().Format("2006-01-02 15:04"))
}
