package cli

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/spf13/cobra"
)

// starter starts sessions for docket items.
type starter struct {
	eng      *engine.Engine
	out      io.Writer
	stateDir string // docket's
	// docket runs docket with args, and stdin as its input.
	docket func(stdin string, args ...string) error
}

func newStarter(out io.Writer) (starter, error) {
	eng, err := newEngine()
	if err != nil {
		return starter{}, err
	}
	stateDir, err := docket.StateDir()
	if err != nil {
		return starter{}, err
	}
	return starter{eng: eng, out: out, stateDir: stateDir, docket: runDocketInput}, nil
}

func runDocketInput(stdin string, args ...string) error {
	cmd := exec.Command("docket", args...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("docket %s: %s", args[0], msg)
	}
	return nil
}

func newStartCmd() *cobra.Command {
	var dock, agent string
	var show bool
	cmd := &cobra.Command{
		Use:   "start <item>",
		Short: "Start a session for a docket item that has no bay",
		Long: `Start a session for a docket item that has no bay.

Creates a bay for the item, without leaving the current window, and starts
an agent in it that begins from the item's record. The item is an open goal
or area with no primary bay, whether or not it had one before. The bay
begins at the default branch as last fetched, also when an earlier bay of
the item left a branch.

  bay start view-search               create the bay and start the agent
  bay start view-search --dock labs   in another dock
  bay start --show view-search        what the agent would be given`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := newStarter(cmd.OutOrStdout())
			if err != nil {
				return err
			}
			if show {
				return s.show(args[0])
			}
			if dock == "" {
				if dock, err = resolveCurrentDock(s.eng); err != nil {
					return fmt.Errorf("%w; name the dock with --dock", err)
				}
			}
			if agent == "default" {
				agent = ""
			}
			return s.start(args[0], dock, agent)
		},
	}
	f := cmd.Flags()
	f.StringVar(&dock, "dock", "", "dock for the bay (defaults to the current one)")
	f.StringVar(&agent, "agent", "", "agent to start (default: the dock's); claude or codex, or a profile of one")
	f.BoolVar(&show, "show", false, "print what the agent would be given, and change nothing")
	return cmd
}

// startPrompt is the first instruction of the agent started on an item.
func startPrompt(item string) string {
	return fmt.Sprintf("Take over the docket item %s. Run `docket show %s` and start from its record: "+
		"State says where the work stands, History how it got there, and Handoff what an earlier session or conversation left for you, if there was one. "+
		"Begin by saying in a few lines where it stands and what you would ask first. "+
		"Unless the record says the work is approved, this is a design discussion: do not build anything yet.", item, item)
}

// item returns the item with the given name or old name.
func (s starter) item(name string) (docket.Item, error) {
	items, err := docket.LoadItems(s.stateDir)
	if err != nil {
		return docket.Item{}, err
	}
	item, ok := items[docket.Renamed(name, docket.Renames(items))]
	if !ok || name == docket.RootItem {
		return docket.Item{}, fmt.Errorf("docket has no item %q", name)
	}
	return item, nil
}

// show prints the first instruction and the item's record, and changes
// nothing.
func (s starter) show(name string) error {
	item, err := s.item(name)
	if err != nil {
		return err
	}
	record, err := os.ReadFile(filepath.Join(s.stateDir, "items", item.Name, "record.md"))
	if err != nil {
		return err
	}
	fmt.Fprintf(s.out, "An agent started with `bay start %s` is given this instruction:\n\n%s\n\nThe record it reads:\n\n%s\n",
		item.Name, startPrompt(item.Name), strings.TrimSpace(string(record)))
	return nil
}

// start creates the item's bay and starts an agent in it. A bay recorded
// under an old name of the item counts as the item's.
func (s starter) start(name, dock, agent string) error {
	item, err := s.item(name)
	if err != nil {
		return err
	}
	if item.Status != "open" {
		return fmt.Errorf("docket item %s is closed; reopen it first: docket reopen %s", item.Name, item.Name)
	}
	m, err := s.eng.LoadManifest()
	if err != nil {
		return err
	}
	renames := docket.Renames(map[string]docket.Item{item.Name: item})
	for _, b := range docket.BayLinksFromManifest(m) {
		if b.Role == "" && docket.Renamed(b.Item, renames) == item.Name {
			return fmt.Errorf("item %s already has a bay, %s; open an agent there", item.Name, b.Ref)
		}
	}
	bay, err := s.eng.BayNew(engine.BayNewOptions{
		Dock: dock, Item: item.Name, Agent: agent, RequireAgent: true,
		Prompt: startPrompt(item.Name), Background: true,
	})
	if bay == nil {
		return err
	}
	if err != nil {
		fmt.Fprintf(s.out, "Warning: %s\n", err)
	}
	ref := dock + "/" + bay.ID
	if err := s.docket("", "site", item.Name, "bay", ref); err != nil {
		fmt.Fprintf(s.out, "Warning: the bay was started, but docket did not record it: %s\n", err)
	}
	if err := s.docket("", "log", item.Name, "An agent was started on this item in "+ref+"."); err != nil {
		fmt.Fprintf(s.out, "Warning: %s\n", err)
	}
	fmt.Fprintf(s.out, "Started an agent on %s in %s.\n", item.Name, ref)
	return nil
}
