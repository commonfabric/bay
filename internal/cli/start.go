package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/spf13/cobra"
)

// starter starts sessions for docket items.
type starter struct {
	eng      *engine.Engine
	out      io.Writer
	stateDir string // docket's
	archive  string // the file of bay's closed bays
	// docket runs docket with args, and stdin as its input.
	docket func(stdin string, args ...string) error
	// account is the login the agents it starts run under, or "" for the
	// program's default.
	account string
}

func newStarter(out io.Writer) (starter, error) {
	eng, err := newEngine()
	if err != nil {
		return starter{}, err
	}
	stateDir, err := docket.StateDir()
	if err != nil {
		return starter{}, err
	}
	return starter{eng: eng, out: out, stateDir: stateDir, archive: bayPaths().ArchiveFile, docket: runDocketInput}, nil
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

func newStartCmd() *cobra.Command {
	var dock, agent, branch, role, prompt, promptFile, account string
	var show bool
	cmd := &cobra.Command{
		Use:   "start <item>",
		Short: "Start a session for a docket item",
		Long: `Start a session for a docket item that has no bay, or with --role a
second session for one that has.

Creates a bay for the item, without leaving the current window, and starts
an agent in it that begins from the item's record. The item is an open goal
or area with no primary bay, whether or not it had one before. The bay
begins at the default branch as last fetched, or with --branch at a branch
that an earlier bay of the item left.

Without --dock, the bay goes in the dock of the item's last closed bay, or
the first dock recommended for the item (docket site <item> dock <dock>),
or its area's usual one (docket set <area> --repo <dock>), or the dock all
bays of its area are in, or else the current dock. Without --agent, it is
the area's usual agent (docket set <area> --agent <agent>), or else the
dock's.

  bay start view-search               create the bay and start the agent
  bay start view-search --dock labs   in another dock
  bay start --show view-search        what the agent would be given

With --role, starts a second session on an item that has a primary bay, in
a bay of its own with that role. It does not take the item over: --prompt
or --prompt-file is its first instruction, in place of the default one.
Without --dock, the bay goes in the primary bay's dock.

  bay start view-search --role review
  bay start view-search --role implementer --prompt-file opening.txt`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if role == "" && (cmd.Flags().Changed("role") || cmd.Flags().Changed("prompt") || cmd.Flags().Changed("prompt-file")) {
				return fmt.Errorf("--prompt and --prompt-file need --role, and a role is not empty")
			}
			s, err := newStarter(cmd.OutOrStdout())
			if err != nil {
				return err
			}
			s.account = account
			if role != "" {
				if prompt, err = readOpening(cmd, prompt, promptFile); err != nil {
					return err
				}
				if show {
					return s.showSecond(args[0], role, prompt)
				}
				return s.startSecond(args[0], dock, agent, role, prompt)
			}
			if show {
				return s.show(args[0], dock, agent)
			}
			if dock == "" {
				if dock, err = s.offeredDock(args[0], giveDock); err != nil {
					return err
				}
			}
			if dock == "" {
				if dock, err = resolveCurrentDock(s.eng); err != nil {
					return fmt.Errorf("%w; name the dock with --dock", err)
				}
			}
			return s.start(args[0], dock, agent, branch)
		},
	}
	f := cmd.Flags()
	f.StringVar(&dock, "dock", "", "dock for the bay (default: the item's last or recommended one, its area's, or the current one)")
	f.StringVar(&agent, "agent", "", "agent to start (default: the area's usual one, or the dock's); claude, codex, or antigravity, or a profile of one")
	f.StringVar(&account, "account", "", accountFlagUsage)
	f.StringVar(&branch, "branch", "", "existing branch to start on (default: the default branch)")
	f.StringVar(&role, "role", "", "start a second session, in a bay with this role, on an item that has a bay")
	f.StringVar(&prompt, "prompt", "", "with --role: the first instruction, in place of the default one")
	f.StringVar(&promptFile, "prompt-file", "", "with --role: a file that holds the first instruction; - for standard input")
	cmd.MarkFlagsMutuallyExclusive("prompt", "prompt-file")
	cmd.MarkFlagsMutuallyExclusive("role", "branch")
	f.BoolVar(&show, "show", false, "print what the agent would be given, and change nothing")
	return cmd
}

