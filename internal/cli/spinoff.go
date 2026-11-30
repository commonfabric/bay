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

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/transcript"
	"github.com/spf13/cobra"
)

type spinoffOptions struct {
	Name, Title, Purpose, State, Brief string
	From, Parent                       string
	ParentSet, Top, Wait               bool
	Since                              string
	NoMessages                         bool
	Dock, Agent                        string
}

// spinoff holds what the command reads and runs outside bay's own state.
type spinoff struct {
	eng       *engine.Engine
	out       io.Writer
	stateDir  string // docket's
	dataDir   string // bay's
	home      string
	sessionID string
	// docket runs docket with args, and stdin as its input.
	docket func(stdin string, args ...string) error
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

func newSpinoffCmd() *cobra.Command {
	var o spinoffOptions
	var start, show, brief string
	cmd := &cobra.Command{
		Use:   "spinoff <name>",
		Short: "Move a topic of this conversation to its own docket item and session",
		Long: `Move a topic of this conversation to its own docket item and session.

The new item goes under the current item when that is an area, and beside
it when that is a goal; --under and --top override this. Its Handoff gets
the brief, and the messages from the one where the topic began are saved
in a file, without tool output. The move is logged on the current item.
Then a bay is created, without leaving the current window, and an agent
started in it that begins from the item's record. --wait leaves out the
bay and the agent.

  bay spinoff view-search --title "Search the list" \
      --purpose "..." --state "Where the discussion stopped" \
      --brief brief.md --since "words from the first message"
  bay spinoff --show view-search     what an agent would be given
  bay spinoff --start view-search    create the bay and start the agent`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				o.Name = args[0]
			}
			modes := 0
			for _, s := range []string{o.Name, start, show} {
				if s != "" {
					modes++
				}
			}
			if modes != 1 {
				return fmt.Errorf("give one of a name, --start or --show")
			}
			eng, err := newEngine()
			if err != nil {
				return err
			}
			stateDir, err := docket.StateDir()
			if err != nil {
				return err
			}
			home, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			s := spinoff{
				eng: eng, out: cmd.OutOrStdout(), stateDir: stateDir,
				dataDir: config.DefaultDataDir(), home: home,
				sessionID: os.Getenv("CLAUDE_CODE_SESSION_ID"), docket: runDocketInput,
			}
			if show != "" {
				return s.show(show)
			}
			if o.Dock == "" && !o.Wait {
				if o.Dock, err = resolveCurrentDock(eng); err != nil {
					return fmt.Errorf("%w; name the dock with --dock", err)
				}
			}
			if o.Agent == "default" {
				o.Agent = ""
			}
			if start != "" {
				return s.start(start, o.Dock, o.Agent)
			}
			o.ParentSet = cmd.Flags().Changed("under")
			if brief == "-" {
				data, err := io.ReadAll(cmd.InOrStdin())
				if err != nil {
					return err
				}
				o.Brief = string(data)
			} else if brief != "" {
				data, err := os.ReadFile(brief)
				if err != nil {
					return err
				}
				o.Brief = string(data)
			}
			if o.From == "" {
				dock, bayID, err := resolveTarget(eng, "self")
				if err != nil {
					return fmt.Errorf("%w; name the item this comes from with --from", err)
				}
				if o.From, _, err = eng.BayItem(dock, bayID); err != nil {
					return err
				}
				if o.From == "" {
					return fmt.Errorf("this bay has no docket item; name the item this comes from with --from")
				}
			}
			return s.create(o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.Title, "title", "", "the new item's title")
	f.StringVar(&o.Purpose, "purpose", "", "why the new item exists and what done means")
	f.StringVar(&o.State, "state", "", "where the discussion stopped, in a few lines")
	f.StringVar(&brief, "brief", "", "file with the brief of the conversation (- reads standard input)")
	f.StringVar(&o.Since, "since", "", "words found only in the message where the topic began")
	f.BoolVar(&o.NoMessages, "no-messages", false, "do not save the conversation's messages")
	f.StringVar(&o.From, "from", "", "item this comes from (default: the current bay's)")
	f.StringVar(&o.Parent, "under", "", "item to put the new one under")
	f.BoolVar(&o.Top, "top", false, "put the new item at the top of the tree")
	f.BoolVar(&o.Wait, "wait", false, "save the item without a bay or an agent")
	f.StringVar(&o.Dock, "dock", "", "dock for the bay (defaults to the current one)")
	f.StringVar(&o.Agent, "agent", "", "agent to start (default: the dock's); claude or codex, or a profile of one")
	f.StringVar(&start, "start", "", "start an item that has no bay")
	f.StringVar(&show, "show", "", "print what an agent started on the item would be given")
	cmd.MarkFlagsMutuallyExclusive("under", "top")
	cmd.MarkFlagsMutuallyExclusive("since", "no-messages")
	return cmd
}

// spinoffPrompt is the first instruction of the agent started on an item.
func spinoffPrompt(item string) string {
	return fmt.Sprintf("Take over the docket item %s. Run `docket show %s` and start from its record: "+
		"State says where the work stands, and Handoff holds what led here. "+
		"Begin by saying in a few lines where it stands and what you would ask first. "+
		"Unless the record says the work is approved, this is a design discussion: do not build anything yet.", item, item)
}

func (s spinoff) item(name string) (docket.Item, error) {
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

// show prints the item's Handoff and the first instruction, and changes
// nothing.
func (s spinoff) show(name string) error {
	item, err := s.item(name)
	if err != nil {
		return err
	}
	record, err := os.ReadFile(filepath.Join(s.stateDir, "items", item.Name, "record.md"))
	if err != nil {
		return err
	}
	fmt.Fprintf(s.out, "An agent started with `bay spinoff --start %s` is given this instruction:\n\n%s\n\nThe record it reads:\n\n%s\n",
		item.Name, spinoffPrompt(item.Name), strings.TrimSpace(string(record)))
	return nil
}

// start creates the item's bay and starts an agent in it.
func (s spinoff) start(name, dock, agent string) error {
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
	for _, d := range m.Docks {
		for _, b := range d.Bays {
			if b.Item == item.Name && b.Role == "" {
				return fmt.Errorf("item %s already has a bay, %s/%s; open an agent there", item.Name, d.Name, b.ID)
			}
		}
	}
	bay, err := s.eng.BayNew(engine.BayNewOptions{
		Dock: dock, Item: item.Name, Agent: agent, RequireAgent: true,
		Prompt: spinoffPrompt(item.Name), Background: true,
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

// create makes the item and its record, logs the move on the item it comes
// from, and starts the agent unless the spin-off waits.
func (s spinoff) create(o spinoffOptions) error {
	if err := engine.ValidateItemName(o.Name); err != nil {
		return err
	}
	for _, f := range []struct{ flag, value string }{
		{"title", o.Title}, {"purpose", o.Purpose}, {"state", o.State}, {"brief", o.Brief},
	} {
		if strings.TrimSpace(f.value) == "" {
			return fmt.Errorf("--%s is required", f.flag)
		}
	}
	if (o.Since == "") == !o.NoMessages {
		return fmt.Errorf("give --since, or --no-messages")
	}
	from, err := s.item(o.From)
	if err != nil {
		return err
	}
	if _, err := s.item(o.Name); err == nil {
		return fmt.Errorf("docket already has an item %q", o.Name)
	}
	parent, err := s.parent(from, o)
	if err != nil {
		return err
	}
	if !o.Wait {
		if err := s.eng.CanStartAgent(o.Dock, o.Agent); err != nil {
			return err
		}
	}
	var messages string
	if !o.NoMessages {
		if messages, err = s.messages(o); err != nil {
			return err
		}
	}

	args := []string{"new", o.Name, "--title", o.Title}
	if parent != "" {
		args = append(args, "--parent", parent)
	}
	if err := s.docket("", args...); err != nil {
		return err
	}
	if err := s.fill(o, from, messages); err != nil {
		if undo := s.docket("", "close", o.Name, "dropped", "The spin-off failed while its record was written"); undo != nil {
			err = errors.Join(err, undo)
		}
		return fmt.Errorf("item %s was made and dropped, because its record could not be written: %w", o.Name, err)
	}
	moved := fmt.Sprintf("The topic %q moved to item %s.", o.Title, o.Name)
	if err := s.docket("", "log", from.Name, moved); err != nil {
		fmt.Fprintf(s.out, "Warning: the move was not logged on %s: %s\n", from.Name, err)
	}
	place := "at the top of the tree"
	if parent != "" {
		place = "under " + parent
	}
	fmt.Fprintf(s.out, "Created item %s, %s.\n", o.Name, place)
	if from.Kind == "goal" && parent == from.Name {
		fmt.Fprintf(s.out, "%s is a goal with a topic spun off under it. It may really be an area; ask.\n", from.Name)
	}
	if o.Wait {
		fmt.Fprintf(s.out, "It waits. To see what an agent would be given: bay spinoff --show %s. To start one: bay spinoff --start %s.\n", o.Name, o.Name)
	} else if err := s.start(o.Name, o.Dock, o.Agent); err != nil {
		return fmt.Errorf("item %s is complete, but no agent was started: %w; try `bay spinoff --start %s`", o.Name, err, o.Name)
	}
	fmt.Fprintf(s.out, "In this session: say what moved, that item %s has it, and what is still open here. "+
		"Do not take the topic up again; pass on what is said about it here to that item's session (find it with `bay who <bay>`).\n", o.Name)
	return nil
}

// parent returns the name of the item the new one goes under, or "" for
// the top of the tree.
func (s spinoff) parent(from docket.Item, o spinoffOptions) (string, error) {
	switch {
	case o.Top:
		return "", nil
	case o.ParentSet:
		p, err := s.item(o.Parent)
		return p.Name, err
	case from.Kind == "area":
		return from.Name, nil
	case from.Parent != nil && *from.Parent != docket.RootItem:
		return *from.Parent, nil
	}
	return "", nil
}

// messages returns the conversation's messages from the one --since names,
// as the text of a file.
func (s spinoff) messages(o spinoffOptions) (string, error) {
	if s.sessionID == "" {
		return "", fmt.Errorf("the messages can be saved only from a Claude session; use --no-messages")
	}
	path, err := transcript.FindClaudeSession(s.home, s.sessionID)
	if err != nil {
		return "", err
	}
	all, err := transcript.ClaudeMessages(path)
	if err != nil {
		return "", err
	}
	msgs, err := transcript.Since(all, o.Since)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Messages of Claude session %s, from the one where the topic %q began.\nTool calls and their output are left out. Messages about other topics may be among them.\n", s.sessionID, o.Name)
	for _, m := range msgs {
		fmt.Fprintf(&b, "\n===== %s, %s =====\n\n%s\n", m.From, m.Timestamp.Local().Format("2006-01-02 15:04"), m.Text)
	}
	return b.String(), nil
}

// fill writes the new item's record and messages file.
func (s spinoff) fill(o spinoffOptions, from docket.Item, messages string) error {
	handoff := strings.TrimSpace(o.Brief) + "\n\nSpun off from item " + from.Name + "."
	if s.sessionID != "" {
		handoff += " The conversation was in Claude session " + s.sessionID + "."
	}
	if messages != "" {
		path := filepath.Join(s.dataDir, "spinoffs", o.Name+".md")
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(messages), 0o600); err != nil {
			return err
		}
		handoff += "\n\nIts exact messages: " + path
	}
	handoff += fmt.Sprintf("\n\nReporting: when a decision here affects %s, and when this item closes, send one line to %s's session "+
		"(find it with `bay who`) and log it there with `docket log %s`. Longer conversations with that session are fine.",
		from.Name, from.Name, from.Name)
	state := fmt.Sprintf("%s: Spun off from %s. %s\n\nIf no agent is working on this item: `bay spinoff --show %s` prints what one would be given, and `bay spinoff --start %s` starts one.",
		time.Now().Format("2006-01-02"), from.Name, strings.TrimSpace(o.State), o.Name, o.Name)
	for _, w := range []struct{ section, text string }{
		{"purpose", o.Purpose}, {"state", state}, {"handoff", handoff},
	} {
		if err := s.docket(w.text, "write", o.Name, w.section); err != nil {
			return err
		}
	}
	return s.docket("", "log", o.Name, "Spun off from "+from.Name+" with `bay spinoff`.")
}
