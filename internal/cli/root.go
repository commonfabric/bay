// Package cli implements the bay CLI using cobra.
package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/engine"
	gitpkg "github.com/commonfabric/bay/internal/git"
	"github.com/commonfabric/bay/internal/picker"
	"github.com/commonfabric/bay/internal/quota"
	"github.com/commonfabric/bay/internal/running"
	"github.com/spf13/cobra"
)

// cfgPath is set by cobra's --config persistent flag binding.
// Package-level var is required by cobra's StringVar API.
var cfgPath string

// cliVersion is the version string passed by cmd/bay. It must be set by
// NewRootCmd before monitor status assessment runs, so embedded callers
// should construct the CLI root before invoking monitor-status helpers.
var cliVersion = "dev"

// defaultPicker is the picker implementation used by navigation commands.
// Can be replaced for testing or to swap in an alternative (e.g. fzf).
var defaultPicker picker.Interface = &picker.Builtin{}

// bayPaths returns the standard paths, respecting the --config flag. The
// config file is an absolute path, so that a program bay starts in
// another folder reads the same file.
func bayPaths() config.Paths {
	p := config.DefaultPaths()
	if cfgPath != "" {
		p.ConfigFile = cfgPath
		if abs, err := filepath.Abs(cfgPath); err == nil {
			p.ConfigFile = abs
		}
	}
	return p
}

// givenConfigFile is the absolute path of the config file that --config
// gave, or "" when it was not given.
func givenConfigFile() string {
	if cfgPath == "" {
		return ""
	}
	return bayPaths().ConfigFile
}

// configArgs returns the arguments that give a further bay command the
// config file this one uses: --config and its path when --config was
// given, and none otherwise.
func configArgs() []string {
	if file := givenConfigFile(); file != "" {
		return []string{"--config", file}
	}
	return nil
}

// configShellArgs is configArgs as words of a shell command, with a
// leading space when there are any.
func configShellArgs() string {
	if file := givenConfigFile(); file != "" {
		return " --config " + shellQuote(file)
	}
	return ""
}

// newEngine creates an Engine from the loaded config and real implementations.
// If no config file exists, returns an engine with an empty default config.
func newEngine() (*engine.Engine, error) {
	p := bayPaths()
	moveRecord(p, time.Now())
	cfg, err := config.Load(p.ConfigFile)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			cfg = config.DefaultConfig()
		} else {
			return nil, fmt.Errorf("loading config: %w", err)
		}
	}
	errs := cfg.Validate()
	if len(errs) > 0 {
		for _, e := range errs {
			fmt.Fprintf(os.Stderr, "config warning: %s\n", e)
		}
	}

	host := newGuardedHost(newHost(), p.DataDir)
	t := dockPanes{Host: host, manifestFile: p.ManifestFile}
	g := guardedGit{Interface: gitpkg.NewReal(), guard: newGitGuard()}

	eng := engine.New(cfg, p.ConfigFile, p.ManifestFile, p.ArchiveFile, t, g)
	eng.BaysClosed = tellDocketBaysClosed
	eng.MayClose = host.guard.check
	eng.MayChangeGit = g.guard.check
	eng.Running = func() *running.List {
		list, _ := running.Newest(p.DataDir)
		return list
	}
	if !testing.Testing() {
		eng.RunningFresh = func() *running.List {
			list, _ := buildRunning(t, p.ManifestFile, time.Now(), time.Time{})
			return list
		}
	}
	eng.Losing = func(dockName, bayID, losses string) {
		fmt.Fprintf(os.Stderr, "Closing %s:%s loses: %s\n", dockName, bayID, losses)
	}
	eng.FolderLeft = func(dockName, bayID, path string, err error) {
		fmt.Fprintln(os.Stderr, folderLeftText(dockName+"/"+bayID, path, err))
	}
	if usesOwnState() {
		eng.Logins = loginChooser()
		eng.SharedMemory = quota.SharedMemory
	}
	if !testing.Testing() {
		eng.ItemCleanup = func(item string) (bool, error) {
			if !ownData(p.ManifestFile) {
				return false, errors.New("bay or docket uses other data than the user's own")
			}
			return itemMarkedInDocket(item)
		}
		eng.ItemOpen = itemOpenInDocket
	}
	if usesOwnState() || (!testing.Testing() && os.Getenv("DOCKET_STATE") != "") {
		eng.DocketState, _ = docket.StateDir()
		eng.ItemWork = itemWorkInDocket
	}
	return eng, nil
}

// folderLeft begins the line about a folder that a forced close left.
const folderLeft = "Not removed: "

// folderLeftText says where the folder of a closed bay still is, in one line.
func folderLeftText(ref, path string, err error) string {
	return fmt.Sprintf("%s%s, the folder of %s (%s)", folderLeft, path, ref, strings.Join(strings.Fields(err.Error()), " "))
}

