package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/headless"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/spf13/cobra"
)

func addHeadlessCommands(cmd *cobra.Command) {
	var enabled bool
	var brief, role, model string
	cmd.Flags().BoolVar(&enabled, "headless", false, "run a read-only Codex review outside tmux")
	cmd.Flags().StringVar(&brief, "brief", "", "file with the review instructions")
	cmd.Flags().StringVar(&role, "role", "review", "headless agent role")
	cmd.Flags().StringVar(&model, "model", "", "Codex model for this review")
	cmd.MarkFlagFilename("brief")
	cmd.RegisterFlagCompletionFunc("role", cobra.FixedCompletions([]string{"review"}, cobra.ShellCompDirectiveNoFileComp))

	paneRun := cmd.RunE
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if !enabled {
			for _, name := range []string{"brief", "role", "model"} {
				if cmd.Flags().Changed(name) {
					return fmt.Errorf("--%s requires --headless", name)
				}
			}
			return paneRun(cmd, args)
		}
		for _, name := range []string{"pane", "window", "split"} {
			if cmd.Flags().Changed(name) {
				return fmt.Errorf("--%s cannot be used with --headless", name)
			}
		}
		program, name := "codex", ""
		if len(args) > 0 {
			program = args[0]
		}
		if len(args) > 1 {
			name = args[1]
		}
		if err := headless.ValidateReview(program, role); err != nil {
			return err
		}
		if len(args) > 1 {
			if err := engine.ValidateName(name); err != nil {
				return err
			}
		}
		if brief == "" {
			return fmt.Errorf("--headless requires --brief <file>")
		}
		prompt, err := os.ReadFile(brief)
		if err != nil {
			return fmt.Errorf("reading review brief: %w", err)
		}
		_, dock, bay, err := headlessTarget(cmd)
		if err != nil {
			return err
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		record := headless.Record{
			Dock: dock, BayID: bay, Name: name, Program: program, Role: role, Model: model,
			OwnerID: os.Getenv("CLAUDE_CODE_SESSION_ID"),
		}
		name, err = headless.NewStore(bayPaths().ManifestFile).Start(record, prompt, exe)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(cmd.OutOrStdout(), name)
		return err
	}

	cmd.AddCommand(
		newHeadlessVerb("wait", "Wait for a review round and print its result"),
		newHeadlessVerb("show", "Show a headless agent and its round files"),
		newHeadlessVerb("ls", "List headless agents in a bay"),
		newHeadlessVerb("stop", "Stop a headless agent's current round"),
		newHeadlessVerb("end", "End a headless agent and keep its files"),
		newHeadlessVerb("reopen", "Mark an ended headless agent as open"),
	)
}

func headlessTarget(cmd *cobra.Command) (*engine.Engine, string, string, error) {
	eng, err := newEngine()
	if err != nil {
		return nil, "", "", err
	}
	dockFlag, _ := cmd.Flags().GetString("dock")
	bayFlag, _ := cmd.Flags().GetString("bay")
	dock, bay, err := resolveSurfaceBay(eng, bayFlag, dockFlag)
	return eng, dock, bay, err
}

