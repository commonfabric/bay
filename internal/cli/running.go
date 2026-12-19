package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/running"
	tmuxpkg "github.com/commonfabric/bay/internal/tmux"
	"github.com/spf13/cobra"
)

func newRunningCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "running",
		Short: "List what runs in each tmux pane, and save the list",
		Long: `Bay's monitor saves a list of what runs in each tmux pane every 5
minutes, in the running folder of bay's data folder, and keeps the last 12
and the newest one made before the tmux server started. It saves no list
when tmux cannot say when its server started.
Each entry names the pane's tmux session, window and folder, its dock, bay
and pane name, and the agent that runs in it: its program, its login, and
the conversation it holds. The hourly backup copies the lists.

An agent's conversation is found from its program's own files: Claude's
file for each running process, and the conversation file that Codex or
Antigravity (agy) holds open.`,
		Args: cobra.NoArgs,
		// The monitor runs `bay running save`; it starts no monitor.
		Annotations: map[string]string{noMonitorAutostartAnnotation: "true"},
	}
	cmd.AddCommand(newRunningSaveCmd(), newRunningShowCmd())
	return cmd
}

func newRunningSaveCmd() *cobra.Command {
	var scheduled bool
	cmd := &cobra.Command{
		Use:   "save",
		Short: "Make a list of what runs in each pane now, and save it",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			if scheduled {
				out = io.Discard
			}
			path, err := saveRunning(time.Now())
			if err != nil {
				return err
			}
			if path == "" {
				fmt.Fprintln(out, "Not saved: no pane of a bay runs, and the last list named some. Run bay recover first.")
				return nil
			}
			fmt.Fprintln(out, path)
			return nil
		},
	}
	cmd.Flags().BoolVar(&scheduled, "scheduled", false, "run as the monitor's save: print nothing")
	_ = cmd.Flags().MarkHidden("scheduled")
	return cmd
}

// buildRunning makes a list of what runs in each pane of the tmux server
// that t reads. started is when that server started; zero when it is not
// known.
func buildRunning(t tmuxpkg.Interface, manifestFile string, now, started time.Time) (*running.List, error) {
	rows, err := t.ListPaneRows()
	if err != nil {
		return nil, err
	}
	m, err := manifest.Load(manifestFile)
	if errors.Is(err, fs.ErrNotExist) {
		m, err = manifest.New(), nil
	}
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	host, _ := os.Hostname()
	return running.Build(running.Inputs{
		Sys: running.RealSystem{}, Panes: rows, Manifest: m, Home: home, Host: host, Now: now, ServerStarted: started,
	})
}

// liveRunningEvery is how often the docket view makes a new list of what
// runs in each pane.
const liveRunningEvery = 30 * time.Second

// liveRunning makes a list of what runs in each pane every
// liveRunningEvery, beside the caller, for a program that stays open. A nil
// liveRunning makes none.
type liveRunning struct {
	build func(now time.Time) (*running.List, error)

	mu     sync.Mutex
	busy   bool
	asked  time.Time
	newest *running.List
}

// viewRunning makes the lists of the docket view's list and status page.
// It is nil in a program that does not stay open.
var viewRunning *liveRunning

func newLiveRunning() *liveRunning {
	return &liveRunning{build: func(now time.Time) (*running.List, error) {
		return buildRunning(tmuxpkg.NewReal(), bayPaths().ManifestFile, now, time.Time{})
	}}
}

// get returns the newest list made, or nil before the first is, and starts
// the next when it is due. It does not wait for it.
func (l *liveRunning) get(now time.Time) *running.List {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.busy && now.Sub(l.asked) >= liveRunningEvery {
		l.busy, l.asked = true, now
		go func() {
			list, err := l.build(now)
			l.mu.Lock()
			defer l.mu.Unlock()
			l.busy = false
			if err == nil {
				l.newest = list
			}
		}()
	}
	return l.newest
}

// saveRunning makes a list of the tmux server's panes and saves it in
// bay's data folder. It saves nothing, and returns "", when the list
// names no pane of a bay and the newest saved list does: the tmux server
// was started again and its bays are not recovered yet.
func saveRunning(now time.Time) (string, error) {
	eng, err := newEngine()
	if err != nil {
		return "", err
	}
	started, err := eng.Tmux.ServerStarted()
	if err == nil && started.IsZero() {
		err = fmt.Errorf("tmux gave no time")
	}
	if err != nil {
		return "", fmt.Errorf("not saved: when the tmux server started is not known: %w", err)
	}
	list, err := buildRunning(eng.Tmux, bayPaths().ManifestFile, now, started)
	if err != nil {
		return "", err
	}
	dataDir := bayPaths().DataDir
	if !list.NamesBays() {
		if newest, err := running.Newest(dataDir); err == nil && newest != nil && newest.NamesBays() {
			return "", nil
		}
	}
	return running.Save(dataDir, list, running.Keep)
}

func newRunningShowCmd() *cobra.Command {
	var asJSON, all bool
	cmd := &cobra.Command{
		Use:   "show",
		Short: "Show the newest saved list",
		Long: `Show the newest saved list of what runs in each pane. By default it
shows the panes that run an agent; --all shows every pane.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			list, err := running.Newest(bayPaths().DataDir)
			if err != nil {
				return err
			}
			if list == nil {
				return fmt.Errorf("no list is saved yet; run bay running save")
			}
			out := cmd.OutOrStdout()
			if asJSON {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(list)
			}
			printRunning(out, list, all)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the list as JSON")
	cmd.Flags().BoolVar(&all, "all", false, "show every pane, not only those that run an agent")
	return cmd
}

// printRunning prints one row for each pane of the list.
func printRunning(out io.Writer, list *running.List, all bool) {
	fmt.Fprintf(out, "Made %s on %s\n\n", list.Made, list.Host)
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "PANE\tBAY\tITEM\tPROGRAM\tLOGIN\tCONVERSATION\tFOUND\tSTATUS")
	for _, p := range list.Panes {
		if p.Agent == nil && !all {
			continue
		}
		where := p.Session + ":" + p.PaneID
		bay := "-"
		if p.Bay != "" {
			bay = p.Dock + "/" + p.Bay + "/" + p.Surface
		}
		program, login, conversation, found, status := "-", "-", "-", "-", "-"
		if a := p.Agent; a != nil {
			program, found = a.Program, a.Found
			if a.Login != "" {
				login = homeRelative(a.Login, list.Home)
			}
			if a.Conversation != "" {
				conversation = a.Conversation
			}
			if a.Status != "" {
				status = a.Status
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", where, bay, orDash(p.Item), program, login, conversation, found, status)
	}
	_ = tw.Flush()
}

// homeRelative writes a path under home as ~/rest.
func homeRelative(path, home string) string {
	if home != "" {
		if rest, ok := strings.CutPrefix(path, home+string(filepath.Separator)); ok {
			return "~/" + rest
		}
	}
	return path
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