// itemMarkedInDocket reports whether docket marked an item for cleanup when
// it was closed, to close its bays or to keep them. A docket with no items
// folder cannot be read. An item that docket does not have may be another
// docket's, and counts as marked.
func itemMarkedInDocket(item string) (bool, error) {
	stateDir, err := docket.StateDir()
	if err != nil {
		return false, err
	}
	if _, err := os.Stat(filepath.Join(stateDir, "items")); err != nil {
		return false, err
	}
	items, err := docket.LoadItems(stateDir)
	if err != nil {
		return false, err
	}
	i, ok := items[docket.Renamed(item, docket.Renames(items))]
	return !ok || i.Status == "closed" && i.Cleanup != "", nil
}

// itemOpenInDocket returns an error when docket has the item as closed and
// the bay's present item is another one. A docket that cannot be read
// refuses nothing.
func itemOpenInDocket(item, current string) error {
	stateDir, err := docket.StateDir()
	if err != nil {
		return nil
	}
	items, err := docket.LoadItems(stateDir)
	if err != nil {
		return nil
	}
	renames := docket.Renames(items)
	name := docket.Renamed(item, renames)
	if items[name].Status != "closed" || docket.Renamed(current, renames) == name {
		return nil
	}
	return fmt.Errorf("docket item %s is closed; reopen it first: docket reopen %s", name, name)
}

// tellDocketBaysClosed takes closed bays off the docket items that name
// them, in one docket command. It does nothing when docket is not installed. Docket's items name
// the bays of the user's own bay state, so it also does nothing in a test
// and when XDG_DATA_HOME points bay at other state.
// docketTimeout bounds how long closing a bay, or a key on a status page,
// waits for docket.
const docketTimeout = 10 * time.Second

func tellDocketBaysClosed(refs []string) {
	if !usesOwnState() {
		return
	}
	program, err := exec.LookPath("docket")
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), docketTimeout)
	defer cancel()
	_ = exec.CommandContext(ctx, program, append([]string{"gone", "bay"}, refs...)...).Run()
}

// usesOwnState reports whether bay runs on the user's own state, which is
// the state docket's items refer to: not in a test, and not with
// XDG_DATA_HOME set to another place.
func usesOwnState() bool {
	if testing.Testing() {
		return false
	}
	dir := os.Getenv("XDG_DATA_HOME")
	if dir == "" {
		return true
	}
	home, err := os.UserHomeDir()
	return err == nil && filepath.Clean(dir) == filepath.Join(home, ".local", "share")
}

const bayHelpTemplate = `Bay — bay management for tmux and git worktrees.

Quick start:
  bay new                 create a bay
  bay surface new shell   create a shell surface
  bay agent               launch dock's default agent
  bay home                focus/create dock checkout shell
  bay go [query]          jump to a bay
  bay surface go [query]  jump to a surface
  bay ls                  list bays in this dock
  bay tree                see everything
  bay close [id]          close a bay
  bay edit                open editor

Run 'bay help' for all commands, or 'bay help <command>' for details.
`

