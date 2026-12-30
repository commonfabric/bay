package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/backup"
	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/monitor"
	"github.com/commonfabric/bay/internal/panes"
	"github.com/commonfabric/bay/internal/running"
	"github.com/spf13/cobra"
)

func newDoctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Run health checks",
		RunE: func(cmd *cobra.Command, args []string) error {
			eng, err := newEngine()
			if err != nil {
				return fmt.Errorf("config: %v", err)
			}
			runDoctor(eng, os.Stdout)
			return nil
		},
	}
}

// runDoctor writes health-check results to w. Shared by `bay doctor` and
// the palette's "Run doctor" entry (which captures the output to show it
// in the popup rather than the underlying pane).
func runDoctor(eng *engine.Engine, w io.Writer) {
	ok := true

	// Check tmux installed
	if _, err := exec.LookPath("tmux"); err != nil {
		fmt.Fprintln(w, "[WARN] tmux not found in PATH")
		ok = false
	} else {
		fmt.Fprintln(w, "[OK] tmux installed")
	}

	// Check agents on PATH
	for name, agent := range eng.Config.Agents {
		if _, err := exec.LookPath(agent.Command); err != nil {
			fmt.Fprintf(w, "[INFO] agent %q (%s) not found in PATH\n", name, agent.Command)
		} else {
			fmt.Fprintf(w, "[OK] agent %q available\n", name)
		}
	}

	// Check configured editor
	if eng.Config.DefaultEditor != "" {
		if _, err := exec.LookPath(eng.Config.DefaultEditor); err != nil {
			fmt.Fprintf(w, "[WARN] configured editor %q not found in PATH\n", eng.Config.DefaultEditor)
			ok = false
		} else {
			fmt.Fprintf(w, "[OK] editor %q available\n", eng.Config.DefaultEditor)
		}
	}

	// Check config validation
	errs := eng.Config.Validate()
	if len(errs) > 0 {
		for _, e := range errs {
			fmt.Fprintf(w, "[WARN] config: %s\n", e)
		}
		ok = false
	} else {
		fmt.Fprintln(w, "[OK] config valid")
	}

	if !checkRecord(w, bayPaths()) {
		ok = false
	}

	// Check dock and bay paths in manifest.
	m, loadErr := eng.LoadManifest()
	if loadErr != nil {
		fmt.Fprintf(w, "[WARN] could not load manifest: %v\n", loadErr)
		ok = false
	} else {
		missingCount := 0
		worktreesWithBranches := 0
		if !checkCleanup(eng, m, w) {
			ok = false
		}
		for i := range m.Docks {
			dock := &m.Docks[i]
			if dock.Path != "" {
				path := config.ExpandPath(dock.Path)
				if _, err := os.Stat(path); err != nil {
					fmt.Fprintf(w, "[WARN] dock %q checkout path %s not accessible\n", dock.Name, path)
					ok = false
				} else {
					fmt.Fprintf(w, "[OK] dock %q checkout accessible\n", dock.Name)
					checkDockAwareness(eng, dock, path, w)
				}
			}
			if !checkSessionMarker(eng, dock, w) {
				ok = false
			}
			for j := range dock.Bays {
				bay := &dock.Bays[j]
				if bay.Worktree != nil && bay.Worktree.Branch != "" {
					worktreesWithBranches++
				}
				if bay.Path == "" {
					continue
				}
				bayPath := config.ExpandPath(bay.Path)
				if _, err := os.Stat(bayPath); err != nil {
					fmt.Fprintf(w, "[WARN] bay %s:%s path missing: %s\n", dock.Name, engine.BayCompactLabel(bay), bayPath)
					missingCount++
					ok = false
				}
			}
		}
		if missingCount == 0 {
			fmt.Fprintln(w, "[OK] all bay paths exist")
		}

		// Warn if gh is missing but we have worktrees that would
		// benefit from PR auto-detection.
		if worktreesWithBranches > 0 {
			if _, ghErr := exec.LookPath("gh"); ghErr != nil {
				fmt.Fprintln(w, "[INFO] gh not installed — PR numbers won't be auto-detected for branches")
			} else {
				fmt.Fprintln(w, "[OK] gh available (PR auto-detection enabled)")
			}
		}

		manifestWarnings := checkManifestConsistency(m, eng.Config)
		if len(manifestWarnings) > 0 {
			for _, warning := range manifestWarnings {
				fmt.Fprintf(w, "[WARN] manifest: %s\n", warning)
			}
			ok = false
		} else {
			fmt.Fprintln(w, "[OK] manifest consistent")
		}

		describeLog := filepath.Join(bayPaths().DataDir, "logs", "describe.log")
		if !checkDescribeHealth(w, eng.Config, m, describeLog) {
			ok = false
		}
	}

	// Check tmux keybindings
	tmuxConfPath := tmuxConfPath()
	if data, err := os.ReadFile(tmuxConfPath); err != nil {
		fmt.Fprintf(w, "[WARN] tmux keybindings not installed (%s not readable)\n", tmuxConfPath)
		ok = false
	} else {
		missing := missingKeybindings(string(data))
		if len(missing) > 0 {
			ids := make([]string, 0, len(missing))
			for _, kb := range missing {
				ids = append(ids, kb.id())
			}
			fmt.Fprintf(w, "[WARN] tmux keybindings missing or out of date: %s\n", strings.Join(ids, ", "))
			ok = false
		} else {
			fmt.Fprintln(w, "[OK] tmux keybindings installed")
		}
	}

	// Check monitor.
	mon, monCfgErr := newMonitorWithConfig()
	if monCfgErr != nil {
		fmt.Fprintf(w, "[WARN] monitor: %v\n", monCfgErr)
		ok = false
	} else if !checkMonitor(w, mon) {
		ok = false
	}

	if !checkBackup(w, eng.Config.Backup, bayPaths().DataDir, time.Now()) {
		ok = false
	}
	if home, err := os.UserHomeDir(); err == nil {
		if !checkRunning(w, running.RealSystem{}, home, bayPaths().DataDir, time.Now()) {
			ok = false
		}
	}
	if list, err := running.Newest(bayPaths().DataDir); err == nil && list != nil && m != nil {
		checkShellConversations(w, list, m)
	}

	if !ok {
		fmt.Fprintln(w, "\nSome checks failed. Run `bay setup` to fix.")
	} else {
		fmt.Fprintln(w, "\nAll checks passed.")
	}
}