// offeredDock returns the dock to offer for the item, or "" for none. It is
// an error when the item's area names a repository that bay does not have,
// and the item points to no dock of its own.
func (s starter) offeredDock(name, otherwise string) (string, error) {
	item, err := s.item(name)
	if err != nil {
		return "", nil
	}
	m, err := s.eng.LoadManifest()
	if err != nil {
		return "", nil
	}
	items, err := docket.LoadItems(s.stateDir)
	if err != nil {
		return "", nil
	}
	docket.ApplyBayLinks(items, docket.BayLinksFromManifest(m))
	archive, err := manifest.Load(s.archive)
	if err != nil {
		archive = nil
	}
	facts := docket.StartFactsFrom(m, archive)
	if len(facts.OwnDocks(items, item.Name)) == 0 {
		if err := checkUsualRepo(items, item.Name, facts.Docks, otherwise); err != nil {
			return "", err
		}
	}
	docks, offered := docket.StartDocks(items, item.Name, facts)
	if !offered {
		return "", nil
	}
	return docks[0], nil
}

// giveDock is what a command with the flag --dock says of it.
const giveDock = "give --dock <dock> for this session"

// checkUsualRepo returns an error when the usual repository at the item is
// not one of docks. otherwise says how the person starts this session in
// another repository.
func checkUsualRepo(items map[string]docket.Item, name string, docks []string, otherwise string) error {
	repo, area := docket.UsualRepo(items, name)
	if repo == "" || slices.Contains(docks, repo) {
		return nil
	}
	return fmt.Errorf("the usual repository of the area %s is %q, and bay has no dock of that name with a checkout; "+
		"name another with docket set %s --repo <dock>, or %s", area, repo, area, otherwise)
}

// startFactsCache reads bay's manifest and archive again only when their
// files have changed.
type startFactsCache struct {
	stamps [2]time.Time
	done   bool
	facts  docket.StartFacts
}

var startFacts startFactsCache

func (c *startFactsCache) load() docket.StartFacts {
	p := bayPaths()
	var stamps [2]time.Time
	for k, path := range []string{p.ManifestFile, p.ArchiveFile} {
		if info, err := os.Stat(path); err == nil {
			stamps[k] = info.ModTime()
		}
	}
	if c.done && stamps == c.stamps {
		return c.facts
	}
	m, err := manifest.Load(p.ManifestFile)
	if err != nil {
		return c.facts
	}
	archive, err := manifest.Load(p.ArchiveFile)
	if err != nil {
		archive = nil
	}
	c.stamps, c.done, c.facts = stamps, true, docket.StartFactsFrom(m, archive)
	return c.facts
}

// startResult is how a start in the background ended.
type startResult struct {
	key, item, role, note string
	bay                   string // the bay started, as dock/bay
	ok                    bool
}

// startKey names a start, so that no start is asked for twice at once.
func startKey(r docket.StartRequest) string { return r.Item + " " + r.Role }

// startsInProgress holds the startKeys of the sessions the list is starting.
type startsInProgress map[string]bool

// begin reports whether the session in r may be started now, and what to
// tell the person. It refuses a start that has not ended, and removes the
// opening file of a start it refuses.
func (s startsInProgress) begin(r docket.StartRequest) (note string, ok bool) {
	if s[startKey(r)] {
		removeOpenings(r.Opening)
		return "a session for " + r.Item + " is already being started", false
	}
	s[startKey(r)] = true
	return "starting a session for " + r.Item + " in " + r.Dock, true
}

// end ends the start with the key, however it went.
func (s startsInProgress) end(key string) { delete(s, key) }

