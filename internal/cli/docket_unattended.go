package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/commonfabric/bay/internal/activity"
	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/headless"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/spf13/cobra"
)

func newDocketUnattendedCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "unattended",
		Short: "List the front items that nobody moves",
		Long: `List the open goals in front that nobody moves next. Somebody moves an item
when an agent or a headless round works in one of its bays now, when it has
an open question or trial, when a report it sent is not handled, or when it
has a hold. A hold counts until the item it names closes or its date comes;
a hold that names neither counts for seven days. A bay's lifecycle state
does not count. Areas are left out.

Each line gives how long nothing has happened on the item: no change to its
record, no prompt and no agent's work in its bays. The command changes
nothing in docket.`,
		Args:        cobra.NoArgs,
		Annotations: map[string]string{noMonitorAutostartAnnotation: "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			now := time.Now()
			found, err := findUnattended(now)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				if found == nil {
					found = []docket.Unattended{}
				}
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(found)
			}
			if len(found) == 0 {
				fmt.Fprintln(out, "Every front item has somebody who moves it next.")
			}
			for _, u := range found {
				told := ""
				if u.Told {
					told = ", reported"
				}
				fmt.Fprintf(out, "%s: %s%s\n", u.Item, ago(now, u.Since), told)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the list as JSON")
	return cmd
}

// findUnattended works out which items nobody moves at now. It is an error
// when bay's record or docket's files cannot be read, so that an item whose
// facts are not known is not taken for one that nobody moves.
func findUnattended(now time.Time) ([]docket.Unattended, error) {
	stateDir, err := docket.StateDir()
	if err != nil {
		return nil, err
	}
	items, err := docket.LoadItems(stateDir)
	if err != nil {
		return nil, err
	}
	reports, err := docket.LoadSentReports(stateDir, items)
	if err != nil {
		return nil, err
	}
	paths := bayPaths()
	m, err := manifest.Load(paths.ManifestFile)
	if err != nil {
		return nil, err
	}
	docket.ApplyBayLinks(items, docket.BayLinksFromManifest(m))
	rounds, err := headless.NewStore(paths.ManifestFile).List("", "")
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	bays, windows := baysOfFrontItems(items, m)
	busy := busyIn(windows, runningRecords()).bays
	for _, r := range rounds {
		if r.State == headless.Running || r.State == headless.Waiting {
			busy[r.Dock+"/"+r.BayID] = true
		}
	}
	// The docket view keeps a file of its own, whose prompts it judges by
	// the keys it saw pressed.
	scanner := activity.Scanner{Home: home, Path: filepath.Join(paths.DataDir, "unattended-activity.json")}
	touches, err := scanner.Scan(bays, now)
	if err != nil {
		return nil, err
	}
	return docket.UnattendedItems(items, docket.MoveFacts{Busy: busy, Touches: touches, Reports: reports}, now), nil
}

// baysOfFrontItems returns the bays of the open items in front, and the
// windows of each, as busyIn takes them.
func baysOfFrontItems(items map[string]docket.Item, m *manifest.Manifest) ([]activity.Bay, map[string][]string) {
	wanted := map[string]bool{}
	for _, item := range items {
		if item.Status == "open" && item.Level == "front" {
			for _, ref := range item.BayRefs() {
				wanted[ref] = true
			}
		}
	}
	var bays []activity.Bay
	windows := map[string][]string{}
	for _, dock := range m.Docks {
		for _, bay := range dock.Bays {
			ref := dock.Name + "/" + bay.ID
			if !wanted[ref] {
				continue
			}
			if bay.Path != "" {
				bays = append(bays, activity.Bay{Ref: ref, Path: config.ExpandPath(bay.Path)})
			}
			for _, s := range bay.Surfaces {
				if s.Tmux != nil && s.Tmux.WindowID != "" {
					windows[ref] = append(windows[ref], dock.Name+"\t"+s.Tmux.WindowID)
				}
			}
		}
	}
	return bays, windows
}
