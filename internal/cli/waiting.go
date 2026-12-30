package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/commontoolsinc/bay/internal/engine"
	"github.com/commontoolsinc/bay/internal/manifest"
	"github.com/commontoolsinc/bay/internal/monitor"
	"github.com/commontoolsinc/bay/internal/tmux"
	"github.com/spf13/cobra"
)

// newWaitingCmd groups diagnostics for agent-waiting (Option-R) detection.
func newWaitingCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "waiting",
		Short: "Inspect agent-waiting (Option-R) prompt detection",
		// Diagnostic surface: never auto-start the monitor here, so
		// `capture` can honestly report whether the monitor is running
		// rather than starting it as a side effect of being asked.
		Annotations: map[string]string{noMonitorAutostartAnnotation: "true"},
	}
	cmd.AddCommand(newWaitingCaptureCmd())
	return cmd
}

func newWaitingCaptureCmd() *cobra.Command {
	var paneID string
	cmd := &cobra.Command{
		Use:   "capture",
		Short: "Capture a pane and test it against the waiting patterns",
		Long: fmt.Sprintf(`Capture a pane exactly as the monitor sees it (last %d lines, ANSI
stripped) and test it against the waiting-patterns file.

If a pattern already matches, prints which one and saves nothing. If none
match — the case worth fixing — saves a timestamped sample under the bay
data dir so you can turn it into a new pattern later.

Bind it to a key so you can fire it while focused on an agent's prompt
(Alt-keys reach tmux before the agent does):

  bind -n M-R run-shell "bay waiting capture --pane '#{pane_id}'"

Pass --pane #{pane_id} from the binding so it targets the focused pane
rather than asking tmux which pane is "current".`, monitor.CaptureLines),
		Annotations: map[string]string{noMonitorAutostartAnnotation: "true"},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runWaitingCapture(cmd, paneID)
		},
	}
	cmd.Flags().StringVar(&paneID, "pane", "", "tmux pane ID to capture (default: current pane)")
	return cmd
}

func runWaitingCapture(cmd *cobra.Command, paneID string) error {
	eng, err := newEngine()
	if err != nil {
		return err
	}
	p := bayPaths()

	if paneID == "" {
		paneID, err = eng.Tmux.CurrentPaneID()
		if err != nil {
			return fmt.Errorf("cannot determine current pane (pass --pane): %w", err)
		}
	}

	raw, err := eng.Tmux.CapturePane(paneID, monitor.CaptureLines)
	if err != nil {
		return fmt.Errorf("capturing pane %s: %w", paneID, err)
	}
	content := monitor.StripANSI(raw)

	patterns, err := monitor.LoadPatterns(p.PatternsFile)
	if err != nil {
		return fmt.Errorf("loading patterns: %w", err)
	}

	// Already recognized → nothing to fix. Report which pattern fired.
	if hit := firstMatchingPattern(content, patterns); hit != "" {
		flashAndPrint(cmd, eng.Tmux, fmt.Sprintf("bay: prompt already detected — /%s/", hit))
		return nil
	}

	if strings.TrimSpace(content) == "" {
		flashAndPrint(cmd, eng.Tmux, "bay: pane is empty — nothing to capture")
		return nil
	}

	dockName, bay, surface := resolvePaneSurface(eng, paneID)
	monitorRunning := waitingMonitorRunning()

	path, err := writeWaitingSample(p.DataDir, content, sampleMeta{
		pane:           paneID,
		dockName:       dockName,
		bay:            bay,
		surface:        surface,
		monitorRunning: monitorRunning,
	})
	if err != nil {
		return fmt.Errorf("writing sample: %w", err)
	}

	// Lead with the likeliest reason a real prompt would go unseen, so the
	// user doesn't chase a pattern when the cause is elsewhere.
	note := ""
	switch {
	case !monitorRunning:
		note = " (monitor NOT running — `bay monitor start`)"
	case surface != nil && !monitor.Monitorable(*surface):
		note = fmt.Sprintf(" (note: %s surface isn't monitored)", surface.Type)
	}
	flashAndPrint(cmd, eng.Tmux, fmt.Sprintf("bay: no pattern matched — saved sample%s", note))
	fmt.Fprintln(cmd.OutOrStdout(), path)
	return nil
}

// firstMatchingPattern returns the source of the first pattern that matches
// content, or "" if none do. Mirrors monitor.CheckPane but names the hit.
func firstMatchingPattern(content string, patterns []*regexp.Regexp) string {
	for _, p := range patterns {
		if p.MatchString(content) {
			return p.String()
		}
	}
	return ""
}

