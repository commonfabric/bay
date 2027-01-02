package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/spf13/cobra"
)

func newDocketPriorityCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "priority <item>",
		Short: "Show an item's level, place, share of the machine and the items above it",
		Long: `Show what says how important a docket item's work is: its level, its place
among the open items with the same parent, its share of the machine, and
the items above it. An item with no share of its own has the share of the
nearest item above that has one.

Other programs use this command with --json and do not read docket's files.
'docket set <area> --share <number>' sets a share, which only an area can
be given.`,
		Args:        cobra.ExactArgs(1),
		Annotations: map[string]string{noMonitorAutostartAnnotation: "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			stateDir, err := docket.StateDir()
			if err != nil {
				return err
			}
			items, err := docket.LoadItems(stateDir)
			if err != nil {
				return err
			}
			order, err := docket.LoadRootOrder(stateDir)
			if err != nil {
				return err
			}
			p, err := docket.PriorityOf(items, order, args[0])
			if err != nil {
				return err
			}
			if asJSON {
				enc := json.NewEncoder(cmd.OutOrStdout())
				enc.SetIndent("", "  ")
				return enc.Encode(p)
			}
			printPriority(cmd.OutOrStdout(), p)
			return nil
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print it as JSON")
	return cmd
}

func printPriority(w io.Writer, p docket.Priority) {
	fmt.Fprintf(w, "%s: %s", p.Item, p.Level)
	if p.Status != "open" {
		fmt.Fprintf(w, ", %s", p.Status)
	}
	fmt.Fprintln(w)
	if p.Place > 0 {
		note := ""
		if p.New {
			note = ", new: nobody has chosen its place"
		}
		fmt.Fprintf(w, "place: %d of %d%s\n", p.Place, p.Siblings, note)
	}
	switch {
	case p.Share == nil:
		fmt.Fprintln(w, "share: none set")
	case p.ShareFrom == p.Item:
		fmt.Fprintf(w, "share: %g\n", *p.Share)
	default:
		fmt.Fprintf(w, "share: %g, from %s\n", *p.Share, p.ShareFrom)
	}
	if len(p.Parents) > 0 {
		fmt.Fprintf(w, "under: %s\n", strings.Join(p.Parents, ", "))
	}
}
