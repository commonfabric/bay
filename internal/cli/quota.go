package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/quota"
	"github.com/spf13/cobra"
)

// quotaStore is the file of usage readings in bay's data folder.
func quotaStore() quota.Store {
	return quota.DefaultStore(config.DefaultDataDir())
}

// loginChooser chooses logins from the stored readings, and refreshes a
// login whose reading is missing or more than an hour old: Claude via a
// one-message request, Codex from its newest rollout log, and Antigravity
// via `agy usage --json`.
func loginChooser() quota.Chooser {
	claudeDef := config.ProgramDefaultFolder("claude")
	return quota.Chooser{
		Store: quotaStore(),
		Request: func(ctx context.Context, cand quota.Candidate) (quota.Reading, error) {
			switch cand.Program {
			case "", "claude":
				return quota.RequestClaude(ctx, cand.Login, claudeDef)
			case "codex":
				return quota.ReadCodex(cand.Login, time.Now())
			case "antigravity":
				return quota.RequestAntigravity(ctx, cand.Login)
			default:
				return quota.Reading{}, quota.ErrNoReading
			}
		},
	}
}

type programQuotaSummary struct {
	Program    string
	Candidates []quota.Candidate
	Choice     quota.Choice
	HasChoice  bool
}

func newQuotaCmd() *cobra.Command {
	var refresh, asJSON bool
	cmd := &cobra.Command{
		Use:   "quota",
		Short: "Show each login's quota usage, and what bay would choose",
		Long: `Show the latest quota reading of each configured and default login across
Claude, Codex, and Antigravity, and the agent and login bay would start
when no --agent or --account is given.

Within a program, bay chooses the login under 90% used whose quota resets
soonest, or the least used when all are at 90% or more. When every login
of the default agent's program is at 90% or more, bay falls back to the
first agent in fallback_agents with a login under 90% used.

Readings come from Claude's status line (bay quota statusline) or a
one-message request, from Codex's newest session file, and from
agy usage --json. --refresh updates stale or missing readings now;
without it, bay quota shows the stored readings only.

A Codex login that its workspace stops, with no credits left or at its
usage limit, counts as full for a day after Codex wrote so. Then its use is
not known: bay starts an agent there only when no login is known to be
under 90% used.`,
		GroupID: "infra",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			eng, err := newEngine()
			if err != nil {
				return err
			}
			ch := loginChooser()
			if !refresh {
				ch.Request = nil
			}
			var summaries []programQuotaSummary
			for _, program := range config.KnownQuotaPrograms {
				cands := engine.LoginCandidates(eng.Config, program)
				if len(cands) == 0 {
					continue
				}
				choice, ok := ch.Choose(cmd.Context(), cands)
				summaries = append(summaries, programQuotaSummary{
					Program:    program,
					Candidates: cands,
					Choice:     choice,
					HasChoice:  ok,
				})
			}
			now := time.Now()
			dockName, _ := resolveCurrentDock(eng)
			chosenAgent, chosenLogin := pickDefaultForDisplay(eng, dockName, summaries, now)
			if asJSON {
				return writeQuotaJSON(cmd.OutOrStdout(), summaries, chosenAgent, chosenLogin, now)
			}
			writeQuotaText(cmd.OutOrStdout(), summaries, chosenAgent, chosenLogin, now)
			return nil
		},
	}
	cmd.Flags().BoolVar(&refresh, "refresh", false, "refresh each login whose reading is missing or more than an hour old")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	cmd.AddCommand(newQuotaStatusLineCmd())
	cmd.AddCommand(newQuotaPlanCmd())
	return cmd
}

func pickDefaultForDisplay(eng *engine.Engine, dockName string, summaries []programQuotaSummary, now time.Time) (agent, login string) {
	byProgram := map[string]programQuotaSummary{}
	for _, s := range summaries {
		byProgram[s.Program] = s
	}
	primary := eng.DefaultAgent(dockName)
	primaryProgram := eng.Config.AgentProgram(primary)
	ps, havePrimary := byProgram[primaryProgram]
	if !havePrimary || !ps.HasChoice {
		return "", ""
	}
	if ps.Choice.Reading.HasRoom(now) {
		return primary, ps.Choice.Login
	}
	for _, fb := range eng.FallbackAgents(dockName, primary, false) {
		if fs, ok := byProgram[fb.Program]; ok && fs.HasChoice && fs.Choice.Reading.HasRoom(now) {
			return fb.Agent, fs.Choice.Login
		}
	}
	return primary, ps.Choice.Login
}

