package cli

import (
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/engine"
	"github.com/spf13/cobra"
)

// newCarryOnWorkerCmd is what the monitor runs when a Claude pane is stopped
// at a usage limit.
func newCarryOnWorkerCmd() *cobra.Command {
	return &cobra.Command{
		Use:         "carry-on-worker",
		Short:       "Carry on the Claude sessions that are stopped at a usage limit",
		Hidden:      true,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{noMonitorAutostartAnnotation: "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			eng, err := newEngine()
			if err != nil {
				return err
			}
			docketRun := runDocket
			if testing.Testing() || (!usesOwnState() && os.Getenv("DOCKET_STATE") == "") {
				docketRun = nil
			}
			return carryOnStopped(eng, docketRun, saveRunning, time.Now())
		},
	}
}

// carryOnStopped carries on the stopped sessions. For each new pane it
// opened, it writes a line to the History of the item that the bay works on,
// with docketRun; nil writes none. save saves a new list of what runs in each
// pane, because the panes have new names.
func carryOnStopped(eng *engine.Engine, docketRun func(args ...string) (string, error), save func(time.Time) (string, error), now time.Time) error {
	done, err := eng.CarryOnStopped(now)
	if err != nil {
		return err
	}
	var errs []error
	began := false
	for _, a := range done {
		ref := a.Dock + "/" + a.Bay
		if a.Err != nil {
			errs = append(errs, fmt.Errorf("%s:%s: %w", ref, a.Surface, a.Err))
		}
		if !a.Began {
			continue
		}
		began = true
		if docketRun == nil {
			continue
		}
		item, err := docketRun("at", "bay", ref)
		if err != nil || item == "" {
			continue
		}
		if text, err := docketRun("log", item, carryOnLine(ref, a)); err != nil {
			errs = append(errs, fmt.Errorf("docket log %s: %s", item, text))
		}
	}
	if began {
		if _, err := save(time.Now()); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// carryOnLine says in an item's History what bay did with a stopped session.
func carryOnLine(ref string, a engine.AutoCarryOn) string {
	stop := fmt.Sprintf("The session in %s stopped at its login's %s limit.", ref, a.Limit)
	if a.Err != nil {
		return fmt.Sprintf("%s Bay tried to carry it on by itself, and could not: %v", stop, a.Err)
	}
	return fmt.Sprintf("%s Bay carried it on by itself under %s, in the pane %s. It goes on once Claude's question in that pane is answered.", stop, a.Result.LoginName(), a.Result.Surface)
}
