package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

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
		eng, dock, bay, err := headlessTarget(cmd)
		if err != nil {
			return err
		}
		if eng.Config.Agents[program].Disabled {
			return fmt.Errorf("agent %q is disabled", program)
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		record := headless.Record{
			Dock: dock, BayID: bay.ID, Worktree: headless.WorktreePath(bay.Path), Name: name, Program: program, Role: role, Model: model,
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

func headlessTarget(cmd *cobra.Command) (*engine.Engine, string, *manifest.Bay, error) {
	eng, err := newEngine()
	if err != nil {
		return nil, "", nil, err
	}
	dockFlag, _ := cmd.Flags().GetString("dock")
	bayFlag, _ := cmd.Flags().GetString("bay")
	dock, bayID, err := resolveSurfaceBay(eng, bayFlag, dockFlag)
	if err != nil {
		return nil, "", nil, err
	}
	m, err := eng.LoadManifest()
	if err != nil {
		return nil, "", nil, err
	}
	bay, _, err := m.ResolveBay(dock + ":" + bayID)
	return eng, dock, bay, err
}

func newHeadlessVerb(verb, short string) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:         verb + " <name>",
		Short:       short,
		Annotations: map[string]string{noMonitorAutostartAnnotation: "true"},
		Args: func(cmd *cobra.Command, args []string) error {
			if err := headlessVerbCollision(verb); err != nil {
				return err
			}
			if verb == "ls" {
				return cobra.MaximumNArgs(1)(cmd, args)
			}
			return cobra.ExactArgs(1)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			store := headless.NewStore(bayPaths().ManifestFile)
			_, dock, bay, err := headlessTarget(cmd)
			if verb == "wait" || verb == "show" || verb == "ls" {
				path, _ := cmd.Flags().GetString("worktree")
				if path != "" || err != nil {
					bay, err = savedHeadlessBay(cmd, store, path, err)
				}
			}
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			var name string
			if len(args) > 0 {
				name = args[0]
			}
			if (verb == "wait" || verb == "stop") && bay.FindSurface(name) != nil {
				return fmt.Errorf("agent %q runs in a pane; this command requires a headless agent", name)
			}
			switch verb {
			case "ls":
				var records []headless.Record
				if name != "" {
					r, err := store.Show(bay.Path, bay.ID, name)
					if err != nil {
						return err
					}
					records = []headless.Record{*r}
				} else {
					records, err = store.List(bay.Path, bay.ID)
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
				r, err := store.Show(bay.Path, bay.ID, name)
				if err != nil {
					return err
				}
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(r)
			case "wait":
				round, err := store.Wait(cmd.Context(), bay.Path, bay.ID, name)
				if err != nil {
					return err
				}
				return printRoundResult(out, round)
			case "stop":
				pids, stopErr := store.Stop(cmd.Context(), bay.Path, bay.ID, name)
				if len(pids) > 0 {
					fmt.Fprintf(out, "Ended processes %v\n", pids)
				} else if stopErr == nil {
					fmt.Fprintln(out, "No process exits to report.")
				}
				return stopErr
			case "end":
				err = store.End(bay.Path, bay.ID, name)
			case "reopen":
				err = store.Reopen(dock, bay.ID, name)
			}
			return err
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		if collision := headlessVerbCollision(verb); collision != nil {
			return collision
		}
		return err
	})
	if verb == "ls" {
		cmd.Use = "ls [name]"
		cmd.Flags().BoolVar(&asJSON, "json", false, "print agent records as JSON")
	}
	cmd.Flags().String("dock", "", "dock name (with --bay to disambiguate)")
	cmd.Flags().String("bay", "", "bay ID (defaults to current)")
	if verb == "wait" || verb == "show" || verb == "ls" {
		cmd.Flags().String("worktree", "", "find a review by its saved worktree path")
	}
	return cmd
}

func headlessVerbCollision(verb string) error {
	if cfg, err := config.Load(bayPaths().ConfigFile); err == nil {
		if _, exists := cfg.Agents[verb]; exists {
			return headless.ReservedError(verb)
		}
	}
	return nil
}

func savedHeadlessBay(cmd *cobra.Command, store headless.Store, path string, liveErr error) (*manifest.Bay, error) {
	dock, _ := cmd.Flags().GetString("dock")
	id, _ := cmd.Flags().GetString("bay")
	if path == "" {
		if dock == "" || id == "" {
			return nil, liveErr
		}
		if archive, err := manifest.LoadArchive(bayPaths().ArchiveFile); err == nil {
			if archived, _, err := archive.ResolveBay(dock + ":" + id); err == nil && archived.Path != "" {
				path = archived.Path
			}
		}
	} else {
		var err error
		path, err = filepath.Abs(config.ExpandPath(path))
		if err != nil {
			return nil, err
		}
	}
	worktree, id, err := store.SavedBay(dock, id, path)
	if err != nil {
		return nil, err
	}
	if state, err := manifest.Load(bayPaths().ManifestFile); err == nil {
		for _, d := range state.Docks {
			if live := d.FindBayByID(id); live != nil && headless.WorktreePath(live.Path) == worktree {
				return live, nil
			}
		}
	}
	return &manifest.Bay{ID: id, Path: worktree}, nil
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
		if r.Failure != "" {
			return errors.Join(resultErr, fmt.Errorf("review round %s (%s). See %s", r.State, r.Failure, r.Error))
		}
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
		Use:         "_headless-run <manifest>",
		Hidden:      true,
		Annotations: map[string]string{noMonitorAutostartAnnotation: "true"},
		Args:        cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ready := os.NewFile(3, "headless-ready")
			permission := os.NewFile(4, "headless-permission")
			return headless.NewStore(args[0]).Run(ready, permission)
		},
	}
}

func newHeadlessExecCmd() *cobra.Command {
	return &cobra.Command{
		Use:                "_headless-exec <program> [args...]",
		Hidden:             true,
		DisableFlagParsing: true,
		Annotations:        map[string]string{noMonitorAutostartAnnotation: "true"},
		Args:               cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return headless.ExecProgram(os.NewFile(3, "headless-program-permission"), os.NewFile(4, "headless-program-ready"), args)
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
	_, _, bay, err := headlessTarget(cmd)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	records, err := headless.NewStore(bayPaths().ManifestFile).List(bay.Path, bay.ID)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var names []string
	seen := make(map[string]bool)
	for _, r := range records {
		if r.State == headless.Open {
			addCandidate(&names, seen, r.Name, r.State)
		}
	}
	for _, r := range records {
		addCandidate(&names, seen, r.Name, r.State)
	}
	return names, cobra.ShellCompDirectiveNoFileComp
}