// startArgs are bay's arguments that start the session.
func startArgs(r docket.StartRequest) []string {
	args := []string{"start", r.Item, "--dock", r.Dock}
	if r.Branch != "" {
		args = append(args, "--branch="+r.Branch)
	}
	if r.Role != "" {
		args = append(args, "--role="+r.Role)
	}
	if r.Opening != "" {
		args = append(args, "--prompt-file="+r.Opening)
	}
	return args
}

// branchResult says whether the branch of ask holds work that is not merged.
type branchResult struct {
	ask      docket.StartAsk
	unmerged bool
}

func checkBranch(ask docket.StartAsk) branchResult {
	m, err := manifest.Load(bayPaths().ManifestFile)
	if err != nil {
		return branchResult{ask: ask}
	}
	dock := m.FindDock(ask.BranchDock)
	if dock == nil {
		return branchResult{ask: ask}
	}
	return branchResult{ask, unmergedBranch(config.ExpandPath(dock.Path), ask.Branch)}
}

// unmergedBranch reports whether the branch exists, here or on origin as
// last fetched, and merging it would change origin's default branch. It
// asks nothing of the network. A merge that conflicts counts as a change.
func unmergedBranch(repo, branch string) bool {
	run := func(args ...string) (string, error) {
		out, err := git.Command(context.Background(), append([]string{"-C", repo}, args...)...).Output()
		return strings.TrimSpace(string(out)), err
	}
	ref := ""
	for _, r := range []string{"refs/heads/" + branch, "refs/remotes/origin/" + branch} {
		if _, err := run("rev-parse", "--verify", "--quiet", r+"^{commit}"); err == nil {
			ref = r
			break
		}
	}
	if ref == "" {
		return false
	}
	name, err := (&git.Real{}).DefaultBranch(repo)
	if err != nil {
		return true
	}
	base := "refs/remotes/origin/" + name
	tree, err := run("rev-parse", base+"^{tree}")
	if err != nil {
		return true
	}
	merged, err := run("merge-tree", "--write-tree", base, ref)
	return err != nil || merged != tree
}

// startProgram returns the program that starts a session.
var startProgram = os.Executable

// startSession runs bay start as a process of its own session, so that it
// goes on when the list ends. Its output goes to a file for the same
// reason.
func startSession(req docket.StartRequest) startResult {
	r := startResult{key: startKey(req), item: req.Item, role: req.Role}
	defer removeOpenings(req.Opening)
	fail := func(text string) startResult {
		r.note = "no session was started for " + req.Item + ": " + text
		return r
	}
	self, err := startProgram()
	if err != nil {
		return fail(err.Error())
	}
	out, err := os.CreateTemp("", "bay-start-*")
	if err != nil {
		return fail(err.Error())
	}
	defer os.Remove(out.Name())
	defer out.Close()
	cmd := exec.Command(self, append(configArgs(), startArgs(req)...)...)
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	runErr := cmd.Run()
	data, _ := os.ReadFile(out.Name())
	text := strings.TrimSpace(string(data))
	if runErr != nil {
		if text == "" {
			text = runErr.Error()
		}
		return fail(strings.TrimPrefix(text, "Error: "))
	}
	r.ok, r.note, r.bay = true, text, startedBay(text)
	return r
}

// startedRe matches the line in which launch names the bay it started.
var startedRe = regexp.MustCompile(`(?m)^Started an agent on \S+ in (\S+?)(?: with the role \S+)?\.$`)

// startedBay returns the bay, as dock/bay, that the output of bay start
// names, or "".
func startedBay(output string) string {
	if m := startedRe.FindStringSubmatch(output); m != nil {
		return m[1]
	}
	return ""
}

// followStep tells an agent to run docket follow on its item, which ends
// when there is something to tell and so wakes the session.
func followStep(item string) string {
	return fmt.Sprintf("Run `docket follow %s` as a background command, and run it again each time it ends: "+
		"it prints what Mike or another session did to the item, or to a question its record points to, and ends. ", item)
}