// resolvePaneSurface finds the bay and surface owning a tmux pane, scanning
// every dock. Returns ("", nil, nil) when no tracked surface matches (e.g. a
// raw shell pane). Dock-level surfaces resolve with a nil bay.
func resolvePaneSurface(eng *engine.Engine, paneID string) (string, *manifest.Bay, *manifest.Surface) {
	m, err := eng.LoadManifest()
	if err != nil {
		return "", nil, nil
	}
	for i := range m.Docks {
		dock := &m.Docks[i]
		for j := range dock.Bays {
			bay := &dock.Bays[j]
			for k := range bay.Surfaces {
				if s := &bay.Surfaces[k]; s.Tmux != nil && s.Tmux.PaneID == paneID {
					return dock.Name, bay, s
				}
			}
		}
		for k := range dock.Surfaces {
			if s := &dock.Surfaces[k]; s.Tmux != nil && s.Tmux.PaneID == paneID {
				return dock.Name, nil, s
			}
		}
	}
	return "", nil, nil
}

// waitingMonitorRunning reports whether the background monitor process is
// alive. A capture that no pattern matched is a false gap if the monitor
// isn't running at all, so we surface that up front.
func waitingMonitorRunning() bool {
	mon, err := newMonitorWithConfig()
	if err != nil {
		return false
	}
	running, _, _ := mon.Status()
	return running
}

// flashAndPrint shows msg in the tmux status line (so a keybinding gives
// feedback) and writes it to stdout (so a manual run does too). The tmux
// call is best-effort — a manual run outside tmux just prints.
func flashAndPrint(cmd *cobra.Command, t tmux.Interface, msg string) {
	fmt.Fprintln(cmd.OutOrStdout(), msg)
	_ = t.DisplayMessage(msg, 4000)
}

type sampleMeta struct {
	pane           string
	dockName       string
	bay            *manifest.Bay
	surface        *manifest.Surface
	monitorRunning bool
}

// writeWaitingSample writes an ANSI-stripped capture plus a context header to
// a fresh timestamped file under <dataDir>/waiting-samples, returning its path.
func writeWaitingSample(dataDir, content string, meta sampleMeta) (string, error) {
	dir := filepath.Join(dataDir, "waiting-samples")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}

	now := time.Now()
	label := "unknown"
	if meta.bay != nil {
		label = manifest.BayLabel(meta.bay.ID, meta.bay.Name)
	}
	name := fmt.Sprintf("%s-%s.txt", now.Format("20060102-150405"), sampleFilenameSafe(label))
	path := filepath.Join(dir, name)

	var b strings.Builder
	fmt.Fprintln(&b, "# bay waiting sample — a prompt the monitor did NOT recognize")
	fmt.Fprintf(&b, "# captured: %s\n", now.Format(time.RFC3339))
	fmt.Fprintf(&b, "# bay:      %s (dock: %s)\n", label, orDash(meta.dockName))
	if meta.surface != nil {
		fmt.Fprintf(&b, "# surface:  %s (type: %s, monitored: %t)\n", meta.surface.Name, meta.surface.Type, monitor.Monitorable(*meta.surface))
	} else {
		fmt.Fprintln(&b, "# surface:  unknown (pane is not a tracked bay surface)")
	}
	fmt.Fprintf(&b, "# pane:     %s\n", meta.pane)
	fmt.Fprintf(&b, "# monitor:  %s\n", runningWord(meta.monitorRunning))
	fmt.Fprintf(&b, "# below: ANSI-stripped, last %d lines — exactly what the monitor matches\n", monitor.CaptureLines)
	fmt.Fprintln(&b, "# ----------------------------------------------------------------")
	b.WriteString(content)
	if !strings.HasSuffix(content, "\n") {
		b.WriteByte('\n')
	}

	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

var sampleUnsafeRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// sampleFilenameSafe collapses anything outside [A-Za-z0-9._-] to a dash so a
// bay label is usable in a filename. Empty input yields "unknown".
func sampleFilenameSafe(s string) string {
	s = strings.Trim(sampleUnsafeRe.ReplaceAllString(s, "-"), "-")
	if s == "" {
		return "unknown"
	}
	return s
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

func runningWord(running bool) string {
	if running {
		return "running"
	}
	return "NOT running"
}