func writeQuotaText(w io.Writer, summaries []programQuotaSummary, chosenAgent, chosenLogin string, now time.Time) {
	if len(summaries) == 0 {
		fmt.Fprintln(w, "No agent login folders found.")
		return
	}
	for _, s := range summaries {
		for _, c := range s.Candidates {
			name := c.Account
			if name == "" {
				name = "(default)"
			}
			mark := " "
			if chosenLogin != "" && c.Login == chosenLogin {
				mark = "*"
			}
			r, have := s.Choice.Readings[c.Login]
			if !have {
				fmt.Fprintf(w, "%s %-11s %-12s %-34s no reading\n", mark, s.Program, name, c.Login)
				continue
			}
			read := fmt.Sprintf("read %s ago (%s)", now.Sub(r.ReadAt).Round(time.Minute), r.Source)
			if r.Stop != nil {
				state, until := "100% used ", "counts as full until"
				if !r.Known(now) {
					state, until = "not known ", "counted as full until"
				}
				fmt.Fprintf(w, "%s %-11s %-12s %-34s %s %s; %s %s  %s\n", mark, s.Program, name, c.Login, state,
					r.Stop.Reason, until, r.Stop.Until.Local().Format("Mon Jan 2 15:04"), read)
				continue
			}
			reset := "-"
			if rt := r.NextReset(now); !rt.IsZero() {
				reset = rt.Local().Format("Mon Jan 2 15:04")
			}
			fmt.Fprintf(w, "%s %-11s %-12s %-34s %3.0f%% used  resets %-16s  %s\n",
				mark, s.Program, name, c.Login, r.UsedAt(now), reset, read)
		}
	}
	if chosenAgent != "" {
		fmt.Fprintf(w, "Default next start: %s (%s)\n", chosenAgent, chosenLogin)
	}
}

func writeQuotaJSON(w io.Writer, summaries []programQuotaSummary, chosenAgent, chosenLogin string, now time.Time) error {
	type login struct {
		Program string         `json:"program"`
		Account string         `json:"account"`
		Login   string         `json:"login"`
		Reading *quota.Reading `json:"reading,omitempty"`
		Stop    *quota.Stop    `json:"stop,omitempty"`
		Chosen  bool           `json:"chosen"`
	}
	out := struct {
		ChosenAgent string  `json:"chosen_agent,omitempty"`
		Logins      []login `json:"logins"`
	}{
		ChosenAgent: chosenAgent,
		Logins:      []login{},
	}
	for _, s := range summaries {
		for _, c := range s.Candidates {
			l := login{
				Program: s.Program,
				Account: c.Account,
				Login:   c.Login,
				Chosen:  chosenLogin != "" && c.Login == chosenLogin,
			}
			if r, have := s.Choice.Readings[c.Login]; have {
				l.Stop, r.Stop = r.Stop, nil
				if l.Stop == nil || now.Before(l.Stop.Until) {
					l.Reading = &r
				}
			}
			out.Logins = append(out.Logins, l)
		}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

func newQuotaStatusLineCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "statusline",
		Short: "Save the weekly usage from Claude's status line input (Claude runs it)",
		Long: `Read Claude's status line input on standard input, and save the weekly
usage it holds as the reading of the Claude login that runs it. It prints
nothing, so Claude's status line stays empty. Add it to Claude's settings:

  "statusLine": {"type": "command", "command": "bay quota statusline"}`,
		Args: cobra.NoArgs,
		// Every Claude on the machine runs it, on every turn.
		Annotations: map[string]string{noMonitorAutostartAnnotation: "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			data, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), 4<<20))
			if err != nil {
				return nil
			}
			login, err := claudeLogin()
			if err != nil {
				return nil
			}
			r, err := quota.ParseStatusLine(data, login, time.Now())
			if err != nil {
				return nil
			}
			if err := quotaStore().Save(r); err != nil {
				fmt.Fprintf(os.Stderr, "bay quota statusline: %v\n", err)
			}
			return nil
		},
	}
}

// claudeLogin is the login directory of the Claude that runs this
// command, which gives the command its environment.
func claudeLogin() (string, error) {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Abs(dir)
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".claude"), err
}
