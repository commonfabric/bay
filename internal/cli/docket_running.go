package cli

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/headless"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/running"
	"github.com/spf13/cobra"
)

// runningEntry is a session or a headless round that runs now, as
// bay docket running prints it.
type runningEntry struct {
	Item     string    `json:"item,omitempty"`
	Bay      string    `json:"bay,omitempty"` // dock/bay
	Tab      string    `json:"tab,omitempty"` // the name on the bay's tab
	Pane     string    `json:"pane,omitempty"`
	Round    string    `json:"round,omitempty"` // of a headless round
	Program  string    `json:"program"`
	Login    string    `json:"login,omitempty"`
	Computer string    `json:"computer"`
	State    string    `json:"state"`
	Since    time.Time `json:"since,omitzero"` // when it took the state
}

func newDocketRunningCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "running",
		Short: "List every agent session and headless round that runs, with its item",
		Long: `List every agent session in a tmux pane and every headless round that runs
or waits for its turn: its docket item, its tab, its program, its login, the
computer it runs on, its state, and how long it has had that state.

The state is what Claude says of its session: busy, idle, waiting (for a
person), or shell (idle, while a command it started runs). Codex and
Antigravity do not say it, so their state is running, with no time. A
headless round is running or waiting (for its turn).`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{noMonitorAutostartAnnotation: "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			now := time.Now()
			paths := bayPaths()
			list, err := buildRunning(newHost(), paths.ManifestFile, now, time.Time{})
			if err != nil {
				return err
			}
			rounds, err := headless.NewStore(paths.ManifestFile).List("", "")
			if err != nil {
				return err
			}
			m, err := manifest.Load(paths.ManifestFile)
			if errors.Is(err, fs.ErrNotExist) {
				m, err = manifest.New(), nil
			}
			if err != nil {
				return err
			}
			entries := runningEntries(list, rounds, m)
			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(entries)
			}
			return printRunningEntries(cmd.OutOrStdout(), entries, now)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the list as JSON")
	return cmd
}

// runningEntries joins the sessions of list and the active rounds, by item.
// Those without an item come last. A bay's tab has its full label, which the
// tab shows shortened when there is little room.
func runningEntries(list *running.List, rounds []headless.Record, m *manifest.Manifest) []runningEntry {
	entries := []runningEntry{}
	tabs := map[string]string{}
	for d := range m.Docks {
		for b := range m.Docks[d].Bays {
			bay := &m.Docks[d].Bays[b]
			tabs[m.Docks[d].Name+"/"+bay.ID] = engine.BayCompactLabel(bay)
		}
	}
	for _, p := range list.Panes {
		ref := ""
		if p.Bay != "" {
			ref = p.Dock + "/" + p.Bay
		}
		if a := p.Agent; a != nil {
			entries = append(entries, runningEntry{
				Item: p.Item, Bay: ref, Tab: cmp.Or(tabs[ref], p.WindowName), Pane: p.PaneID, Program: a.Program, Login: a.Login,
				Computer: list.Host, State: cmp.Or(a.Status, "running"), Since: a.StatusAt,
			})
		}
	}
	for _, r := range rounds {
		if r.State != headless.Running && r.State != headless.Waiting {
			continue
		}
		e := runningEntry{Item: r.Item, Bay: r.Dock + "/" + r.BayID, Round: r.ID(), Program: r.Program, Login: r.Login,
			Computer: list.Host, State: r.State, Since: r.Created}
		if r.State == headless.Running && r.Started != nil {
			e.Since = *r.Started
		}
		e.Tab = tabs[e.Bay]
		entries = append(entries, e)
	}
	slices.SortStableFunc(entries, func(x, y runningEntry) int {
		if (x.Item == "") != (y.Item == "") {
			return cmp.Compare(y.Item, x.Item)
		}
		return cmp.Or(cmp.Compare(x.Item, y.Item), cmp.Compare(x.Bay, y.Bay))
	})
	return entries
}

// printRunningEntries prints entries as a table. A part that is not known is "-".
func printRunningEntries(out io.Writer, entries []runningEntry, now time.Time) error {
	if len(entries) == 0 {
		_, err := fmt.Fprintln(out, "No agent session and no headless round runs.")
		return err
	}
	home, _ := os.UserHomeDir()
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ITEM\tTAB\tPROGRAM\tLOGIN\tCOMPUTER\tSTATE\tFOR")
	for _, e := range entries {
		tab, login, since := cmp.Or(e.Tab, e.Bay), e.Login, "-"
		if dock, _, ok := strings.Cut(e.Bay, "/"); ok && e.Tab != "" {
			tab = dock + "/" + e.Tab
		}
		if e.Round != "" {
			tab += " " + e.Round
		}
		if rel, err := filepath.Rel(home, login); login != "" && err == nil && filepath.IsLocal(rel) {
			login = "~/" + rel
		}
		if !e.Since.IsZero() {
			since = ago(now, e.Since)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", cmp.Or(e.Item, "-"), cmp.Or(tab, "-"), e.Program, cmp.Or(login, "-"), cmp.Or(e.Computer, "-"), e.State, since)
	}
	return w.Flush()
}
