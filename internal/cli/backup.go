package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/commonfabric/bay/internal/backup"
	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/spf13/cobra"
)

func newBackupCmd() *cobra.Command {
	var scheduled, dryRun bool
	cmd := &cobra.Command{
		Use:   "backup",
		Short: "Copy bay's state to an encrypted repository",
		Long: `Copy bay's state to the restic repository that [backup] in the config
names. The copy holds bay's config and data folders, docket's state, the
agent conversations of open bays, and each open bay's work that no remote
holds: its commits on no remote and the changes to its files. Files that
git ignores are left out.

The monitor makes a copy every interval_minutes (default 60) once a
repository is configured. ` + "`bay backup restore`" + ` puts a copy back on another machine.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if dryRun {
				return runBackupDryRun(cmd.Context(), cmd.OutOrStdout())
			}
			return runBackup(cmd.Context(), cmd.OutOrStdout(), scheduled)
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "record each bay's work and list what a copy would hold, without copying it")
	cmd.Flags().BoolVar(&scheduled, "scheduled", false, "run as the monitor's hourly copy: at low priority, printing nothing")
	_ = cmd.Flags().MarkHidden("scheduled")
	cmd.AddCommand(newBackupInitCmd(), newBackupStatusCmd(), newBackupRestoreCmd())
	return cmd
}

func newBackupInitCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Make the repository that [backup] names",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			r, _, err := configuredRestic(cmd.OutOrStdout(), cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			return r.Init(cmd.Context())
		},
	}
}

func newBackupStatusCmd() *cobra.Command {
	var snapshots bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show when copies were last made",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			r, cfg, err := configuredRestic(nil, cmd.ErrOrStderr())
			if err != nil {
				return err
			}
			p := bayPaths()
			st, err := backup.ReadStatus(p.DataDir)
			if err != nil {
				return err
			}
			printBackupStatus(out, cfg, st, time.Now())
			if !snapshots {
				return nil
			}
			snaps, err := r.Snapshots(cmd.Context())
			if err != nil {
				return err
			}
			for _, s := range snaps {
				fmt.Fprintf(out, "%s  %s  %s\n", s.ShortID, s.Time, s.Hostname)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&snapshots, "snapshots", false, "also list the copies in the repository")
	return cmd
}

func printBackupStatus(out io.Writer, cfg config.BackupConfig, st backup.Status, now time.Time) {
	fmt.Fprintf(out, "Repository: %s\n", cfg.Repository)
	fmt.Fprintf(out, "Interval:   %s\n", cfg.EffectiveInterval())
	if st.LastSuccess.IsZero() {
		fmt.Fprintln(out, "Last copy:  none")
	} else {
		fmt.Fprintf(out, "Last copy:  %s (%s ago), snapshot %s, %d bays\n", st.LastSuccess.Local().Format(time.DateTime), now.Sub(st.LastSuccess).Round(time.Minute), st.LastSnapshot, st.Bays)
	}
	if st.LastError != "" {
		fmt.Fprintf(out, "Last error: %s (%s)\n", st.LastError, st.LastAttempt.Local().Format(time.DateTime))
	}
	for _, w := range st.Warnings {
		fmt.Fprintf(out, "Warning:    %s\n", w)
	}
}

// configuredRestic returns the restic of the repository that the config
// names.
func configuredRestic(stdout, stderr io.Writer) (backup.Restic, config.BackupConfig, error) {
	cfg, err := loadBackupConfig()
	if err != nil {
		return backup.Restic{}, cfg, err
	}
	if !cfg.Enabled() {
		return backup.Restic{}, cfg, errors.New("no backup repository is configured: set repository and password_command under [backup] in bay's config")
	}
	return resticFor(cfg, stdout, stderr), cfg, nil
}

func resticFor(cfg config.BackupConfig, stdout, stderr io.Writer) backup.Restic {
	return backup.Restic{
		Program:         cfg.EffectiveRestic(),
		Repository:      cfg.Repository,
		PasswordCommand: cfg.PasswordCommand,
		Env:             cfg.Env,
		Stdout:          stdout,
		Stderr:          stderr,
	}
}

func loadBackupConfig() (config.BackupConfig, error) {
	cfg, err := config.Load(bayPaths().ConfigFile)
	if errors.Is(err, os.ErrNotExist) {
		return config.BackupConfig{}, nil
	}
	if err != nil {
		return config.BackupConfig{}, fmt.Errorf("loading config: %w", err)
	}
	return cfg.Backup, nil
}

// backupSource says what a copy of this machine's state holds.
func backupSource(cfg config.BackupConfig) (backup.Source, error) {
	p := bayPaths()
	m, err := manifest.Load(p.ManifestFile)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return backup.Source{}, fmt.Errorf("loading bay's record: %w", err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return backup.Source{}, err
	}
	docketDir, err := docket.StateDir()
	if err != nil {
		return backup.Source{}, fmt.Errorf("finding docket's state folder: %w", err)
	}
	paths := make([]string, len(cfg.Paths))
	for i, path := range cfg.Paths {
		paths[i] = config.ExpandPath(path)
	}
	return backup.Source{
		Manifest:     m,
		ManifestFile: p.ManifestFile,
		ConfigDir:    filepath.Dir(p.ConfigFile),
		DataDir:      p.DataDir,
		DocketDir:    docketDir,
		Paths:        paths,
		Home:         home,
	}, nil
}

// errHeld reports that the gate command held a scheduled copy.
var errHeld = errors.New("the gate command held the copy")

func runBackup(ctx context.Context, out io.Writer, scheduled bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	dataDir := bayPaths().DataDir
	cfg, err := loadBackupConfig()
	if err == nil && !cfg.Enabled() {
		if scheduled {
			return nil
		}
		return errors.New("no backup repository is configured: set repository and password_command under [backup] in bay's config")
	}
	if scheduled {
		// The copy reads every open bay's files. It gives way to the
		// programs in use.
		_ = syscall.Setpriority(syscall.PRIO_PROCESS, 0, 10)
		out = io.Discard
		if err == nil {
			if err = gate(ctx, cfg.Gate); errors.Is(err, errHeld) {
				// The monitor tries again at its next round.
				return recordHeld(dataDir, cfg, time.Now())
			}
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, cfg.EffectiveTimeout())
		defer cancel()
	}

	now := time.Now()
	st, _ := backup.ReadStatus(dataDir)
	st.LastAttempt = now
	st.HeldSince = time.Time{}
	_ = backup.WriteStatus(dataDir, st)

	var res backup.Result
	if err == nil {
		res, err = makeBackup(ctx, cfg, scheduled)
	}
	if errors.Is(err, backup.ErrBusy) {
		fmt.Fprintln(out, "Another backup is running.")
		return nil
	}
	st.Warnings = res.Warnings
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			err = fmt.Errorf("stopped after %s: %w", cfg.EffectiveTimeout(), err)
		}
		st.LastError = err.Error()
		if scheduled {
			st.AlertID = raiseBackupAlert(st.AlertID, "bay backup failed: "+st.LastError+" (run `bay backup` to see it)")
		}
		_ = backup.WriteStatus(dataDir, st)
		return err
	}
	st.LastError = ""
	st.LastSuccess = time.Now()
	st.LastSnapshot = res.Snapshot
	st.Bays = len(res.Work)
	if st.AlertID != "" {
		clearBackupAlert(st.AlertID)
		st.AlertID = ""
	}
	if st.PruneDue(now) {
		r := resticFor(cfg, nil, nil)
		r.Background = scheduled
		if err := r.Forget(ctx); err != nil {
			st.Warnings = append(st.Warnings, fmt.Sprintf("dropping old copies: %v", err))
		} else {
			st.LastPrune = now
		}
	}
	if err := backup.WriteStatus(dataDir, st); err != nil {
		return err
	}

	commits, changed := 0, 0
	for _, w := range res.Work {
		if w.Commits > 0 {
			commits++
		}
		if w.Changed {
			changed++
		}
	}
	fmt.Fprintf(out, "Copied snapshot %s: %d bays (%d with commits not on their origin's default branch, %d with changed files), %d paths.\n", res.Snapshot, len(res.Work), commits, changed, len(res.Paths))
	for _, w := range st.Warnings {
		fmt.Fprintf(out, "warning: %s\n", w)
	}
	return nil
}

// makeBackup makes a copy in the repository cfg names.
func makeBackup(ctx context.Context, cfg config.BackupConfig, scheduled bool) (backup.Result, error) {
	src, err := backupSource(cfg)
	if err != nil {
		return backup.Result{}, err
	}
	r := resticFor(cfg, nil, nil)
	r.Background = scheduled
	return backup.Run(ctx, r, src)
}

// gate runs the gate command, if one is configured. It returns errHeld
// when the command exits other than 0.
func gate(ctx context.Context, command []string) error {
	if len(command) == 0 {
		return nil
	}
	err := exec.CommandContext(ctx, command[0], command[1:]...).Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return errHeld
	}
	if err != nil {
		return fmt.Errorf("running the gate command %s: %w", command[0], err)
	}
	return nil
}

// recordHeld records that the gate command held a scheduled copy at now.
// Once no copy has been made for three intervals, it raises a docket
// alert, as a failure does.
func recordHeld(dataDir string, cfg config.BackupConfig, now time.Time) error {
	st, _ := backup.ReadStatus(dataDir)
	if st.HeldSince.IsZero() {
		st.HeldSince = now
	}
	st.LastHeld = now
	if heldTooLong(st, cfg.EffectiveInterval(), now) {
		st.AlertID = raiseBackupAlert(st.AlertID, fmt.Sprintf("bay backup: the gate command has held every copy since %s; the last copy was made %s", st.HeldSince.Local().Format(time.DateTime), lastCopyText(st)))
	}
	return backup.WriteStatus(dataDir, st)
}

// heldTooLong reports whether the gate command has held copies while no
// copy was made for three intervals.
func heldTooLong(st backup.Status, interval time.Duration, now time.Time) bool {
	if st.HeldSince.IsZero() {
		return false
	}
	since := st.LastSuccess
	if since.IsZero() || st.HeldSince.Before(since) {
		since = st.HeldSince
	}
	return now.Sub(since) > 3*interval
}

func lastCopyText(st backup.Status) string {
	if st.LastSuccess.IsZero() {
		return "never"
	}
	return "at " + st.LastSuccess.Local().Format(time.DateTime)
}

// docketRun runs docket, and alertsOn reports whether bay raises docket
// alerts; tests replace both.
var (
	docketRun = runDocket
	alertsOn  = usesOwnState
)

// raiseBackupAlert raises a docket alert with text, unless the alert that
// id names is still open, and returns the ID of the alert that is open.
// An alert cleared by hand is raised again at the next failure.
func raiseBackupAlert(id, text string) string {
	if !alertsOn() {
		return id
	}
	if id != "" && alertOpen(id) {
		return id
	}
	newID, err := docketRun("alert", text)
	if err != nil {
		return ""
	}
	return newID
}

// alertOpen reports whether the desk's alert id is still open. When
// docket cannot say, the alert is taken to be open.
func alertOpen(id string) bool {
	out, err := docketRun("ids", docket.RootItem, "alerts")
	if err != nil {
		return true
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, id+":") {
			return true
		}
	}
	return false
}

// clearBackupAlert clears the alert raiseBackupAlert raised.
func clearBackupAlert(id string) {
	if alertsOn() {
		_, _ = docketRun("clear", id, "bay backup made a copy")
	}
}

func runBackupDryRun(ctx context.Context, out io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg, err := loadBackupConfig()
	if err != nil {
		return err
	}
	src, err := backupSource(cfg)
	if err != nil {
		return err
	}
	res, err := backup.DryRun(ctx, src)
	if err != nil {
		return err
	}
	for _, w := range res.Work {
		fmt.Fprintf(out, "bay %-8s %-10s %d commits not on origin's default branch, changed files: %t\n", w.Bay, w.Dock, w.Commits, w.Changed)
	}
	fmt.Fprintln(out, "\nPaths:")
	for _, p := range res.Paths {
		fmt.Fprintf(out, "  %s\n", p)
	}
	for _, w := range res.Warnings {
		fmt.Fprintf(out, "warning: %s\n", w)
	}
	return nil
}

func newBackupRestoreCmd() *cobra.Command {
	var repository, passwordCommand, snapshot string
	var force bool
	cmd := &cobra.Command{
		Use:   "restore",
		Short: "Put a copy made by bay backup back on this machine",
		// The monitor would make scheduled copies, and write bay's record,
		// while the restore puts both back. `bay recover` starts it.
		Annotations: map[string]string{noMonitorAutostartAnnotation: "true"},
		Long: `Put a copy made by ` + "`bay backup`" + ` back on this machine: bay's config
and data folders, docket's state and the agent conversations, at the
paths they were copied from. Then make each open bay's checkout again:
clone the dock's repository if it is missing, add the bay's worktree at
the commit it was at, and put back its commits on no remote and its
changed files. A checkout that is already there is left as it is.

The machine must have the same home folder as the one the copy was made
on. On a new machine, name the repository with --repository and
--password-command rather than writing bay's config first. Run
` + "`bay recover`" + ` afterwards to make the tmux windows and resume the agents.

Refuses, unless --force, when bay already has open bays here, or when a
file here that the copy would write over changed after the copy was made.
Exits with an error when a bay's checkout could not be made again.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadBackupConfig()
			if err != nil {
				return err
			}
			if repository != "" {
				cfg.Repository = repository
			}
			if passwordCommand != "" {
				cfg.PasswordCommand = passwordCommand
			}
			if !cfg.Enabled() {
				return errors.New("name the repository with --repository, or under [backup] in bay's config")
			}
			return runRestore(cmd.Context(), cmd.OutOrStdout(), cmd.ErrOrStderr(), cfg, snapshot, force)
		},
	}
	cmd.Flags().StringVar(&repository, "repository", "", "restic repository to restore from (default: [backup] repository)")
	cmd.Flags().StringVar(&passwordCommand, "password-command", "", "command that prints the repository's password (default: [backup] password_command)")
	cmd.Flags().StringVar(&snapshot, "snapshot", "", "snapshot to restore (default: the latest)")
	cmd.Flags().BoolVar(&force, "force", false, "restore over open bays and newer files on this machine: bay's state, docket's state, the config and the conversations")
	return cmd
}

