package engine

import (
	"fmt"
	"os"
)

// DispatchDescribeWorker starts a detached same-binary describe worker
// for a bay, which summarizes the bay's agent conversation into its
// description. Mirrors DispatchPrepareWorker; the monitor calls this on
// its slow cadence. See docs/design/auto-descriptions.md.
func (e *Engine) DispatchDescribeWorker(dockName, bayID string) error {
	if dockName == "" {
		return fmt.Errorf("dock is required")
	}
	if bayID == "" {
		return fmt.Errorf("bay is required")
	}
	return e.dispatchWorker("describe-worker", "--dock", dockName, "--bay", bayID)
}

// DispatchRunningWorker starts a detached `bay running save --scheduled`,
// which saves the list of what runs in each pane.
func (e *Engine) DispatchRunningWorker() error {
	return e.dispatchWorker("running", "save", "--scheduled")
}

// DispatchCarryOnWorker starts a detached `bay carry-on-worker`, which
// carries on the Claude panes that are stopped at a usage limit.
func (e *Engine) DispatchCarryOnWorker() error {
	return e.dispatchWorker("carry-on-worker")
}

// DispatchAttendWorker starts a detached `bay attend-worker`.
func (e *Engine) DispatchAttendWorker() error {
	return e.dispatchWorker("attend-worker")
}

// DispatchBackupWorker starts a detached `bay backup --scheduled`.
func (e *Engine) DispatchBackupWorker() error {
	return e.dispatchWorker("backup", "--scheduled")
}

// dispatchWorker starts this bay program, detached, with args, under the
// engine's config file.
func (e *Engine) dispatchWorker(args ...string) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("finding executable: %w", err)
	}
	var full []string
	if e.configPath != "" {
		full = append(full, "--config", e.configPath)
	}
	full = append(full, args...)
	startWorker := e.startWorker
	if startWorker == nil {
		startWorker = startWorkerProcess
	}
	return startWorker(exe, full)
}