// checkSessionMarker reports a live dock session that bay has not
// tagged with @bay-session-id, returning false when it warns. Bay's
// keybindings are scoped to that marker, so an untagged session is one
// where Option+c and friends fall through to the application instead
// of running bay — a whole dock's command keys dead while the
// navigation keys keep working. It happens when a session bay owns is
// recreated by something else (a restored tmux server, or a hand-made
// session with a dock's name); `bay recover` re-tags it.
//
// Warned rather than noted: the symptom is easy to misread as bay
// failing to resolve the dock, and this is the line that tells the two
// apart.
func checkSessionMarker(eng *engine.Engine, dock *manifest.Dock, w io.Writer) bool {
	exists, err := eng.Panes.HasGroup(dock.Name)
	if err == nil && !exists {
		return true
	}
	marker := ""
	if err == nil {
		marker, err = eng.Panes.Marker(panes.OnGroup(dock.Name), panes.GroupIDMarker)
	}
	if err != nil {
		fmt.Fprintf(w, "[WARN] dock %q: tmux did not answer when asked for the session's %s (%v); bay refuses to close panes there until it answers\n",
			dock.Name, panes.GroupIDMarker, err)
		return false
	}
	if marker != "" && marker != dock.SessionID {
		fmt.Fprintf(w, "[WARN] dock %q: tmux session is not the one bay recorded (its %s differs): tmux was restarted, or a recovery did not finish. Bay closes, splits and renames only the panes it can show to be its own; run `bay recover`\n",
			dock.Name, panes.GroupIDMarker)
		return false
	}
	if marker != "" {
		return true
	}
	fmt.Fprintf(w, "[WARN] dock %q: tmux session not tagged %s — bay's command keys are dead there (navigation keys still work); run `bay recover`\n",
		dock.Name, panes.GroupIDMarker)
	return false
}

