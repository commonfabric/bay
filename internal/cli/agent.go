package cli

import "github.com/spf13/cobra"

func newAgentCmd() *cobra.Command {
	cmd := newTopNewSurfaceCmd(topNewCmdSpec{
		use:   "agent [type] [name]",
		short: "Open an agent surface or start a headless round",
		long: `Launch an agent in a bay. The agent type is optional — if
omitted, uses the dock's default agent.

  bay agent                    dock's default agent as a split pane
  bay agent claude             specific agent
  bay agent codex my-codex     specific agent with custom name
  bay agent --window           as a new tmux window
  bay agent --bay b1           target a different bay
  bay agent codex --headless --brief review.txt
                               start a numbered read-only review
  bay agent codex --headless --role implement --bay b12 --brief implement.txt
                               start a numbered round that may edit and
                               commit in bay b12`,
		args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 && reservedReviewProgram(args[0]) {
				return reservedReviewProgramError(args[0])
			}
			return cobra.MaximumNArgs(2)(cmd, args)
		},
		buildOpts: agentSurfaceOpts,
	})
	addHeadlessCommands(cmd)
	return cmd
}
