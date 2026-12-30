package cli

import (
	"fmt"
	"os/exec"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/spf13/cobra"
)

func newSurfaceMoveCmd() *cobra.Command {
	var bayFlag, dockFlag, agentFlag, accountFlag string
	var fresh, force bool

	cmd := &cobra.Command{
		Use:   "move [surface]",
		Short: "Move an agent pane to another login or agent program",
		Long: `Move an agent pane to another login or agent program, keeping the same
bay and worktree.

Bay writes a handoff file containing the docket item reference, git
state, a mechanical extract of the prior conversation (up to 40,000
characters), and the original transcript path, starts the new agent in a
new pane beside the earlier one, confirms it runs, and then closes the
earlier pane when Claude runs in it. If the new agent fails to start, the new pane is removed
and the earlier session stays as it was.

The earlier pane is named <name>-moving until it closes. Bay cannot tell
whether Codex, Antigravity or another program is idle, so it never
closes their pane: close it yourself. Nor does it close the pane of a
Claude that works, or that went on after the handoff. The command then
says that both panes are open, and bay show says why. With --force in
the middle of a Claude's turn, bay's monitor closes the pane when that
turn ends.

Without --agent or --account, bay prefers another login of the same
program with quota below 90%, and falls back to fallback_agents when all
logins of the current program are at 90% or more. Without --force, the
pane must be stopped at a usage limit, or idle on a login at 90% or
more. The work never moves to the login that the pane already runs under.

The handoff has an extract only of the conversation that bay knows ran in
the pane. When bay does not know it, as when it found only the newest
conversation in the folder, or cannot read it, the handoff says so.

  bay sf move agent --agent codex
  bay sf move agent --account claude2 --fresh
  bay sf move agent --bay b12 --dock bay --force`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			eng, err := newEngine()
			if err != nil {
				return err
			}
			var dockName, bayName, surfaceName string
			if len(args) == 1 {
				dockName, bayName, surfaceName, err = resolveSurfaceArg(eng, args[0], bayFlag, dockFlag)
				if err != nil {
					return err
				}
			} else {
				dockName, bayName, err = resolveSurfaceBay(eng, bayFlag, dockFlag)
				if err != nil {
					return err
				}
				surfaceName = "agent"
			}

			res, err := eng.SurfaceMove(engine.SurfaceMoveOptions{
				Dock:    dockName,
				Bay:     bayName,
				Surface: surfaceName,
				Agent:   agentFlag,
				Account: accountFlag,
				Fresh:   fresh,
				Force:   force,
				DataDir: config.DefaultDataDir(),
			})
			if err != nil {
				return err
			}

			if _, err := saveRunning(time.Now()); err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "Warning: the list of what runs in each pane was not saved again: %v\n", err)
			}

			dest := res.ToAgent
			if res.ToAccount != "" {
				dest += " (account " + res.ToAccount + ")"
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Moved %s/%s:%s from %s to %s (handoff: %s)\n",
				dockName, bayName, surfaceName, res.FromAgent, dest, res.HandoffPath)
			open := moveOpenNote(res)
			if open != "" {
				fmt.Fprintln(cmd.OutOrStdout(), "Warning: "+open)
			}
			if res.Item != "" {
				note := fmt.Sprintf("Moved pane %s from %s to %s (handoff %s).", surfaceName, res.FromAgent, dest, res.HandoffPath)
				if open != "" {
					note += " " + open
				}
				_ = exec.Command("docket", "log", res.Item, note).Run()
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&bayFlag, "bay", "", "bay ID (defaults to current)")
	cmd.Flags().StringVar(&dockFlag, "dock", "", "dock name (with --bay to disambiguate)")
	cmd.Flags().StringVar(&agentFlag, "agent", "", "target agent program or profile (default: same program, or fallback_agents)")
	cmd.Flags().StringVar(&accountFlag, "account", "", accountFlagUsage)
	cmd.Flags().BoolVar(&fresh, "fresh", false, "start a fresh session with a handoff extract for same-program Claude moves")
	cmd.Flags().BoolVar(&force, "force", false, "move even when not at a usage limit or 90%+ quota")
	return cmd
}

// moveOpenNote says why the earlier pane of a move is still open and what
// becomes of it. It is empty when bay closed that pane.
func moveOpenNote(res *engine.SurfaceMoveResult) string {
	switch {
	case res.StartErr != nil && res.LeftOpen != "":
		return fmt.Sprintf("It is not known whether %s started in the new pane (%v). Bay does not close the earlier pane, %s: %s. Close the pane you do not want.",
			res.ToAgent, res.StartErr, res.Earlier, res.LeftOpen)
	case res.StartErr != nil:
		return fmt.Sprintf("It is not known whether %s started in the new pane (%v), so the earlier pane is still open, as %s. Bay's monitor closes it once %s runs and the earlier session is idle; otherwise both panes stay open.",
			res.ToAgent, res.StartErr, res.Earlier, res.ToAgent)
	case res.LeftOpen != "":
		return fmt.Sprintf("Both panes are open and both sessions may run: %s. Bay does not close the earlier pane, %s; close the one you do not want.", res.LeftOpen, res.Earlier)
	case res.CloseErr != nil:
		return fmt.Sprintf("Both panes are open and both sessions may run (%v). Bay's monitor closes the earlier pane, %s, once its session is idle.", res.CloseErr, res.Earlier)
	}
	return ""
}
