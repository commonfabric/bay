package cli

import (
	"cmp"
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
	var brief, role, model, continues string
	cmd.Flags().BoolVar(&enabled, "headless", false, "run a round outside tmux (Codex, or Claude for reviews)")
	cmd.Flags().StringVar(&brief, "brief", "", "round brief file, or - for stdin")
	cmd.Flags().StringVar(&role, "role", headless.Review, "headless round role (review or implement)")
	cmd.Flags().StringVar(&model, "model", "", "model for this round, in place of the agent's")
	cmd.Flags().StringVar(&continues, "continue", "", "finished Codex round whose agent goes on, as a new round")
	cmd.MarkFlagFilename("brief")
	cmd.RegisterFlagCompletionFunc("role", cobra.FixedCompletions([]string{headless.Review, headless.Implement}, cobra.ShellCompDirectiveNoFileComp))

	paneRun := cmd.RunE
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if !enabled {
			for _, name := range []string{"brief", "role", "model", "continue"} {
				if cmd.Flags().Changed(name) {
					return fmt.Errorf("--%s requires --headless", name)
				}
			}
			return paneRun(cmd, args)
		}
		for _, name := range []string{"pane", "window", "split", "account"} {
			if cmd.Flags().Changed(name) {
				return fmt.Errorf("--%s cannot be used with --headless", name)
			}
		}
		if strings.HasPrefix(model, "-") {
			return fmt.Errorf("--model %q starts with -; give a model name", model)
		}
		if cmd.Flags().Changed("continue") && (len(args) > 0 || cmd.Flags().Changed("role") || cmd.Flags().Changed("model")) {
			return fmt.Errorf("--continue takes the agent, role and model of the round it continues; leave them out")
		}
		var name string
		if len(args) > 1 {
			name = args[1]
			if err := validateAgentName(name); err != nil {
				return err
			}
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
			return fmt.Errorf("reading round brief: %w", err)
		}
		eng, dock, bay, err := headlessTarget(cmd)
		if err != nil {
			return err
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		record := headless.Record{
			Dock: dock, BayID: bay.ID, Worktree: config.ExpandPath(bay.Path),
			Item: bay.Item, Lead: eng.LeadAgent(bay, os.Getenv("TMUX_PANE"), !cmd.Flags().Changed("bay")),
			OwnerID: cmp.Or(os.Getenv("ANTIGRAVITY_CONVERSATION_ID"), os.Getenv("CLAUDE_CODE_SESSION_ID")),
		}
		start := func() error {
			if eng.Config.Agents[record.Program].Disabled {
				return fmt.Errorf("agent %q is disabled", record.Program)
			}
			id, err := reviewStore().Start(record, prompt, exe)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), id)
			return err
		}
		if cmd.Flags().Changed("continue") {
			id, err := roundID(continues)
			if err != nil {
				return err
			}
			if record, err = reviewStore().Continuation(id, record); err != nil {
				return err
			}
			m, err := eng.LoadManifest()
			if err != nil {
				return err
			}
			if pane, err := eng.ConversationPane(m.FindDock(dock), bay, record.ConversationID); err != nil {
				return err
			} else if pane != nil {
				return fmt.Errorf("the conversation of round %s is open in the pane %s of this bay; give the work to the agent there, or close the pane", id, pane.Name)
			}
			return start()
		}
		round, err := roundAgent(eng, bay, !cmd.Flags().Changed("bay"), role, model, args)
		if err != nil {
			return err
		}
		if err := headless.ValidateRound(round.Program, role); err != nil {
			return err
		}
		if model != "" && model != round.Model {
			round.Model = model
			round.Name = round.Program
		}
		if round.Name == round.Program {
			round.Name = ""
		}
		for _, surface := range bay.Surfaces {
			if name != "" && surface.Name == name {
				return fmt.Errorf("bay %s:%s has a pane named %s; give the agent another name", dock, bay.ID, name)
			}
		}
		record.Program, record.Role, record.Name = round.Program, role, name
		record.Model, record.Effort, record.Agent = round.Model, round.Effort, round.Name
		return start()
	}

	cmd.AddCommand(newReviewWaitCmd(), newReviewShowCmd(), newReviewListCmd(), newReviewStopCmd(), newRoundOpenCmd(), newBringBackCmd(), newRemoveCloneCmd())
}

