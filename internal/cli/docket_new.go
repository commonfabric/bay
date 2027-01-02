package cli

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/docketwrite"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/spf13/cobra"
)

type docketNewOptions struct {
	Text, Name           string
	Under                string
	UnderSet             bool
	Start, Idea, Ongoing bool
	Notes                bool // with Start, the agent works in the item's notes folder
	Repo, Agent, Account string
}

func newDocketNewCmd() *cobra.Command {
	var o docketNewOptions
	cmd := &cobra.Command{
		Use:   "new \"<what the work is>\"",
		Short: "Create a docket item from one line, and with --start an agent on it",
		Long: `Create a docket item from one line that says what the work is.

The line becomes the item's title and its Purpose, and the item's name is
made from its first words. A text of several lines gives its first line as
the title. The item is front work with no session, unless a flag says
otherwise. The command prints the item's name.

The item goes under the nearest area at or above the item this bay works
on. When there is none, it goes under the area inbox, and a new area goes
to the top of the tree. --under names another place. The command says on
standard error where the item went.

With --start, a bay is made for the item, without leaving the current
window, and an agent in it starts with the text as its first instruction.
With an empty text, the item is named untitled-1, or the next such name,
and the agent gets no instruction.
The worktree is made in the area's usual repository, or else the one that
the area's other bays use, or else the current one. --repo names another.
When none is known, and with --notes, there is no worktree and the agent
works in the item's notes folder.
A repository's name is its dock's name. The agent is the area's usual one,
or else the repository's. An area gets both with docket set <area> --repo
<name> --agent <name>.

  bay docket new "Search the item list"
  bay docket new "Search the item list" --start
  bay docket new "Search the item list" --start --repo labs --agent codex
  bay docket new "Plan the next release" --start --notes
  bay docket new "Search by date too" --idea --under view-search
  bay docket new "Everything about search" --ongoing --name search`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.Text = args[0]
			o.UnderSet = cmd.Flags().Changed("under")
			for _, name := range []string{"repo", "notes", "agent", "account"} {
				if cmd.Flags().Changed(name) && !o.Start {
					return fmt.Errorf("--%s is for the session, and needs --start", name)
				}
			}
			s, err := newStarter(cmd.OutOrStdout())
			if err != nil {
				return err
			}
			s.account = o.Account
			return s.create(o, cmd.ErrOrStderr())
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.Name, "name", "", "the item's name (default: made from the text)")
	f.StringVar(&o.Under, "under", "", "item to put the new one under; an empty value is the top of the tree")
	f.BoolVar(&o.Start, "start", false, "make a bay for the item and start an agent in it")
	f.BoolVar(&o.Idea, "idea", false, "an idea, which is reviewed on its area's page")
	f.BoolVar(&o.Ongoing, "ongoing", false, "an area: an item that holds others and is never finished")
	f.StringVar(&o.Repo, "repo", "", "with --start: repository for the worktree (default: its area's, or the current one)")
	f.BoolVar(&o.Notes, "notes", false, "with --start: the agent works in the item's notes folder, with no repository")
	f.StringVar(&o.Agent, "agent", "", "with --start: agent to start (default: its area's, or the repository's)")
	f.StringVar(&o.Account, "account", "", "with --start: "+accountFlagUsage)
	// docket gives this flag when it runs the command. A bay that does not
	// know the flag has no such command.
	f.Bool("from-docket", false, "")
	_ = f.MarkHidden("from-docket")
	cmd.MarkFlagsMutuallyExclusive("start", "idea")
	cmd.MarkFlagsMutuallyExclusive("ongoing", "idea")
	cmd.MarkFlagsMutuallyExclusive("notes", "repo")
	return cmd
}

// create makes the item, and with o.Start a bay with an agent. What can be
// checked is checked before the item is made.
func (s starter) create(o docketNewOptions, warn io.Writer) error {
	o.Text = strings.TrimSpace(o.Text)
	if o.Text == "" && (!o.Start || o.Ongoing) {
		return fmt.Errorf("say what the work is")
	}
	if strings.ContainsRune(o.Text, 0) {
		return fmt.Errorf("the text holds a zero byte")
	}
	items, err := docket.LoadItems(s.stateDir)
	if err != nil {
		return err
	}
	bay, own := s.callersBay()
	parent := o.Under
	if !o.UnderSet {
		parent = openAreaOf(items, own)
		if parent == "" && !o.Ongoing {
			parent = docketwrite.Inbox
		}
	}
	if parent != "" && (o.UnderSet || items[parent].Name != "") {
		above, err := docketwrite.FindParent(items, parent)
		if err != nil {
			return err
		}
		parent = above.Name
	}
	if o.Start {
		if o.Repo == "" {
			o.Repo, err = s.repoUnder(items, parent)
			if named, _ := docket.UsualRepo(items, parent); err != nil && named != "" && !o.Notes {
				return fmt.Errorf("%w; name the repository with --repo", err)
			}
			if err != nil {
				if !o.Notes {
					fmt.Fprintln(warn, "no repository is known for this place, so the agent works in the item's notes folder")
				}
				o.Notes = true
				if o.Repo, err = s.firstDock(); err != nil {
					return err
				}
			}
		}
		agent, err := s.agentFor(parent, o.Agent)
		if err != nil {
			return err
		}
		if err := s.eng.CanStartAgent(o.Repo, agent, s.account); err != nil {
			return err
		}
	}
	made, err := docketwrite.Create(s.stateDir, docketwrite.NewItem{
		Text: o.Text, Untitled: o.Text == "", Name: o.Name, Parent: parent, Area: o.Ongoing, Idea: o.Idea, Bay: bay,
	})
	if err != nil {
		return err
	}
	fmt.Fprintln(s.out, made.Name)
	if made.Parent == "" {
		fmt.Fprintln(warn, "at the top of the tree")
	} else {
		fmt.Fprintf(warn, "under %s\n", made.Parent)
	}
	if made.Front > 0 {
		fmt.Fprintf(warn, "%s has %d open front items, over its limit of %d. Consider pausing one "+
			"(docket set <item> --level paused), making one an idea, or dropping one. Changed longest ago: %s\n",
			made.Parent, made.Front, docket.FrontLimit, strings.Join(made.Oldest, ", "))
	}
	if !o.Start {
		return nil
	}
	prompt := ""
	if o.Text != "" {
		prompt = newItemPrompt(made.Name, o.Text, o.Ongoing && hasAreaRole())
	}
	switch {
	case o.Notes:
		err = s.launchInNotes(made.Name, o.Repo, o.Agent, prompt)
	case prompt == "":
		err = s.launch(made.Name, engine.BayNewOptions{Dock: o.Repo, Agent: o.Agent})
	default:
		err = s.startWith(made.Name, o.Repo, o.Agent, "", prompt)
	}
	if err != nil {
		return fmt.Errorf("item %s"+itemWasMade+" no agent was started: %w; try %s", made.Name, err, startAgain(made.Name, o))
	}
	return nil
}

