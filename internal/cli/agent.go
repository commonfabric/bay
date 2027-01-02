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
  bay agent --with-item        an agent that reads the bay's docket item
  bay agent --bay b1           target a different bay
  bay agent claude --account work
                               under the login [accounts.work]
  bay agent codex --headless --brief review.txt
                               start a numbered read-only review
  bay agent codex --headless --role implement --brief implement.txt
                               start an implement round in a private clone
  bay agent claude --headless --brief review.txt
                               start a read-only review with Claude Code`,
		args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 && reservedReviewProgram(args[0]) {
				return reservedReviewProgramError(args[0])
			}
			return cobra.MaximumNArgs(2)(cmd, args)
		},
		buildOpts: agentSurfaceOpts,
		account:   true,
		withItem:  true,
	})
	addHeadlessCommands(cmd)
	return cmd
}