// roundAgent returns the agent that does a round: the one named, or else
// the helper that LeadAgent's agent has for the role, or else Codex. inside
// says that the round names no bay, so that it is for the current one. A
// model belongs to one program, so with a helper to choose, model is an
// error.
func roundAgent(eng *engine.Engine, bay *manifest.Bay, inside bool, role, model string, args []string) (config.RoundAgent, error) {
	if len(args) > 0 {
		return eng.Config.ResolveRoundAgent(args[0])
	}
	if helpers := eng.Config.Helpers(eng.LeadAgent(bay, os.Getenv("TMUX_PANE"), inside), role); len(helpers) > 0 {
		if model != "" {
			return config.RoundAgent{}, fmt.Errorf("--model needs the agent it is for, such as `bay agent codex --headless --model %s`, because this round would go to a helper (%s)", model, strings.Join(helpers, ", else "))
		}
		return eng.ChooseHelper(helpers)
	}
	return eng.Config.ResolveRoundAgent("codex")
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

// validateAgentName checks a headless agent's name: a bay name's
// characters, and not a round number.
func validateAgentName(name string) error {
	if err := engine.ValidateName(name); err != nil {
		return err
	}
	if headless.IsRoundID(name) {
		return fmt.Errorf("agent name %q looks like a round number; give another name", name)
	}
	return nil
}

// roundID returns the round number that arg names: a round number such
// as r12, an agent's name in the current bay, or an item address with
// the agent's name in place of a pane's, such as item/name or
// item:role/name. A name gives that agent's latest round.
func roundID(arg string) (string, error) {
	if headless.IsRoundID(arg) {
		return arg, nil
	}
	eng, err := newEngine()
	if err != nil {
		return "", err
	}
	var dock, bayID, name string
	if strings.Contains(arg, "/") {
		dock, bayID, name, err = resolveItemAddress(eng, arg)
	} else if err = validateAgentName(arg); err == nil {
		name = arg
		dock, bayID, err = eng.ResolveSelf()
	}
	if err != nil {
		return "", err
	}
	m, err := eng.LoadManifest()
	if err != nil {
		return "", err
	}
	bay, _, err := m.ResolveBay(dock + ":" + bayID)
	if err != nil {
		return "", err
	}
	r, err := reviewStore().Named(bay.ID, config.ExpandPath(bay.Path), name)
	if err != nil {
		return "", fmt.Errorf("no headless agent named %s in bay %s:%s", name, dock, bayID)
	}
	return r.ID(), nil
}

func reviewStore() headless.Store { return headless.NewStore(bayPaths().ManifestFile) }

func reservedReviewProgram(name string) bool {
	switch name {
	case "wait", "show", "ls", "stop", "open", "bring-back", "remove-clone":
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
		id, err := roundID(args[0])
		if err != nil {
			return err
		}
		r, err := reviewStore().Wait(ctx, id)
		if errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("timed out waiting for %s %s", r.RoundRole(), args[0])
		}
		if err != nil {
			return err
		}
		resultErr := printRoundResult(cmd.OutOrStdout(), r, printResult)
		if r.Implementation != nil && r.Stray != "" {
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Commits in the clone that were not brought back:\n%s\n", r.Stray)
		}
		return errors.Join(resultErr, err)
	})
	cmd.Flags().DurationVar(&timeout, "timeout", 0, "maximum wait time (default unlimited)")
	cmd.Flags().BoolVar(&printResult, "print", false, "print the result contents")
	return cmd
}

func newReviewShowCmd() *cobra.Command {
	var asJSON bool
	cmd := newReviewCommand("show <number>", "Show a headless round and its files", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		id, err := roundID(args[0])
		if err != nil {
			return err
		}
		r, err := reviewStore().Show(id)
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		if asJSON {
			enc := json.NewEncoder(out)
			enc.SetIndent("", "  ")
			return enc.Encode(r)
		}
		_, err = fmt.Fprintf(out, "%s\t%s\t%s/%s\nProgram: %s\nModel: %s\nWorktree: %s\nBrief: %s\nEvents: %s\nStderr: %s\nResult: %s\n",
			r.ID(), r.State, r.Dock, r.BayID, r.Program, cmp.Or(r.Model, "the program's own choice"), r.Worktree, r.BriefPath, r.EventsPath, r.StderrPath, r.ResultPath)
		if err == nil && r.Continues != "" {
			_, err = fmt.Fprintln(out, "Continues:", r.Continues)
		}
		if err == nil && r.Error != "" {
			_, err = fmt.Fprintln(out, r.Error)
		}
		if err == nil && r.Implementation != nil {
			err = printImplementation(out, r)
		}
		return err
	})
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the round record as JSON")
	return cmd
}