// placeStep tells the first agent of a new item to choose the item's place.
func placeStep(item string) string {
	return fmt.Sprintf("The item is new: it is at the top of the items beside it only because nobody has chosen its place, and the order of those items is their priority. "+
		"In your first turns, compare it with them (`docket tree` lists them) and choose its place once, with `docket set %s --before <item>` or `--after <item>`, or with `--first` or `--last`. "+
		"Write the reason with `docket log`. Ask Mike only if you cannot judge. "+
		"If `docket show %s` no longer says that it is new, somebody has placed it: leave it there. After that, only Mike or the session of the area above moves it. ", item, item)
}

// startPrompt is the first instruction of the agent started on an item.
func startPrompt(item string) string {
	return fmt.Sprintf("Take over the docket item %s. Run `docket show %s` and start from its record: "+
		"State says where the work stands, History how it got there, and Handoff what an earlier session or conversation left for you, if there was one. "+
		"%sSay in a few lines where it stands, then continue the work. "+
		"Make ordinary decisions yourself and record the questionable ones with `docket decided`. "+
		"Ask Mike only for a design decision the record does not settle, a trial, or a problem that blocks the work.", item, item, followStep(item))
}

// areaRoleFile is the role every area's session follows.
const areaRoleFile = "~/.config/agent-instructions/area-session.md"

// areaPrompt is the first instruction of the agent started on an area. A
// message is given with who it is from (fromMike, fromDocket or
// fromAgent), or is "" when there is none.
func areaPrompt(area, message, from string) string {
	text := fmt.Sprintf("You are the session of the docket area %s. Read %s and follow it. "+
		"Run `docket show %s` and `docket reports %s` (a docket without the reports command has no reports to show), "+
		"and start from the area's record. ", area, areaRoleFile, area, area) + followStep(area)
	switch {
	case message == "":
		return text + "Then say in a few lines where the area stands and what waits on Mike."
	case from == fromMike:
		return text + "Then answer Mike's message, which he typed on the area's status page: " + message
	case from == fromDocket:
		return text + "Then act on this notice from docket: " + message
	}
	return text + "Then answer this message, which another session sent and Mike did not write: " + message
}

// hasAreaRole reports whether the role file for an area's session exists.
func hasAreaRole() bool {
	_, err := os.Stat(config.ExpandPath(areaRoleFile))
	return err == nil
}

// firstPrompt is the first instruction of the agent started on item, and
// a note to print when the instruction is not the one item's kind calls
// for.
func firstPrompt(item docket.Item, hasRole bool) (prompt, note string) {
	if item.New() {
		defer func() { prompt += " " + strings.TrimSpace(placeStep(item.Name)) }()
	}
	if item.Kind != "area" {
		return startPrompt(item.Name), ""
	}
	if !hasRole {
		return startPrompt(item.Name), fmt.Sprintf("%s is missing, so the session on the area %s is given an item's first instruction.", areaRoleFile, item.Name)
	}
	return areaPrompt(item.Name, "", ""), ""
}

