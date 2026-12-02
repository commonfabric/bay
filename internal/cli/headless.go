package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/headless"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/spf13/cobra"
)

func addHeadlessCommands(cmd *cobra.Command) {
	var enabled bool
	var brief, role, model string
	cmd.Flags().BoolVar(&enabled, "headless", false, "run a Codex round outside tmux")
	cmd.Flags().StringVar(&brief, "brief", "", "brief file, or - for stdin")
	cmd.Flags().StringVar(&role, "role", headless.Review, "headless round role (review or implement)")
	cmd.Flags().StringVar(&model, "model", "", "Codex model for this round")
	cmd.MarkFlagFilename("brief")
	cmd.RegisterFlagCompletionFunc("role", cobra.FixedCompletions([]string{headless.Review, headless.Implement}, cobra.ShellCompDirectiveNoFileComp))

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
		program := "codex"
		if len(args) > 0 {
			program = args[0]
		}
		if err := headless.ValidateRound(program, role); err != nil {
			return err
		}
		if len(args) > 1 {
			if role == headless.Implement {
				return fmt.Errorf("implement rounds take numbers. Omit the name argument")
			}
			return fmt.Errorf("reviews take numbers in this version. Omit the name argument")
		}
		if bayFlag, _ := cmd.Flags().GetString("bay"); role == headless.Implement && bayFlag == "" {
			return fmt.Errorf("--role implement requires --bay")
		}
		var prompt []byte
		var err error
		switch brief {
		case "":
			return fmt.Errorf("--headless requires --brief <file|->")
		case "-":
			prompt, err = io.ReadAll(cmd.InOrStdin())
		default:
			prompt, err = os.ReadFile(brief)
		}
		if err != nil {
			return fmt.Errorf("reading %s brief: %w", role, err)
		}
		eng, dock, bay, err := headlessTarget(cmd)
		if err != nil {
			return err
		}
		if eng.Config.Agents[program].Disabled {
			return fmt.Errorf("agent %q is disabled", program)
		}
		store := reviewStore()
		worktree := config.ExpandPath(bay.Path)
		if role == headless.Implement {
			if err := checkImplementTarget(eng, dock, bay, worktree); err != nil {
				return err
			}
			if err := store.CheckWriter(worktree); err != nil {
				return err
			}
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		record := headless.Record{
			Dock: dock, BayID: bay.ID, Worktree: worktree, Program: program, Role: role, Model: model,
			OwnerID: os.Getenv("CLAUDE_CODE_SESSION_ID"),
		}
		id, err := store.Start(record, prompt, exe)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(cmd.OutOrStdout(), id)
		return err
	}

	cmd.AddCommand(newReviewWaitCmd(), newReviewShowCmd(), newReviewListCmd(), newReviewStopCmd())
}

// checkImplementTarget refuses an implement round in a folder that is not
// a linked git worktree, and in the caller's own worktree: the one its
// bay is in, or the one its working folder is in, however either is
// registered or reached.
func checkImplementTarget(eng *engine.Engine, dock string, bay *manifest.Bay, worktree string) error {
	if _, err := headless.ImplementRoots(worktree); err != nil {
		return err
	}
	target, err := headless.OwnGitDir(worktree)
	if err != nil {
		return err
	}
	refuse := fmt.Errorf("cannot run an implement round in the caller's own worktree (%s:%s)", dock, bay.ID)
	callerDock, callerBay, selfErr := eng.ResolveSelf()
	if selfErr != nil && !errors.Is(selfErr, engine.ErrNotInBay) {
		return selfErr
	}
	if callerDock == dock && callerBay == bay.ID {
		return refuse
	}
	var callerFolders []string
	if wd, err := os.Getwd(); err == nil {
		callerFolders = append(callerFolders, wd)
	}
	if selfErr == nil {
		if m, err := eng.LoadManifest(); err == nil {
			if d := m.FindDock(callerDock); d != nil {
				if b := d.FindBayByID(callerBay); b != nil && b.Path != "" {
					callerFolders = append(callerFolders, config.ExpandPath(b.Path))
				}
			}
		}
	}
	for _, folder := range callerFolders {
		if own, err := headless.OwnGitDir(folder); err == nil && sameFolder(own, target) {
			return refuse
		}
	}
	return nil
}

func sameFolder(a, b string) bool {
	ai, err := os.Stat(a)
	if err != nil {
		return false
	}
	bi, err := os.Stat(b)
	return err == nil && os.SameFile(ai, bi)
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

func printRoundResult(out io.Writer, r headless.Record, printResult bool) error {
	var resultErr error
	if printResult {
		resultErr = printResultFile(out, r)
	} else if _, err := os.Stat(r.ResultPath); err == nil {
		_, resultErr = fmt.Fprintln(out, r.ResultPath)
	} else if r.State == headless.Done || !errors.Is(err, os.ErrNotExist) {
		resultErr = err
	}
	if r.State != headless.Done {
		if r.Error != "" {
			return errors.Join(resultErr, fmt.Errorf("%s round %s (%s). See %s", r.RoundRole(), r.State, r.Error, r.StderrPath))
		}
		return errors.Join(resultErr, fmt.Errorf("%s round %s (see %s)", r.RoundRole(), r.State, r.StderrPath))
	}
	return resultErr
}

func printResultFile(out io.Writer, r headless.Record) error {
	file, err := os.Open(r.ResultPath)
	if err == nil {
		result := resultWriter{Writer: out}
		n, err := io.Copy(&result, file)
		file.Close()
		if err == nil && n > 0 && result.last != '\n' {
			_, err = io.WriteString(out, "\n")
		}
		return err
	}
	if errors.Is(err, os.ErrNotExist) && r.State != headless.Done {
		return nil
	}
	return err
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
		Use:         "_headless-run <dir>",
		Hidden:      true,
		Annotations: map[string]string{noMonitorAutostartAnnotation: "true"},
		Args:        cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return headless.Run(args[0])
		},
	}
}

