package cli

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/spf13/cobra"
)

// notesRole is the role of an item's notes bay when the item has a bay of
// its own. Without one, the notes bay is the item's own.
const notesRole = "notes"

func newNotesCmd() *cobra.Command {
	var dock, agent string
	var withAgent bool
	cmd := &cobra.Command{
		Use:   "notes [item]",
		Short: "Open a docket item's notes folder as a bay",
		Long: `Open the notes folder of a docket item as a bay, with a shell in it.
Without an item, it is the item of the current bay.

The folder is in the item's own folder of docket, so the bay needs no
worktree, and closing it deletes nothing. The bay is made without leaving the
current window. When the item has no bay of its own, this one is. When the
notes folder is open already, the command names its bay.

With --with-agent, an agent starts in place of the shell. It begins from the
item's record, as its lead when the item had no bay of its own, and as a
helper otherwise.

  bay notes view-search                a shell in the item's notes
  bay notes view-search --with-agent   an agent there
  bay notes                            the notes of the current bay's item`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := newStarter(cmd.OutOrStdout())
			if err != nil {
				return err
			}
			name := ""
			if len(args) > 0 {
				name = args[0]
			} else {
				m, err := s.eng.LoadManifest()
				if err != nil {
					return err
				}
				d, b, err := s.eng.ResolveSelf()
				if err != nil {
					return err
				}
				if bay := bayOfRef(m, d+"/"+b); bay != nil {
					name = bay.Item
				}
				if name == "" {
					return fmt.Errorf("bay %s/%s works on no docket item; name the item", d, b)
				}
			}
			if dock == "" {
				if dock, err = s.offeredDock(name, giveDock); err != nil {
					return err
				}
			}
			if dock == "" {
				if dock, err = resolveCurrentDock(s.eng); err != nil {
					return err
				}
			}
			return s.notes(name, dock, agent, "", withAgent || agent != "")
		},
	}
	cmd.Flags().StringVar(&dock, "dock", "", "dock whose tmux session holds the bay (default: as for bay start)")
	cmd.Flags().BoolVar(&withAgent, "with-agent", false, "start an agent that begins from the item's record")
	cmd.Flags().StringVar(&agent, "agent", "", "start this agent; implies --with-agent")
	return cmd
}

// notesDir is the item's notes folder.
func (s starter) notesDir(item docket.Item) string {
	return filepath.Join(docket.ItemDir(s.stateDir, item), "notes")
}

// launchInNotes starts the first agent of an item that has no bay, in the
// item's notes folder. The dock's tmux session holds the bay. With no prompt
// the agent gets no instruction.
func (s starter) launchInNotes(name, dock, agent, prompt string) error {
	item, err := s.item(name)
	if err != nil {
		return err
	}
	dir := s.notesDir(item)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return s.launch(item.Name, engine.BayNewOptions{Dock: dock, Dir: dir, Agent: agent, Prompt: prompt})
}

// notes opens the item's notes folder as a bay in the dock, with an agent or
// a shell in it. It makes the folder when there is none. The agent's first
// instruction is prompt, or when that is "" the one for the item's lead or
// for a helper.
func (s starter) notes(name, dock, agent, prompt string, withAgent bool) error {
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
	dir := s.notesDir(item)
	renames := docket.Renames(map[string]docket.Item{item.Name: item})
	role := ""
	for d := range m.Docks {
		for b := range m.Docks[d].Bays {
			bay := &m.Docks[d].Bays[b]
			if bay.Item == "" || docket.Renamed(bay.Item, renames) != item.Name {
				continue
			}
			if bay.Type == manifest.BayTypeExternal && bay.Path == dir {
				fmt.Fprintf(s.out, "The notes of %s are open in %s/%s.\n", item.Name, m.Docks[d].Name, bay.ID)
				return nil
			}
			if bay.Role == "" {
				role = notesRole
			}
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	opts := engine.BayNewOptions{Dock: dock, Dir: dir, Role: role}
	if withAgent {
		opts.Agent, opts.Prompt = agent, prompt
		if prompt == "" && role != "" {
			opts.Prompt = helperPrompt(item.Name)
		} else if prompt == "" {
			var note string
			if opts.Prompt, note = firstPrompt(item, hasAreaRole()); note != "" {
				fmt.Fprintln(s.out, note)
			}
		}
		return s.launch(item.Name, opts)
	}
	opts.Item, opts.Shell, opts.Background = item.Name, true, true
	bay, err := s.eng.BayNew(opts)
	if bay == nil {
		return err
	}
	if err != nil {
		fmt.Fprintf(s.out, "Warning: %s\n", err)
	}
	ref := dock + "/" + bay.ID
	site := []string{"site", item.Name, "bay", ref}
	if role != "" {
		site = append(site, "--role", role)
	}
	if err := s.docket("", site...); err != nil {
		fmt.Fprintf(s.out, "Warning: the bay was opened, but docket did not record it: %s\n", err)
	}
	fmt.Fprintf(s.out, "Opened the notes of %s in %s.\n", item.Name, ref)
	return nil
}

// tabName is the name of a bay's tab: the bay's own, or for a bay on a folder
// that is not a worktree the folder's.
func tabName(bay *manifest.Bay) string {
	if bay.Type == manifest.BayTypeExternal {
		return cmp.Or(bay.Name, filepath.Base(bay.Path))
	}
	return bay.Name
}