// NewRootCmd creates the root bay command.
func NewRootCmd(version string) *cobra.Command {
	cliVersion = version
	root := &cobra.Command{
		Use:           "bay",
		Short:         "Multi-session bay management for tmux and git worktrees",
		SilenceUsage:  true,
		SilenceErrors: true,
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Fprint(cmd.OutOrStdout(), bayHelpTemplate)
		},
	}
	root.PersistentFlags().StringVar(&cfgPath, "config", "", "config file path (default ~/.config/bay/config.toml)")

	// Define command groups
	root.AddGroup(
		&cobra.Group{ID: "bay", Title: "Bays:"},
		&cobra.Group{ID: "surface", Title: "Surfaces:"},
		&cobra.Group{ID: "navigation", Title: "Navigation:"},
		&cobra.Group{ID: "infra", Title: "Infrastructure:"},
		&cobra.Group{ID: "other", Title: "Other:"},
	)

	// Bay commands
	bayNewCmd := newBayNewCmd()
	bayNewCmd.GroupID = "bay"
	bayCloseCmd := newBayCloseCmd()
	bayCloseCmd.GroupID = "bay"
	bayCleanReviewCmd := newBayCleanReviewCmd()
	bayCleanReviewCmd.GroupID = "bay"
	bayTidyCmd := newBayTidyCmd()
	bayTidyCmd.GroupID = "bay"
	bayShowCmd := newBayShowCmd()
	bayShowCmd.GroupID = "bay"
	bayRenameCmd := newBayRenameCmd()
	bayRenameCmd.GroupID = "bay"
	bayDescribeCmd := newTopDescribeCmd()
	bayDescribeCmd.GroupID = "bay"
	spinoffCmd := newSpinoffCmd()
	spinoffCmd.GroupID = "bay"
	startCmd := newStartCmd()
	startCmd.GroupID = "bay"
	notesCmd := newNotesCmd()
	notesCmd.GroupID = "bay"
	bayItemCmd := newBayItemCmd()
	bayItemCmd.GroupID = "bay"
	bayRoleCmd := newBayRoleCmd()
	bayRoleCmd.GroupID = "bay"
	bayStateCmd := newBayStateCmd()
	bayStateCmd.GroupID = "bay"
	homeCmd := newHomeCmd()
	homeCmd.GroupID = "bay"
	bayLsCmd := newBayLsCmd()
	bayLsCmd.GroupID = "bay"
	prepareCmd := newPrepareCmd()
	prepareCmd.GroupID = "bay"
	bayGoCmd := newBayGoCmd()
	bayGoCmd.GroupID = "navigation"
	bayNextCmd := newBayNextCmd()
	bayNextCmd.GroupID = "navigation"
	bayPrevCmd := newBayPrevCmd()
	bayPrevCmd.GroupID = "navigation"

	// Surface commands (namespace + verbs + utility)
	surfaceCmd := newSurfaceCmd()
	surfaceCmd.GroupID = "surface"
	shellCmd := newShellCmd()
	shellCmd.GroupID = "surface"
	agentCmd := newAgentCmd()
	agentCmd.GroupID = "surface"
	editCmd := newEditCmd()
	editCmd.GroupID = "surface"
	topRestoreCmd := newTopRestoreCmd()
	topRestoreCmd.GroupID = "surface"

	// Navigation commands
	treeCmd := newTreeCmd()
	treeCmd.GroupID = "navigation"
	pwdCmd := newPwdCmd()
	pwdCmd.GroupID = "navigation"
	statusLineCmd := newStatusLineCmd()
	statusLineCmd.GroupID = "navigation"
	whoCmd := newWhoCmd()
	whoCmd.GroupID = "navigation"
	peersCmd := newPeersCmd()
	peersCmd.GroupID = "navigation"

	// Infrastructure commands
	dockCmd := newDockCmd()
	dockCmd.GroupID = "infra"
	setupCmd := newSetupCmd()
	setupCmd.GroupID = "infra"
	recoverCmd := newRecoverCmd()
	recoverCmd.GroupID = "infra"
	doctorCmd := newDoctorCmd()
	doctorCmd.GroupID = "infra"
	backupCmd := newBackupCmd()
	backupCmd.GroupID = "infra"
	runningCmd := newRunningCmd()
	runningCmd.GroupID = "infra"
	monitorCmd := newMonitorCmd()
	monitorCmd.GroupID = "infra"

	// Other commands.
	versionCmd := newVersionCmd(version)
	versionCmd.GroupID = "other"

	docketCmd := newDocketCmd()
	docketCmd.GroupID = "navigation"

	configCmd := newConfigCmd()
	configCmd.GroupID = "infra"
	prepareWorkerCmd := newPrepareWorkerCmd()
	describeWorkerCmd := newDescribeWorkerCmd()
	carryOnWorkerCmd := newCarryOnWorkerCmd()
	attendWorkerCmd := newAttendWorkerCmd()

	root.AddCommand(
		bayNewCmd,
		bayCloseCmd,
		bayCleanReviewCmd,
		bayTidyCmd,
		bayShowCmd,
		bayRenameCmd,
		bayDescribeCmd,
		spinoffCmd,
		startCmd,
		notesCmd,
		bayItemCmd,
		bayRoleCmd,
		bayStateCmd,
		homeCmd,
		bayLsCmd,
		prepareCmd,
		bayGoCmd,
		bayNextCmd,
		bayPrevCmd,
		surfaceCmd,
		shellCmd,
		agentCmd,
		editCmd,
		topRestoreCmd,
		treeCmd,
		pwdCmd,
		statusLineCmd,
		whoCmd,
		peersCmd,
		docketCmd,
		dockCmd,
		configCmd,
		setupCmd,
		recoverCmd,
		backupCmd,
		newQuotaCmd(),
		runningCmd,
		doctorCmd,
		monitorCmd,
		versionCmd,
		newPaletteCmd(),    // hidden, for M-p keybinding
		newItemPopupCmd(),  // hidden, for Option+c in the docket view
		newAgentPopupCmd(), // hidden, for Option+o in the docket view
		prepareWorkerCmd,
		describeWorkerCmd,
		carryOnWorkerCmd,
		attendWorkerCmd,
		newHeadlessRunnerCmd(),
	)

	agentGuideCmd := newAgentGuideCmd()
	agentGuideCmd.GroupID = "other"
	root.AddCommand(agentGuideCmd)

	RegisterCompletion(root)

	// Auto-start the background monitor on every command unless the
	// command (or one of its ancestors) opts out via the no-autostart
	// annotation. See monitor_autostart.go.
	installMonitorAutostart(root)

	return root
}
