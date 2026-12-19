package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/docket"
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
			pass := func() error { return passGate(eng.Config.Recover.Gate, gate, time.Sleep) }
			return carryOnStopped(eng, pass, docketRun, saveRunning, time.Now())
		},
	}
}

// gateWait is how long a carry-on waits for the gate command to let it
// start a session. It is shorter than the time after which the monitor
// starts the next worker.
const gateWait = 5 * time.Minute

// passGate runs the gate command that bay recover uses, again after each
// gateRetry, until it exits 0. It returns errHeld when the command has not
// let the session start within gateWait. As in recovery, a command that
// cannot be run holds nothing.
func passGate(command []string, gate func(context.Context, []string) error, sleep func(time.Duration)) error {
	for waited := time.Duration(0); ; waited += gateRetry {
		err := gate(context.Background(), command)
		if !errors.Is(err, errHeld) {
			return nil
		}
		if waited >= gateWait {
			return err
		}
		sleep(gateRetry)
	}
}

// itemWorkInDocket reads docket's items for engine.Engine.ItemWork. An item
// that docket does not have may be another docket's, and holds nothing
// back.
func itemWorkInDocket() (func(string) engine.ItemWork, error) {
	stateDir, err := docket.StateDir()
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(stateDir, "items")); errors.Is(err, fs.ErrNotExist) {
		return func(string) engine.ItemWork { return engine.ItemWork{} }, nil
	}
	items, err := docket.LoadItems(stateDir)
	if err != nil {
		return nil, err
	}
	renames := docket.Renames(items)
	return func(name string) engine.ItemWork {
		item, ok := items[docket.Renamed(name, renames)]
		if !ok {
			return engine.ItemWork{}
		}
		return itemWork(item)
	}, nil
}

// itemWork is what an item means for carrying its sessions on.
func itemWork(item docket.Item) engine.ItemWork {
	w := engine.ItemWork{Front: item.Level == "front"}
	switch {
	case item.Status == "closed":
		w.Rests = "its item is closed"
	case item.Level == "paused" || item.Level == "shelved" || item.Level == "idea":
		w.Rests = "its item's level is " + item.Level
	case item.Work == "held":
		w.Rests = "its item is held"
	}
	return w
}

// carryOnStopped carries on the stopped sessions, each after pass lets it. For each new pane it
// opened, it writes a line to the History of the item that the bay works on,
// with docketRun; nil writes none. save saves a new list of what runs in each
// pane, because the panes have new names.
func carryOnStopped(eng *engine.Engine, pass func() error, docketRun func(args ...string) (string, error), save func(time.Time) (string, error), now time.Time) error {
	done, err := eng.CarryOnStopped(now, pass)
	errs := []error{err}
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
