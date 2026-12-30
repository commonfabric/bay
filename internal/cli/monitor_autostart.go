package cli

import (
	"os"
	"strings"

	"github.com/commonfabric/bay/internal/monitor"
	"github.com/spf13/cobra"
)

// noMonitorAutostartAnnotation, when set on a cobra command, tells the
// root command's PersistentPreRunE not to auto-start the monitor for
// that command. Used for high-frequency or read-only commands like
// status-line, completion, monitor *, version, agent-guide.
const noMonitorAutostartAnnotation = "bay-no-monitor-autostart"

// noMonitorAutostartEnv is the environment variable that, set to anything
// but the empty string, keeps bay commands from starting the monitor. `bay
// monitor start` still starts it.
const noMonitorAutostartEnv = "BAY_NO_MONITOR_AUTOSTART"

// monitorAutostartOff reports whether noMonitorAutostartEnv is set.
func monitorAutostartOff() bool { return os.Getenv(noMonitorAutostartEnv) != "" }

// ensureMonitorFn is the function the auto-start hook calls. It's a
// package var so tests can swap it without forking a real process.
// The default implementation starts the monitor unless one holds the
// monitor's lock. Failures are silent — the auto-start path runs in front
// of every CLI command, and a noisy warning per invocation would be worse
// than the broken-monitor case (which `bay doctor` reports anyway).
var ensureMonitorFn = ensureMonitor

func ensureMonitor() {
	if monitorAutostartOff() {
		return
	}
	if monitor.Running(bayPaths().PIDFile) {
		return
	}
	// Not running — start it. Need a full monitor for Start() which
	// forks `bay monitor run`.
	mon, err := newMonitorWithConfig()
	if err != nil {
		return
	}
	_ = mon.Start()
}

// shouldAutostartMonitor walks the command tree from root to the
// invoked command and returns false if any node along the way has the
// no-autostart annotation. The walk lets a parent command (like
// "monitor") opt the entire subtree out without per-subcommand
// annotations.
//
// Note: there's no way for a child to opt back IN once an ancestor has
// opted out — if a parent is annotated, every child is opted out
// regardless. We have no use case for per-child override today; if
// that changes, this function needs a different shape (e.g. a
// "force-autostart" annotation that beats the inherited opt-out).
//
// Cobra's hidden internal commands (__complete, __completeNoDesc, help)
// are also excluded — they run on every shell tab-completion request
// or help invocation and should never fork a daemon.
func shouldAutostartMonitor(cmd *cobra.Command) bool {
	if cmd.Name() == "agent" {
		if headless, _ := cmd.Flags().GetBool("headless"); headless {
			return false
		}
	}
	for c := cmd; c != nil; c = c.Parent() {
		if c.Annotations[noMonitorAutostartAnnotation] == "true" {
			return false
		}
		name := c.Name()
		if name == "help" || strings.HasPrefix(name, "__") {
			return false
		}
	}
	return true
}

// installMonitorAutostart wires a PersistentPreRunE on root that calls
// ensureMonitorFn before any non-opt-out command's RunE. If a command
// already has its own PersistentPreRunE, this preserves it.
func installMonitorAutostart(root *cobra.Command) {
	prev := root.PersistentPreRunE
	root.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		if shouldAutostartMonitor(cmd) {
			ensureMonitorFn()
		}
		if prev != nil {
			return prev(cmd, args)
		}
		return nil
	}
}
