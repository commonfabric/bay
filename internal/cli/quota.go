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

// loginChooser chooses logins from the stored readings, and asks a Claude
// login whose reading is missing or more than an hour old.
func loginChooser() quota.Chooser {
	def := config.ProgramDefaultFolder("claude")
	return quota.Chooser{
		Store: quotaStore(),
		Request: func(ctx context.Context, login string) (quota.Reading, error) {
			return quota.RequestClaude(ctx, login, def)
		},
	}
}

func newQuotaCmd() *cobra.Command {
	var refresh, asJSON bool
	cmd := &cobra.Command{
		Use:   "quota",
		Short: "Show each login's weekly usage, and the login bay would choose",
		Long: `Show the latest weekly usage reading of each Claude login, and the login
bay starts an agent under when no --account is given: of the logins under
90% used, the one whose weekly quota resets soonest; when all are at 90%
or more, the one least used.

Readings come from Claude's status line (see bay quota statusline), and
from a one-message request under a login whose reading is missing or more
than an hour old. --refresh makes those requests now; without it, bay
quota shows the stored readings only.`,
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
			cands := engine.LoginCandidates(eng.Config, "claude")
			choice, ok := ch.Choose(cmd.Context(), cands)
			if asJSON {
				return writeQuotaJSON(cmd.OutOrStdout(), cands, choice, ok)
			}
			writeQuotaText(cmd.OutOrStdout(), cands, choice, ok, time.Now())
			return nil
		},
	}
	cmd.Flags().BoolVar(&refresh, "refresh", false, "ask each login whose reading is missing or more than an hour old")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	cmd.AddCommand(newQuotaStatusLineCmd())
	return cmd
}

func writeQuotaText(w io.Writer, cands []quota.Candidate, ch quota.Choice, ok bool, now time.Time) {
	for _, c := range cands {
		name := c.Account
		if name == "" {
			name = "(default)"
		}
		mark := " "
		if ok && len(cands) > 1 && c.Login == ch.Login {
			mark = "*"
		}
		r, have := ch.Readings[c.Login]
		if !have {
			fmt.Fprintf(w, "%s %-12s %-28s no reading\n", mark, name, c.Login)
			continue
		}
		fmt.Fprintf(w, "%s %-12s %-28s %3.0f%% used  resets %s  read %s ago (%s)\n", mark, name, c.Login,
			r.UsedAt(now), r.NextReset(now).Local().Format("Mon Jan 2 15:04"),
			now.Sub(r.ReadAt).Round(time.Minute), r.Source)
	}
	switch {
	case len(cands) < 2:
		fmt.Fprintln(w, "Fewer than two logins: bay starts agents under the default login.")
	case !ok:
		fmt.Fprintln(w, "No login has a reading: bay starts agents under the default login.")
	}
}

func writeQuotaJSON(w io.Writer, cands []quota.Candidate, ch quota.Choice, ok bool) error {
	type login struct {
		Account string         `json:"account"`
		Login   string         `json:"login"`
		Reading *quota.Reading `json:"reading,omitempty"`
		Chosen  bool           `json:"chosen"`
	}
	out := struct {
		Logins []login `json:"logins"`
	}{Logins: []login{}}
	for _, c := range cands {
		l := login{Account: c.Account, Login: c.Login, Chosen: ok && len(cands) > 1 && c.Login == ch.Login}
		if r, have := ch.Readings[c.Login]; have {
			l.Reading = &r
		}
		out.Logins = append(out.Logins, l)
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