func printImplementation(out io.Writer, r headless.Record) error {
	var report strings.Builder
	branch := r.BaseBranch
	if branch == "" {
		branch = "detached HEAD"
	}
	fmt.Fprintf(&report, "Starting commit %s (%s)\n", r.BaseCommit, branch)
	if r.BaseDirty {
		fmt.Fprintln(&report, "the bay had uncommitted changes, which the round did not see")
	}
	log, rewound, err := r.CommitSummary()
	switch {
	case err != nil:
		fmt.Fprintln(&report, "Commits unavailable:", err)
	case r.ResultCommit == "":
		fmt.Fprintln(&report, "No result commit recorded")
	case log == "":
		fmt.Fprintln(&report, "no commits")
	default:
		fmt.Fprintf(&report, "Commits:\n%s\n", log)
	}
	if rewound {
		fmt.Fprintln(&report, "the round's branch no longer contains its starting commit")
	}
	if r.ResultBranch != "" {
		fmt.Fprintln(&report, "Branch brought back:", r.ResultBranch)
	}
	if r.BringBackError != "" {
		fmt.Fprintln(&report, "Bring-back error:", r.BringBackError)
	}
	if r.InspectError != "" {
		fmt.Fprintln(&report, "Inspection error:", r.InspectError)
	}
	if r.DirtyAfter != nil && *r.DirtyAfter && r.CloneRemoved == nil {
		fmt.Fprintln(&report, "uncommitted changes left in", r.Clone)
	}
	if r.HeadOnBranch != nil && !*r.HeadOnBranch {
		fmt.Fprintf(&report, "HEAD left %s and ended on %s\n", r.ImplementBranch(), r.HeadAfter)
	}
	if len(r.Submodules) > 0 {
		fmt.Fprintf(&report, "Submodule commits the branch records, which may exist only in the clone: %s\n", strings.Join(r.Submodules, ", "))
	}
	if r.Stray != "" {
		fmt.Fprintf(&report, "Commits in the clone that were not brought back:\n%s\n", r.Stray)
	}
	if r.CloneRemoved != nil {
		fmt.Fprintln(&report, "Clone: removed", r.CloneRemoved.Local().Format("2006-01-02 15:04"))
	} else {
		fmt.Fprintln(&report, "Clone:", r.Clone)
	}
	_, err = io.WriteString(out, report.String())
	return err
}

func newReviewListCmd() *cobra.Command {
	var all, asJSON, clones, byItem bool
	cmd := newReviewCommand("ls", "List headless rounds", cobra.NoArgs, func(cmd *cobra.Command, _ []string) error {
		var id, path string
		if !all && !byItem {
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
		if byItem {
			return printByItem(out, records, asJSON)
		}
		if clones {
			return printClones(out, records, asJSON)
		}
		if asJSON {
			return json.NewEncoder(out).Encode(records)
		}
		for _, r := range records {
			name := r.Name
			if name == "" {
				name = "-"
			}
			if _, err := fmt.Fprintf(out, "%s\t%s\t%s/%s\t%s\t%s\t%s\n", r.ID(), r.State, r.Dock, r.BayID, r.RoundRole(), name, cmp.Or(r.ModelLabel(), "-")); err != nil {
				return err
			}
		}
		return nil
	})
	cmd.Flags().BoolVar(&all, "all", false, "list rounds across all bays")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print round records as JSON")
	cmd.Flags().BoolVar(&clones, "clones", false, "list implement rounds whose clone is kept, what each clone holds and its disk use")
	cmd.Flags().BoolVar(&byItem, "by-item", false, "add up the rounds of all bays for each docket item: count, time and tokens")
	cmd.MarkFlagsMutuallyExclusive("by-item", "clones")
	return cmd
}

// keptClone is a round whose clone is kept, as ls --clones --json gives it.
type keptClone struct {
	headless.Record
	CloneBytes int64 `json:"clone_bytes"`
}

func printClones(out io.Writer, records []headless.Record, asJSON bool) error {
	kept := []keptClone{}
	for _, r := range records {
		if !r.CloneKept() {
			continue
		}
		size, err := r.CloneBytes()
		if err != nil {
			return fmt.Errorf("measuring the clone of %s: %w", r.ID(), err)
		}
		kept = append(kept, keptClone{r, size})
	}
	if asJSON {
		return json.NewEncoder(out).Encode(kept)
	}
	for _, r := range kept {
		if _, err := fmt.Fprintf(out, "%s\t%s/%s\t%s\t%s\t%s\n", r.ID(), r.Dock, r.BayID, cloneState(r.Record), diskSize(r.CloneBytes), r.Clone); err != nil {
			return err
		}
	}
	return nil
}

// diskSize is a number of bytes in the unit that suits it.
func diskSize(bytes int64) string {
	switch {
	case bytes >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(bytes)/(1<<30))
	case bytes >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(bytes)/(1<<20))
	}
	return fmt.Sprintf("%d KB", (bytes+1023)/1024)
}