// checkCleanup reports why cleanup would leave the records of dead panes,
// returning false when it warns.
func checkCleanup(eng *engine.Engine, m *manifest.Manifest, w io.Writer) bool {
	problem := eng.FindCleanupProblem(m)
	if problem == "" {
		return true
	}
	fmt.Fprintf(w, "[WARN] bay does not clean up after closed panes: %s\n", problem)
	return false
}

// checkDockAwareness prints INFO lines for missing bay-awareness setup
// in a dock's worktree dir and checkout (path is the expanded checkout
// path). Non-git checkouts are skipped entirely: `bay dock init` leaves
// them alone — no worktree bays, no gitignore — so there is nothing to
// nudge toward.
func checkDockAwareness(eng *engine.Engine, dock *manifest.Dock, path string, w io.Writer) {
	if !eng.Git.IsGitRepo(path) {
		return
	}
	wtAwareness := filepath.Join(dock.EffectiveWorktreeDir(), engine.WorktreeAwarenessFile)
	if data, err := os.ReadFile(wtAwareness); err != nil || !strings.Contains(string(data), engine.BayAgentGuideRef) {
		fmt.Fprintf(w, "[INFO] dock %q: worktree dir missing bay awareness — run `bay dock init %s`\n", dock.Name, dock.Name)
	}
	for _, pf := range eng.Config.AgentProjectFiles() {
		data, readErr := os.ReadFile(filepath.Join(path, pf.File))
		if readErr == nil && strings.Contains(string(data), engine.BayAgentGuideRef) {
			continue
		}
		ignored, _ := eng.Git.IsIgnored(path, pf.File)
		switch {
		case !ignored:
			fmt.Fprintf(w, "[INFO] dock %q checkout: %s not gitignored — bay leaves it alone; gitignore it and run `bay dock init %s` for checkout bay awareness\n", dock.Name, pf.File, dock.Name)
		case readErr != nil:
			fmt.Fprintf(w, "[INFO] dock %q checkout: %s not found — run `bay dock init %s`\n", dock.Name, pf.File, dock.Name)
		default:
			fmt.Fprintf(w, "[INFO] dock %q checkout: %s missing bay awareness for %s — run `bay dock init %s`\n", dock.Name, pf.File, pf.Agent, dock.Name)
		}
	}
}

// describeFailureWarnThreshold is how many consecutive summarizer failures
// make `bay doctor` warn. One monitor dispatch can start several workers, so
// a single bad cycle already reaches three; any success resets the count.
const describeFailureWarnThreshold = 3

// checkDescribeHealth reports whether the auto-description summarizer is
// working, from the outcomes the describe worker records in the manifest.
// It prints nothing when the backstop is disabled. It returns false after
// printing a warning; logPath is only named in that warning.
func checkDescribeHealth(w io.Writer, cfg *config.Config, m *manifest.Manifest, logPath string) bool {
	if cfg == nil || !cfg.Describe.EffectiveEnabled() {
		return true
	}
	st := m.Describe
	if st == nil || st.ConsecutiveFailures < describeFailureWarnThreshold {
		if st != nil && st.LastSuccessAt > 0 {
			fmt.Fprintf(w, "[OK] auto-descriptions enabled (last summary %s)\n", formatDescribeTime(st.LastSuccessAt))
		} else {
			fmt.Fprintln(w, "[OK] auto-descriptions enabled (no summaries yet)")
		}
		return true
	}
	lastSuccess := "never"
	if st.LastSuccessAt > 0 {
		lastSuccess = formatDescribeTime(st.LastSuccessAt)
	}
	fmt.Fprintf(w, "[WARN] auto-descriptions failing: %d consecutive summarizer failures since %s (last success %s): %s (see %s)\n",
		st.ConsecutiveFailures, formatDescribeTime(st.FailingSince), lastSuccess, st.LastError, logPath)
	return false
}