func runRestore(ctx context.Context, out, errOut io.Writer, cfg config.BackupConfig, snapshot string, force bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	p := bayPaths()
	if !force {
		if m, err := manifest.Load(p.ManifestFile); err == nil && openBays(m) > 0 {
			return fmt.Errorf("bay already has %d open bays on this machine; restoring would write over its record (use --force to do it anyway)", openBays(m))
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	r := resticFor(cfg, out, errOut)
	res, err := backup.Restore(ctx, r, backup.RestoreTarget{DataDir: p.DataDir, Home: home, Snapshot: snapshot, Force: force})
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Restored copy %s, made on %s at %s.\n", res.Snapshot.ShortID, res.Index.Host, res.Index.Made)
	for _, d := range res.Cloned {
		fmt.Fprintf(out, "Cloned dock %s.\n", d)
	}
	for _, w := range res.Restored {
		fmt.Fprintf(out, "Made bay %s in dock %s at %s.\n", w.Bay, w.Dock, w.Path)
	}
	for _, w := range res.Present {
		fmt.Fprintf(out, "Left bay %s in dock %s as it is: %s was already there, and may not match the copy.\n", w.Bay, w.Dock, w.Path)
	}
	for _, w := range res.Warnings {
		fmt.Fprintf(errOut, "warning: %s\n", w)
	}
	// The record says what the prepare steps did on the other machine. The
	// new checkouts have not had them run.
	if err := manifest.LockedUpdate(p.ManifestFile, func(m *manifest.Manifest) error {
		for _, w := range res.Restored {
			if d := m.FindDock(w.Dock); d != nil {
				if b := d.FindBayByID(w.Bay); b != nil {
					b.Prepare = []manifest.PrepareStep{}
				}
			}
		}
		return nil
	}); err != nil {
		fmt.Fprintf(errOut, "warning: clearing the record of prepare steps: %v\n", err)
	} else if eng, err := newEngine(); err == nil {
		for _, w := range res.Restored {
			if err := eng.DispatchPrepareWorker(w.Dock, w.Bay); err != nil {
				fmt.Fprintf(errOut, "warning: bay %s: starting its prepare steps: %v\n", w.Bay, err)
			}
		}
	}
	fmt.Fprintln(out, "\nRun `bay recover` to make the tmux windows and resume the agents.")
	if res.Failed > 0 {
		return fmt.Errorf("%d of %d bays could not be made again; the warnings above say why", res.Failed, len(res.Index.Work))
	}
	return nil
}

func openBays(m *manifest.Manifest) int {
	n := 0
	for _, d := range m.Docks {
		n += len(d.Bays)
	}
	return n
}
