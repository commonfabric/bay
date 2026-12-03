package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/spf13/cobra"
)

// runState backs `bay state`.
func runState(eng *engine.Engine, out io.Writer, args []string, dockFlag string, clr bool) error {
	target, state, haveState := splitItemArgs(args)
	notState := false
	if len(args) == 1 && haveState {
		if _, ok := manifest.ParseState(args[0]); !ok {
			target, state, haveState, notState = args[0], "", false, true
		}
	}
	dock, bayID, surface, err := resolveStateTarget(eng, target, dockFlag)
	if err != nil {
		if notState {
			return fmt.Errorf("%q is not a state (see `bay state --help`), and as a bay: %w", target, err)
		}
		return err
	}
	if clr && haveState {
		return fmt.Errorf("--clear takes no state")
	}
	if clr || haveState {
		if surface != "" {
			return eng.SurfaceSetState(dock, bayID, surface, state)
		}
		return eng.BaySetState(dock, bayID, state)
	}
	m, err := eng.LoadManifest()
	if err != nil {
		return err
	}
	bay := m.FindDock(dock).FindBayByID(bayID)
	if bay == nil {
		return fmt.Errorf("bay %q not found in dock %q", bayID, dock)
	}
	printState := func(prefix, word string) {
		if word != "" {
			fmt.Fprintln(out, prefix+manifest.StateMarkOf(word)+" "+word)
		}
	}
	if surface != "" && strings.Contains(target, "/") {
		if s := bay.FindSurface(surface); s != nil {
			printState("", s.State)
		}
		return nil
	}
	word, _ := bay.WorkState()
	printState("", word)
	var panes []manifest.Surface
	for _, s := range bay.Surfaces {
		if s.State != "" {
			panes = append(panes, s)
		}
	}
	if len(panes) > 1 {
		for _, s := range panes {
			printState("  "+s.Name+": ", s.State)
		}
	}
	return nil
}

// resolveStateTarget resolves the target of `bay state` to a bay and, when
// the state belongs to a pane, its surface. An item address with a pane
// names that pane. With no target, the pane the command runs in is the
// target when it is one of the current bay's surfaces, and the bay is
// otherwise. A bay ID or an item address of a bay names the bay.
func resolveStateTarget(eng *engine.Engine, target, dockFlag string) (dock, bay, surface string, err error) {
	if strings.Contains(target, "/") {
		if dockFlag != "" {
			return "", "", "", fmt.Errorf("--dock cannot be combined with an item address")
		}
		dock, bay, surface, err = resolveItemAddress(eng, target)
		return dock, bay, surface, err
	}
	dock, bay, err = resolveBayArg(eng, target, dockFlag)
	if err != nil || target != "self" {
		return dock, bay, "", err
	}
	pane, paneErr := eng.Tmux.CurrentPane()
	if paneErr != nil {
		return dock, bay, "", nil
	}
	paneDock, paneBay, paneSurface, paneErr := surfaceOfPane(eng, pane.ID)
	if errors.Is(paneErr, errNotBayPane) || (paneErr == nil && (paneDock != dock || paneBay != bay)) {
		return dock, bay, "", nil
	}
	return dock, bay, paneSurface, paneErr
}

// stateHelp lists the states, one line each, for the command's help.
func stateHelp() string {
	var b strings.Builder
	for _, m := range manifest.StateMarks {
		fmt.Fprintf(&b, "  %s %-10s %s\n", m.Mark, m.Word, m.Meaning)
	}
	return b.String()
}

func newBayStateCmd() *cobra.Command {
	var dockFlag string
	var clr bool

	cmd := &cobra.Command{
		Use:   "state [id] [<state>]",
		Short: "Read or set a bay's lifecycle state",
		Long: `Read or set the lifecycle state of a bay: one mark that says where the
bay's work is. Each agent sets it at each change of state. Run in a bay's
pane, it sets that pane's state, and the bay's state is the strongest of
its panes' states. The docket view works out the mark on the item's row
from it, and shows it on the item's status page. The state stays when the
session ends, and goes when the pane or the bay is closed.

Give a state by its word or its mark:

` + stateHelp() + `
  bay state                 print the current bay's state
  bay state b3              print bay b3's state
  bay state pr              set the current bay's state
  bay state b3 judging      set by bay ID
  bay state naming/agent ci set one pane's state by its item address
  bay state --clear         remove the state`,
		Args: cobra.RangeArgs(0, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			eng, err := newEngine()
			if err != nil {
				return err
			}
			return runState(eng, os.Stdout, args, dockFlag, clr)
		},
	}

	cmd.Flags().StringVar(&dockFlag, "dock", "", "dock name (disambiguates a bare bay ID)")
	cmd.Flags().BoolVar(&clr, "clear", false, "remove the state")
	return cmd
}

// workState returns the bay's worked-out lifecycle state.
func workState(bay *manifest.Bay) string {
	word, _ := bay.WorkState()
	return word
}