func newRemoveCloneCmd() *cobra.Command {
	var force bool
	cmd := newReviewCommand("remove-clone <number>...", "Delete finished implement rounds' clones, unless they hold work that is nowhere else", cobra.MinimumNArgs(1), func(cmd *cobra.Command, args []string) error {
		eng, err := newEngine()
		if err != nil {
			return err
		}
		m, err := eng.LoadManifest()
		if err != nil {
			return err
		}
		ignorable := func(r headless.Record) ([]string, error) {
			checkout := ""
			if dock := m.FindDock(r.Dock); dock != nil {
				checkout = config.ExpandPath(dock.Path)
			}
			return config.Bayignore(eng.Config, r.Dock, checkout)
		}
		var failed error
		for _, arg := range args {
			id, err := roundID(arg)
			if err != nil {
				failed = errors.Join(failed, err)
				continue
			}
			freed, err := reviewStore().RemoveClone(id, force, ignorable)
			if err != nil {
				failed = errors.Join(failed, err)
				continue
			}
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s\tremoved\t%s\n", id, diskSize(freed)); err != nil {
				return errors.Join(failed, err)
			}
		}
		return failed
	})
	cmd.Flags().BoolVar(&force, "force", false, "delete the clone and any work in it, without checking")
	return cmd
}

func newBringBackCmd() *cobra.Command {
	return newReviewCommand("bring-back <number>", "Bring a finished implement round's commits back as a new branch", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		id, err := roundID(args[0])
		if err != nil {
			return err
		}
		r, err := reviewStore().BringBack(id)
		if err != nil {
			return err
		}
		if r.ResultBranch == "" {
			_, err = fmt.Fprintln(cmd.OutOrStdout(), "no commits")
			return err
		}
		_, err = fmt.Fprintln(cmd.OutOrStdout(), r.ResultBranch)
		return err
	})
}

// cloneState says what an implement round's kept clone holds that the
// repository may not.
func cloneState(r headless.Record) string {
	var words []string
	switch {
	case r.RemovalUnfinished():
		return "removal not finished, see bay agent remove-clone " + r.ID()
	case r.CloneMoved():
		return "moved to " + r.Clone + ".removed, not by bay"
	case r.State == headless.Waiting || r.State == headless.Running:
		words = append(words, "running")
	case r.ResultBranch != "":
		words = append(words, "brought back as "+r.ResultBranch)
	case r.ResultCommit == "":
		words = append(words, "not checked, see bay agent bring-back "+r.ID())
	case r.ResultCommit != r.BaseCommit:
		words = append(words, "not brought back")
	default:
		words = append(words, "no commits")
	}
	if r.Stray != "" {
		words = append(words, "commits off its branch")
	}
	if len(r.Submodules) > 0 {
		words = append(words, "submodule commits")
	}
	if r.DirtyAfter != nil && *r.DirtyAfter {
		words = append(words, "uncommitted changes")
	}
	return strings.Join(words, ", ")
}

func newReviewStopCmd() *cobra.Command {
	return newReviewCommand("stop <number>", "Stop a headless round", cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		id, err := roundID(args[0])
		if err != nil {
			return err
		}
		return reviewStore().Stop(cmd.Context(), id)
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