func newHeadlessVerb(verb, short string) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:         verb + " <name>",
		Short:       short,
		Annotations: map[string]string{noMonitorAutostartAnnotation: "true"},
		Args: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(bayPaths().ConfigFile)
			if err == nil {
				if _, exists := cfg.Agents[verb]; exists {
					return headless.ReservedError(verb)
				}
			}
			if verb == "ls" {
				return cobra.MaximumNArgs(1)(cmd, args)
			}
			return cobra.ExactArgs(1)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			eng, dock, bay, err := headlessTarget(cmd)
			if err != nil {
				return err
			}
			store := headless.NewStore(bayPaths().ManifestFile)
			out := cmd.OutOrStdout()
			var name string
			if len(args) > 0 {
				name = args[0]
			}
			switch verb {
			case "ls":
				var records []headless.Record
				if name != "" {
					r, err := findHeadless(eng, store, dock, bay, name)
					if err != nil {
						return err
					}
					records = []headless.Record{*r}
				} else {
					records, err = store.List(dock, bay)
					if err != nil {
						return err
					}
				}
				if asJSON {
					return json.NewEncoder(out).Encode(records)
				}
				for _, r := range records {
					fmt.Fprintf(out, "%s\t%s\t%s\n", r.Name, r.State, r.Latest().State)
				}
				return nil
			case "show":
				r, err := findHeadless(eng, store, dock, bay, name)
				if err != nil {
					return err
				}
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(r)
			case "wait":
				round, err := store.Wait(cmd.Context(), dock, bay, name)
				if err != nil {
					return headlessPaneError(eng, dock, bay, name, err)
				}
				return printRoundResult(out, round)
			case "stop":
				err = store.Stop(cmd.Context(), dock, bay, name)
			case "end":
				err = store.End(dock, bay, name)
			case "reopen":
				err = store.Reopen(dock, bay, name)
			}
			return headlessPaneError(eng, dock, bay, name, err)
		},
	}
	if verb == "ls" {
		cmd.Use = "ls [name]"
		cmd.Flags().BoolVar(&asJSON, "json", false, "print agent records as JSON")
	}
	cmd.Flags().String("dock", "", "dock name (with --bay to disambiguate)")
	cmd.Flags().String("bay", "", "bay ID (defaults to current)")
	return cmd
}

func findHeadless(eng *engine.Engine, store headless.Store, dock, bay, name string) (*headless.Record, error) {
	r, err := store.Show(dock, bay, name)
	return r, headlessPaneError(eng, dock, bay, name, err)
}

func headlessPaneError(eng *engine.Engine, dock, bay, name string, err error) error {
	if errors.Is(err, headless.ErrAgentNotFound) {
		if b, bayErr := eng.BayShow(dock, bay); bayErr == nil {
			if s := b.FindSurface(name); s != nil && (s.Type == manifest.SurfaceTypeAgent || s.Session != nil) {
				return fmt.Errorf("agent %q runs in a pane; this command requires a headless agent", name)
			}
		}
	}
	return err
}

func printRoundResult(out io.Writer, r *headless.Round) error {
	var resultErr error
	file, err := os.Open(r.Result)
	if err == nil {
		result := resultWriter{Writer: out}
		n, err := io.Copy(&result, file)
		file.Close()
		resultErr = err
		if resultErr == nil && n > 0 && result.last != '\n' {
			_, resultErr = io.WriteString(out, "\n")
		}
	} else if r.State == headless.Done || !errors.Is(err, os.ErrNotExist) {
		resultErr = err
	}
	if r.State != headless.Done {
		return errors.Join(resultErr, fmt.Errorf("review round %s (see %s)", r.State, r.Error))
	}
	return resultErr
}

type resultWriter struct {
	io.Writer
	last byte
}

func (w *resultWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	if n > 0 {
		w.last = p[n-1]
	}
	return n, err
}

func newHeadlessRunnerCmd() *cobra.Command {
	return &cobra.Command{
		Use:         "_headless-run <manifest> <number> <round-dir>",
		Hidden:      true,
		Annotations: map[string]string{noMonitorAutostartAnnotation: "true"},
		Args:        cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			number, err := strconv.Atoi(args[1])
			if err != nil {
				return err
			}
			ready := os.NewFile(3, "headless-ready")
			return headless.NewStore(args[0]).Run(number, args[2], ready)
		},
	}
}

func completeAgentProgram(cmd *cobra.Command, args []string, prefix string) ([]string, cobra.ShellCompDirective) {
	if enabled, _ := cmd.Flags().GetBool("headless"); enabled {
		if len(args) == 0 {
			return []string{"codex\tRun a read-only Codex review"}, cobra.ShellCompDirectiveNoFileComp
		}
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	return agentArgCompletions(cmd, args, prefix)
}

func completeHeadlessName(cmd *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
	if len(args) != 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	_, dock, bay, err := headlessTarget(cmd)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	records, err := headless.NewStore(bayPaths().ManifestFile).List(dock, bay)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var names []string
	seen := make(map[string]bool)
	for _, r := range records {
		addCandidate(&names, seen, r.Name, r.State)
	}
	return names, cobra.ShellCompDirectiveNoFileComp
}