func formatDescribeTime(unix int64) string {
	return time.Unix(unix, 0).Format("2006-01-02 15:04")
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

// checkMonitor reports whether the monitor runs and is current, and writes
// what it found.
func checkMonitor(w io.Writer, mon *monitor.Monitor) bool {
	assessment, monErr := mon.StatusAssessment(cliVersion)
	if monitorAssessmentLooksUnstarted(assessment, monErr) {
		// Lazy retry: the auto-start hook in
		// PersistentPreRunE forks `bay monitor run` before
		// doctor's RunE runs, but the forked child writes
		// its PID file asynchronously. A first-call check
		// that runs before the child has finished startup may
		// report "not running" or live-without-metadata. The
		// retry only fires on that negative path so the steady
		// state is still instant.
		time.Sleep(150 * time.Millisecond)
		assessment, monErr = mon.StatusAssessment(cliVersion)
	}
	switch {
	case monErr != nil || !assessment.Running:
		var other *monitor.OtherOwnerError
		if errors.As(mon.CheckOwner(), &other) {
			fmt.Fprintf(w, "[WARN] monitor not running, and bay does not start it: %v\n", other)
		} else if monitorAutostartOff() {
			fmt.Fprintf(w, "[WARN] monitor not running; bay commands do not start it while %s is set\n", noMonitorAutostartEnv)
		} else {
			fmt.Fprintln(w, "[WARN] monitor not running")
		}
		return false
	case monitorAssessmentDegraded(assessment):
		fmt.Fprintf(w, "[WARN] %s\n", lowerFirst(formatMonitorStatusOneLine(assessment)))
		return false
	default:
		fmt.Fprintf(w, "[OK] %s\n", lowerFirst(formatMonitorStatusOneLine(assessment)))
		return true
	}
}

// monitorAssessmentLooksUnstarted returns true if the assessment looks like
// the monitor was just forked but hasn't finished writing its files yet.
func monitorAssessmentLooksUnstarted(a monitor.StatusAssessment, err error) bool {
	if err != nil || !a.Running {
		return true
	}
	return a.Freshness == monitor.StatusFreshnessUnknown && a.Reason == monitor.StatusReasonMetadataMissing
}

// monitorAssessmentDegraded reports whether a running monitor is in a state
// that warrants a doctor warning rather than an OK.
func monitorAssessmentDegraded(a monitor.StatusAssessment) bool {
	if a.Freshness == monitor.StatusFreshnessStale || a.Freshness == monitor.StatusFreshnessUnknown {
		return true
	}
	return a.Reason == monitor.StatusReasonHeartbeatStale || a.Idle() != ""
}

// missingKeybindings returns the canonical bindings whose exact line is
// not active in content. Exact-line matching means a binding that has
// fallen behind a canonical change — a renamed agent, or the session
// scoping added in this release — reads as missing, which is the nudge
// to re-run `bay setup`.
func missingKeybindings(content string) []bayKeybinding {
	kept := map[string]bool{}
	if block, found := extractBayBlock(content); found {
		kept = keptKeys(block)
	}
	activeLines := map[string]bool{}
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		activeLines[trimmed] = true
	}
	var missing []bayKeybinding
	for _, kb := range installedKeybindings() {
		if kept[kb.id()] {
			continue
		}
		if !activeLines[kb.canonicalLine()] {
			missing = append(missing, kb)
		}
	}
	return missing
}

func tmuxKeybindingLines() []string {
	var lines []string
	for _, kb := range installedKeybindings() {
		lines = append(lines, kb.canonicalLine())
	}
	return lines
}

func tmuxConfPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".tmux.conf")
}

func checkManifestConsistency(m *manifest.Manifest, cfg *config.Config) []string {
	var warnings []string

	for i := range m.Docks {
		dock := &m.Docks[i]
		seenNames := map[string]bool{}
		for j := range dock.Bays {
			bay := &dock.Bays[j]
			if bay.Name != "" {
				if seenNames[bay.Name] {
					warnings = append(warnings, fmt.Sprintf("dock %s has duplicate bay name %q", dock.Name, bay.Name))
				}
				seenNames[bay.Name] = true
			}

			bayLabel := engine.BayCompactLabel(bay)
			seenSurfaceIDs := map[int]bool{}
			seenSurfaceNames := map[string]bool{}
			for _, s := range bay.Surfaces {
				if seenSurfaceIDs[s.ID] {
					warnings = append(warnings, fmt.Sprintf("bay %s:%s has duplicate surface id %d", dock.Name, bayLabel, s.ID))
				}
				seenSurfaceIDs[s.ID] = true
				if seenSurfaceNames[s.Name] {
					warnings = append(warnings, fmt.Sprintf("bay %s:%s has duplicate surface name %q", dock.Name, bayLabel, s.Name))
				}
				seenSurfaceNames[s.Name] = true
				for _, e := range s.Validate() {
					warnings = append(warnings, fmt.Sprintf("bay %s:%s: %s", dock.Name, bayLabel, e))
				}
			}
		}
	}

	return warnings
}

// checkBackup reports, when a backup repository is configured, whether
// the last copy failed or is more than three intervals old. It returns
// false when it warns.
func checkBackup(w io.Writer, cfg config.BackupConfig, dataDir string, now time.Time) bool {
	if !cfg.Enabled() {
		return true
	}
	st, err := backup.ReadStatus(dataDir)
	switch {
	case err != nil:
		fmt.Fprintf(w, "[WARN] backup: reading its status: %v\n", err)
		return false
	case st.LastError != "":
		fmt.Fprintf(w, "[WARN] backup: the last copy failed: %s (run `bay backup` to see it)\n", st.LastError)
		return false
	case st.LastSuccess.IsZero():
		fmt.Fprintln(w, "[WARN] backup: no copy has been made yet (run `bay backup init`, then `bay backup`)")
		return false
	case now.Sub(st.LastSuccess) > 3*cfg.EffectiveInterval():
		held := ""
		if !st.HeldSince.IsZero() {
			held = fmt.Sprintf("; the gate command has held copies since %s", st.HeldSince.Local().Format(time.DateTime))
		}
		fmt.Fprintf(w, "[WARN] backup: the last copy is %s old%s\n", now.Sub(st.LastSuccess).Round(time.Minute), held)
		return false
	case len(st.Warnings) > 0:
		fmt.Fprintf(w, "[WARN] backup: the last copy has warnings, such as: %s (run `bay backup status` to see all)\n", st.Warnings[0])
		return false
	}
	fmt.Fprintf(w, "[OK] backup: last copy %s ago\n", now.Sub(st.LastSuccess).Round(time.Minute))
	return true
}

// checkShellConversations lists the conversations that the newest list
// of what runs in each pane finds in bay's shell panes. Recovery resumes
// them in those panes.
func checkShellConversations(w io.Writer, list *running.List, m *manifest.Manifest) {
	shell := map[string]bool{}
	for _, d := range m.Docks {
		for _, b := range d.Bays {
			for _, s := range b.Surfaces {
				if s.Type == manifest.SurfaceTypeShell {
					shell[d.Name+"/"+b.ID+":"+s.Name] = true
				}
			}
		}
	}
	var found []string
	for _, p := range list.Panes {
		label := p.Dock + "/" + p.Bay + ":" + p.Surface
		if p.Agent != nil && p.Agent.Conversation != "" && shell[label] {
			found = append(found, label)
		}
	}
	if len(found) == 0 {
		return
	}
	fmt.Fprintf(w, "[INFO] running: %d conversations run in shell panes: %s. Recovery resumes them there; to run one in an agent pane, start that pane with --account\n", len(found), strings.Join(found, ", "))
}