// itemWasMade is in the error of create when the item was made.
const itemWasMade = " was made, but"

// startAgain is the command that starts the agent that create could not.
func startAgain(item string, o docketNewOptions) string {
	command := "bay start " + item
	if o.Notes {
		command = "bay notes " + item + " --with-agent"
		o.Account = "" // bay notes has no such flag
	}
	for _, f := range [][2]string{{"dock", o.Repo}, {"agent", o.Agent}, {"account", o.Account}} {
		if f[1] != "" {
			command += " --" + f[0] + " " + shellQuote(f[1])
		}
	}
	return command
}

// callersBay returns the bay the command runs in, as dock/bay, and the item
// it works on. Both are "" outside a bay. A program that tmux runs for a key
// has no pane, and the bay found for it is not where its caller works.
func (s starter) callersBay() (ref, item string) {
	if os.Getenv("TMUX") != "" && os.Getenv("TMUX_PANE") == "" {
		return "", ""
	}
	at, err := s.eng.CurrentContext()
	if err != nil || at.Dock == "" || at.BayID == "" {
		return "", ""
	}
	item, _, _ = s.eng.BayItem(at.Dock, at.BayID)
	return at.Dock + "/" + at.BayID, item
}

// openAreaOf returns the nearest open area at or above the item with the
// given name or old name, or "" when there is none.
func openAreaOf(items map[string]docket.Item, name string) string {
	item := items[docket.Renamed(name, docket.Renames(items))]
	for area := item.Name; area != ""; area = docket.NearestArea(items, area) {
		if it := items[area]; it.Kind == "area" && it.Status == "open" {
			return area
		}
	}
	return ""
}

// repoUnder returns the repository for the worktree of a new item beneath
// parent: the usual one there, as docket.AreaDock gives it, or else the
// current one.
func (s starter) repoUnder(items map[string]docket.Item, parent string) (string, error) {
	m, err := s.eng.LoadManifest()
	if err != nil {
		return "", err
	}
	docket.ApplyBayLinks(items, docket.BayLinksFromManifest(m))
	if err := checkUsualRepo(items, parent, docket.StartFactsFrom(m, nil).Docks, "give --repo <dock> for this session"); err != nil {
		return "", err
	}
	if repo := docket.AreaDock(items, parent); repo != "" {
		return repo, nil
	}
	return resolveCurrentDock(s.eng)
}

// firstDock returns the first of bay's docks with a checkout. Its tmux session
// holds the notes bay of an item that belongs to no repository.
func (s starter) firstDock() (string, error) {
	m, err := s.eng.LoadManifest()
	if err != nil {
		return "", err
	}
	docks := docket.StartFactsFrom(m, nil).Docks
	if len(docks) == 0 {
		return "", fmt.Errorf("bay has no repository; make one known with bay dock new")
	}
	return docks[0], nil
}

// newItemPrompt is the first instruction of the agent started on an item
// just made from text. An area's session is given the area's role as well.
func newItemPrompt(item, text string, area bool) string {
	work := "Its first instruction, which is also its Purpose:\n\n" + text
	prompt := fmt.Sprintf("You are the first session of the new docket item %s, and you keep its record. ", item)
	if area {
		prompt = areaPrompt(item, "", "") + " The area is new. "
	} else {
		prompt += followStep(item) +
			"When the work is clear, correct the item's title and Purpose if they do not say it well. " +
			"Make ordinary decisions yourself and record the questionable ones with `docket decided`. " +
			"Ask Mike only for a design decision, a trial, or a problem that blocks the work. "
	}
	if whole := prompt + work; checkOpening(whole) == nil {
		return whole
	}
	return prompt + fmt.Sprintf("Its first instruction is its Purpose, which `docket show %s` prints.", item)
}