func reviewStore() headless.Store { return headless.NewStore(bayPaths().ManifestFile) }

func reservedReviewProgram(name string) bool {
	switch name {
	case "wait", "show", "ls", "stop":
		return true
	}
	return false
}

func reservedReviewProgramError(name string) error {
	return fmt.Errorf("agent or profile %q uses a reserved name. Rename it in your bay config", name)
}

func newReviewCommand(use, short string, args cobra.PositionalArgs, run func(*cobra.Command, []string) error) *cobra.Command {
	verb, _, _ := strings.Cut(use, " ")
	collision := func() error {
		cfg, err := config.Load(bayPaths().ConfigFile)
		if err == nil {
			if _, exists := cfg.Agents[verb]; exists {
				return reservedReviewProgramError(verb)
			}
		}
		return nil
	}
	cmd := &cobra.Command{
		Use:         use,
		Short:       short,
		Annotations: map[string]string{noMonitorAutostartAnnotation: "true"},
		Args: func(cmd *cobra.Command, values []string) error {
			if err := collision(); err != nil {
				return err
			}
			return args(cmd, values)
		},
		RunE: run,
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		if collisionErr := collision(); collisionErr != nil {
			return collisionErr
		}
		return err
	})
	return cmd
}

func newReviewWaitCmd() *cobra.Command {
	var timeout time.Duration
	var printResult bool
	cmd := newReviewCommand("wait <number>", "Wait for a headless round to finish", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		if cmd.Flags().Changed("timeout") {
			if timeout < 0 {
				return fmt.Errorf("--timeout must be non-negative")
			}
			var cancel func()
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
		r, err := reviewStore().Wait(ctx, args[0])
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("timed out waiting for %s %s", r.RoundRole(), args[0])
		}
		if err != nil {
			return err
		}
		return printRoundResult(cmd.OutOrStdout(), r, printResult)
	})
	cmd.Flags().DurationVar(&timeout, "timeout", 0, "maximum wait time (default unlimited)")
	cmd.Flags().BoolVar(&printResult, "print", false, "print the result contents")
	return cmd
}

func newReviewShowCmd() *cobra.Command {
	var asJSON bool
	cmd := newReviewCommand("show <number>", "Show a headless round and its files", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		r, err := reviewStore().Show(args[0])
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		if asJSON {
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			return enc.Encode(r)
		}
		_, err = fmt.Fprintf(out, "%s\t%s\t%s/%s\nWorktree: %s\nBrief: %s\nEvents: %s\nStderr: %s\nResult: %s\n",
			r.ID(), r.State, r.Dock, r.BayID, r.Worktree, r.BriefPath, r.EventsPath, r.StderrPath, r.ResultPath)
		if err == nil && r.Error != "" {
			_, err = fmt.Fprintln(out, r.Error)
		}
		if err == nil && r.Role == headless.Implement {
			commits, logErr := r.Commits()
			switch {
			case logErr != nil:
				_, err = fmt.Fprintf(out, "Commits unavailable: %v\n", logErr)
			case commits == "":
				_, err = fmt.Fprintln(out, "no commits")
			default:
				_, err = fmt.Fprintf(out, "Commits:\n%s\n", commits)
			}
		}
		return err
	})
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the round record as JSON")
	return cmd
}

func newReviewListCmd() *cobra.Command {
	var all, asJSON bool
	cmd := newReviewCommand("ls", "List headless rounds", cobra.NoArgs, func(cmd *cobra.Command, _ []string) error {
		var id, path string
		if !all {
			_, _, bay, err := headlessTarget(cmd)
			if err != nil {
				return err
			}
			id, path = bay.ID, config.ExpandPath(bay.Path)
		}
		records, err := reviewStore().List(id, path)
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		if asJSON {
			return json.NewEncoder(out).Encode(records)
		}
		for _, r := range records {
			if _, err := fmt.Fprintf(out, "%s\t%s\t%s/%s\t%s\n", r.ID(), r.State, r.Dock, r.BayID, r.RoundRole()); err != nil {
				return err
			}
		}
		return nil
	})
	cmd.Flags().BoolVar(&all, "all", false, "list rounds across all bays")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print round records as JSON")
	return cmd
}

func newReviewStopCmd() *cobra.Command {
	return newReviewCommand("stop <number>", "Stop a headless round", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		return reviewStore().Stop(cmd.Context(), args[0])
	})
}

func completeAgentProgram(cmd *cobra.Command, args []string, prefix string) ([]string, cobra.ShellCompDirective) {
	if enabled, _ := cmd.Flags().GetBool("headless"); enabled {
		if len(args) == 0 {
			return []string{"codex\tRun a headless Codex round"}, cobra.ShellCompDirectiveNoFileComp
		}
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	programs, directive := agentArgCompletions(cmd, args, prefix)
	return slices.DeleteFunc(programs, func(candidate string) bool {
		name, _, _ := strings.Cut(candidate, "\t")
		return reservedReviewProgram(name)
	}), directive
}