// checkRunning reports whether bay can name the conversation of each
// running Claude, and whether the list of what runs in each pane is being
// saved. Claude's per-process files are not a documented interface: a new
// version of Claude can change them.
func checkRunning(w io.Writer, sys running.System, home, dataDir string, now time.Time) bool {
	ok := true
	paths := running.ClaudeRecordPaths(sys, home)
	var bad []string
	for _, p := range paths {
		if _, err := running.ReadClaudeRecord(sys, p); err != nil {
			bad = append(bad, p)
		}
	}
	if len(bad) > 0 {
		fmt.Fprintf(w, "[WARN] running: %d of %d of Claude's per-process files cannot be read, such as %s; the list of what runs cannot name their conversations\n", len(bad), len(paths), bad[0])
		ok = false
	} else if len(paths) > 0 {
		fmt.Fprintf(w, "[OK] running: Claude's per-process files can be read (%d)\n", len(paths))
	}
	saved, err := running.SavedLists(dataDir)
	switch {
	case err != nil:
		fmt.Fprintf(w, "[WARN] running: reading the saved lists: %v\n", err)
		ok = false
	case len(saved) == 0:
		fmt.Fprintln(w, "[INFO] running: no list of what runs in each pane is saved yet; the monitor saves one every 5 minutes")
	case now.Sub(saved[len(saved)-1].Made) > 3*running.Interval:
		fmt.Fprintf(w, "[WARN] running: the newest list of what runs in each pane is %s old; the monitor saves one every 5 minutes\n", now.Sub(saved[len(saved)-1].Made).Round(time.Minute))
		ok = false
	default:
		fmt.Fprintf(w, "[OK] running: list of what runs saved %s ago\n", now.Sub(saved[len(saved)-1].Made).Round(time.Minute))
	}
	return ok
}

// reportOtherBuilds names the running bay programs that are not this build.
// A change of the record's format waits until none is left.
func reportOtherBuilds(w io.Writer, p config.Paths) {
	others, err := olderBayPrograms(p.DataDir)
	switch {
	case err != nil:
		fmt.Fprintf(w, "[INFO] programs: finding the running bay programs: %v\n", err)
	case len(others) == 0:
		fmt.Fprintln(w, "[OK] programs: every running bay program is this build")
	default:
		fmt.Fprintf(w, "[INFO] programs: %d running bay program(s) are not this build; restart them to have them read the record as this one does\n", len(others))
		for _, o := range others {
			fmt.Fprintf(w, "       %s\n", o)
		}
	}
}

// checkRecord reports where bay's record is kept, and any problem with
// its files or with moving it out of manifest.json.
func checkRecord(w io.Writer, p config.Paths) bool {
	if !manifest.HasRecord(p.ManifestFile) {
		if why := recordMoveProblem(p); why != "" {
			fmt.Fprintf(w, "[WARN] the record is still in manifest.json; the last try to move it: %s\n", why)
			return false
		}
		fmt.Fprintln(w, "[INFO] the record is still in manifest.json; the next bay command moves it")
		return true
	}
	problems := manifest.CheckRecord(p.ManifestFile)
	for _, problem := range problems {
		fmt.Fprintf(w, "[WARN] record: %s\n", problem)
	}
	if len(problems) == 0 {
		fmt.Fprintf(w, "[OK] record in %s matches its schema\n", filepath.Join(p.DataDir, manifest.RecordDir))
	}
	reportOtherBuilds(w, p)
	if why := tabsMoveProblem(p); why != "" {
		fmt.Fprintf(w, "[WARN] record: the bays' files are not in their items' folders yet; the last try to move them: %s\n", why)
		return false
	}
	return len(problems) == 0
}