// item returns the item with the given name or old name.
func (s starter) item(name string) (docket.Item, error) {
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

// agentFor returns the agent for a session on the item: the one asked for, or
// without one the usual agent of its area. It returns "" for the dock's
// default agent, which "default" names, as a request and as an area's agent.
func (s starter) agentFor(name, asked string) (string, error) {
	agent := asked
	if asked == "" {
		items, err := docket.LoadItems(s.stateDir)
		if err != nil {
			return "", err
		}
		var area string
		agent, area = docket.UsualAgent(items, docket.Renamed(name, docket.Renames(items)))
		if _, ok := s.eng.Config.ResolveAgent(agent); !ok && agent != "" && agent != "default" {
			return "", fmt.Errorf("the usual agent of the area %s is %q, which bay does not know; "+
				"name another with docket set %s --agent <agent>, or give --agent", area, agent, area)
		}
	}
	if agent == "default" {
		return "", nil
	}
	return agent, nil
}

// show prints the first instruction that agent gets, and the item's record.
// Without an agent it is the default one of the dock, and without a dock that
// of the bay that start would make. It changes nothing.
func (s starter) show(name, dock, agent string) error {
	item, err := s.item(name)
	if err != nil {
		return err
	}
	record, err := os.ReadFile(filepath.Join(docket.ItemDir(s.stateDir, item), "record.md"))
	if err != nil {
		return err
	}
	prompt, note := firstPrompt(item, hasAreaRole())
	if note != "" {
		fmt.Fprintln(s.out, note)
	}
	if agent, err = s.agentFor(name, agent); err != nil {
		return err
	}
	if agent == "" {
		if dock == "" {
			if dock, err = s.offeredDock(name, giveDock); err != nil {
				return err
			}
		}
		if dock == "" {
			// Without a dock, the default agent is the config's.
			dock, _ = resolveCurrentDock(s.eng)
		}
		agent = s.eng.DefaultAgent(dock)
	}
	prompt = s.eng.WithHelpers(prompt, agent)
	fmt.Fprintf(s.out, "An agent started with `bay start %s` is given this instruction:\n\n%s\n\nThe record it reads:\n\n%s\n",
		item.Name, prompt, strings.TrimSpace(string(record)))
	return nil
}

// start creates the item's bay and starts an agent in it. A bay recorded
// under an old name of the item counts as the item's.
func (s starter) start(name, dock, agent, branch string) error {
	return s.startWith(name, dock, agent, branch, "")
}

// startWith is start with the given first instruction, or the one the
// item's kind calls for when prompt is "".
func (s starter) startWith(name, dock, agent, branch, prompt string) error {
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
	renames := docket.Renames(map[string]docket.Item{item.Name: item})
	for _, b := range docket.BayLinksFromManifest(m) {
		if b.Role == "" && docket.Renamed(b.Item, renames) == item.Name {
			return fmt.Errorf("item %s already has a bay, %s; open an agent there, or start a second session with --role", item.Name, b.Ref)
		}
	}
	if prompt == "" {
		var note string
		prompt, note = firstPrompt(item, hasAreaRole())
		if note != "" {
			fmt.Fprintln(s.out, note)
		}
	}
	if branch != "" {
		d := m.FindDock(dock)
		if d == nil {
			return fmt.Errorf("unknown dock %q", dock)
		}
		if ok, err := s.eng.Git.BranchExists(config.ExpandPath(d.Path), branch); err != nil || !ok {
			return fmt.Errorf("dock %s has no branch %q", dock, branch)
		}
		prompt += " The bay is on the branch " + branch + ", which holds earlier work on the item."
	}
	return s.launch(item.Name, engine.BayNewOptions{Dock: dock, Agent: agent, Prompt: prompt, Branch: branch})
}

// launch creates a bay for the item as opts says, with an agent in it, and
// records the bay on the item.
func (s starter) launch(item string, opts engine.BayNewOptions) error {
	agent, err := s.agentFor(item, opts.Agent)
	if err != nil {
		return err
	}
	opts.Agent = agent
	opts.Item, opts.RequireAgent, opts.Background = item, true, true
	opts.Account = s.account
	bay, err := s.eng.BayNew(opts)
	if bay == nil {
		return err
	}
	if err != nil {
		fmt.Fprintf(s.out, "Warning: %s\n", err)
	}
	ref := opts.Dock + "/" + bay.ID
	site := []string{"site", item, "bay", ref}
	as := ""
	if opts.Role != "" {
		site = append(site, "--role", opts.Role)
		as = " with the role " + opts.Role
	}
	if err := s.docket("", site...); err != nil {
		fmt.Fprintf(s.out, "Warning: the bay was started, but docket did not record it: %s\n", err)
	}
	if err := s.docket("", "log", item, "An agent was started on this item in "+ref+as+"."); err != nil {
		fmt.Fprintf(s.out, "Warning: %s\n", err)
	}
	fmt.Fprintf(s.out, "Started an agent on %s in %s%s.\n", item, ref, as)
	return nil
}

// openingLimit is the most bytes a first instruction can have once quoted for
// the shell, where an apostrophe takes four. tmux refuses a command of 16 KB,
// which also holds the agent's own arguments and the worktree's path.
const openingLimit = 12000

// checkOpening says why a first instruction cannot be given to an agent, or
// returns nil when it can.
func checkOpening(text string) error {
	switch {
	case text == "":
		return fmt.Errorf("the first instruction is empty")
	case strings.HasPrefix(text, "-"):
		return fmt.Errorf("the first instruction begins with a dash, which the agent would take as an option")
	case strings.ContainsRune(text, 0):
		return fmt.Errorf("the first instruction holds a zero byte")
	case len(shellQuote(text)) > openingLimit:
		return fmt.Errorf("the first instruction has %d bytes when quoted for the shell, and the most is %d; put it in a file and write: Read <file> and follow it", len(shellQuote(text)), openingLimit)
	case len(strings.Fields(text)) == 1:
		return fmt.Errorf("the first instruction is one word, which the agent could take as one of its commands; write a sentence")
	}
	return nil
}

// readOpening returns the first instruction that --prompt or --prompt-file
// gives, or "" when neither is given.
func readOpening(cmd *cobra.Command, prompt, file string) (string, error) {
	if !cmd.Flags().Changed("prompt") && !cmd.Flags().Changed("prompt-file") {
		return "", nil
	}
	if cmd.Flags().Changed("prompt-file") {
		var data []byte
		var err error
		if file == "-" {
			data, err = io.ReadAll(cmd.InOrStdin())
		} else {
			data, err = os.ReadFile(file)
		}
		if err != nil {
			return "", err
		}
		prompt = string(data)
	}
	prompt = strings.TrimSpace(prompt)
	return prompt, checkOpening(prompt)
}

// secondPrompt is the first instruction of a second session on an item.
func secondPrompt(item, role, primary string) string {
	return fmt.Sprintf("You are the %s session for the docket item %s. Its primary session is in the bay %s. "+
		"Run `docket show %s` and read its record for context. The primary session owns the record: do not change its State or Handoff. "+
		"Do not begin work until you are given an instruction.", role, item, primary, item)
}

// second returns the item, its primary bay, and its bays that have the role.
// It returns an error when a second session cannot start on the item.
func (s starter) second(name, role string) (item docket.Item, primary string, same []string, err error) {
	if err = engine.ValidateItemName(role); err != nil {
		return
	}
	if item, err = s.item(name); err != nil {
		return
	}
	if item.Status != "open" {
		err = fmt.Errorf("item %s is closed", item.Name)
		return
	}
	m, err := s.eng.LoadManifest()
	if err != nil {
		return
	}
	renames := docket.Renames(map[string]docket.Item{item.Name: item})
	for _, b := range docket.BayLinksFromManifest(m) {
		if docket.Renamed(b.Item, renames) != item.Name {
			continue
		}
		switch b.Role {
		case "":
			primary = b.Ref
		case role:
			same = append(same, b.Ref)
		}
	}
	if primary == "" {
		err = fmt.Errorf("item %s has no primary bay; start its first session without --role", item.Name)
	}
	return
}

// showSecond prints a second session's first instruction, and changes
// nothing.
func (s starter) showSecond(name, role, prompt string) error {
	item, primary, _, err := s.second(name, role)
	if err != nil {
		return err
	}
	if prompt == "" {
		prompt = secondPrompt(item.Name, role, primary)
	}
	fmt.Fprintln(s.out, prompt)
	return nil
}

// startSecond creates a bay with the role for an item that has a primary
// bay, and starts an agent in it. With no dock, the primary bay's is used;
// with no prompt, the default one.
func (s starter) startSecond(name, dock, agent, role, prompt string) error {
	item, primary, same, err := s.second(name, role)
	if err != nil {
		return err
	}
	if dock == "" {
		dock, _, _ = strings.Cut(primary, "/")
	}
	if prompt == "" {
		prompt = secondPrompt(item.Name, role, primary)
	}
	if len(same) > 0 {
		fmt.Fprintf(s.out, "Item %s already has a bay with the role %s: %s.\n", item.Name, role, strings.Join(same, ", "))
	}
	return s.launch(item.Name, engine.BayNewOptions{Dock: dock, Agent: agent, Role: role, Prompt: prompt})
}
