package tmux

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// Real implements Interface by executing tmux commands.
type Real struct{}

// NewReal creates a new Real tmux implementation.
func NewReal() *Real {
	return &Real{}
}

// timeout bounds each command that tmux answers at once. A var so that tests can set it.
var timeout = 20 * time.Second

// CommandLine returns the arguments that give tmux the commands, to run in
// turn. tmux ends a command at an argument whose last character is ";", and
// reads "\;" there as a ";". So a ";" goes between the commands, and one that
// ends an argument is written "\;".
func CommandLine(commands ...[]string) []string {
	var line []string
	for k, command := range commands {
		if k > 0 {
			line = append(line, ";")
		}
		for _, arg := range command {
			if before, ok := strings.CutSuffix(arg, ";"); ok {
				arg = before + `\;`
			}
			line = append(line, arg)
		}
	}
	return line
}

// command is exec.Command for tmux, given a line as CommandLine writes it. A
// question to tmux is stopped when it takes longer than timeout, and so is a
// command that makes, names or marks a session or a window, which can run
// under a lock of bay's record. A command that may wait for the person, such
// as a popup, is not bounded. A bounded command runs in its own process
// group, so that closing the terminal of the program that asks does not end
// it.
func command(line ...string) *exec.Cmd {
	bounded := strings.HasPrefix(line[0], "list-") || strings.HasPrefix(line[0], "show") ||
		slices.Contains([]string{"has-session", "kill-window", "new-session", "rename-window", "set-option"}, line[0]) ||
		(line[0] == "display-message" && slices.Contains(line, "-p"))
	if !bounded {
		return exec.Command("tmux", line...)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	context.AfterFunc(ctx, cancel)
	cmd := exec.CommandContext(ctx, "tmux", line...)
	cmd.WaitDelay = time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd
}

// run runs one tmux command and returns what it printed.
func run(args ...string) (string, error) {
	return runLine(CommandLine(args)...)
}

// runLine is run for a line as CommandLine writes it.
func runLine(line ...string) (string, error) {
	cmd := command(line...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("tmux %s: %w (%s)", strings.Join(line, " "), err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func runSilent(args ...string) error {
	_, err := run(args...)
	return err
}

// --- Sessions ---

// exactSession returns a tmux target that matches the session name
// exactly. Without the "=" prefix, tmux prefix-matches: "-t loom"
// would match a session named "loom-old".
func exactSession(name string) string {
	return "=" + name
}

func (r *Real) HasSession(name string) (bool, error) {
	cmd := command(CommandLine([]string{"has-session", "-t", exactSession(name)})...)
	err := cmd.Run()
	if err != nil {
		// tmux returns exit code 1 if the session does not exist; that is not an error for us.
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
			return false, nil
		}
		return false, fmt.Errorf("tmux has-session -t %s: %w", name, err)
	}
	return true, nil
}

func (r *Real) NewSession(name string) error {
	return runSilent("new-session", "-d", "-s", name)
}

// KillSession kills a session and its windows. A window of the session
// that is also linked into another session is killed there too. When
// the calling process runs in one of the windows, that window is killed
// last, because killing it ends the process.
func (r *Real) KillSession(name string) error {
	if out, err := run("list-windows", "-t", exactSession(name), "-F", "#{window_id}"); err == nil {
		for _, id := range ownWindowLast(strings.Fields(out)) {
			_ = runSilent("kill-window", "-t", sessionWindow(name, id))
		}
	}
	// Killing the session's last window ends the session.
	if ok, _ := r.HasSession(name); !ok {
		return nil
	}
	return runSilent("kill-session", "-t", exactSession(name))
}

// ownWindowID returns the id of the window whose pane runs this process,
// or "" when the process does not run in a tmux pane.
func ownWindowID() string {
	pane := os.Getenv("TMUX_PANE")
	if pane == "" || os.Getenv("TMUX") == "" {
		return ""
	}
	out, err := run("display-message", "-t", pane, "-p", "#{window_id}")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

func (r *Real) RenameSession(oldName string, newName string) error {
	return runSilent("rename-session", "-t", exactSession(oldName), newName)
}

// resolveSessionTarget returns a tmux $session_id suitable for use
// with set-option and show-options. Those commands ignore the "=name"
// exact-match prefix that other tmux commands respect (verified on
// tmux 3.6a), so a bare name target like "loom" would prefix-match a
// sibling "loom-old" and silently write to the wrong session. The
// $session_id format ($1, $2, ...) is unambiguous.
//
// Returns "" with nil error when no session of that name exists; the
// option callers map that to "no marker" semantics.
// noServer reports whether err is tmux finding no server to ask.
func noServer(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "no server running") || strings.Contains(msg, "error connecting to") ||
		strings.Contains(msg, "server exited unexpectedly") || strings.Contains(msg, "no sessions")
}

func resolveSessionTarget(name string) (string, error) {
	out, err := run("list-sessions", "-F", "#{session_id}\t#{session_name}")
	if err != nil {
		// No server / no sessions — propagate as "not found."
		if noServer(err) {
			return "", nil
		}
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) == 2 && parts[1] == name {
			return parts[0], nil
		}
	}
	return "", nil
}

func (r *Real) SetSessionOption(session string, option string, value string) error {
	target, err := resolveSessionTarget(session)
	if err != nil {
		return fmt.Errorf("resolving session %q: %w", session, err)
	}
	if target == "" {
		return fmt.Errorf("session %q not found", session)
	}
	return runSilent("set-option", "-t", target, option, value)
}

// GetSessionOption reads an option of a session. An option that is not
// set, and a session or server that does not exist, read as "". An error
// is tmux not answering.
func (r *Real) GetSessionOption(session string, option string) (string, error) {
	target, err := resolveSessionTarget(session)
	if err != nil {
		return "", err
	}
	if target == "" {
		return "", nil
	}
	// -q: an option that is not set is read as empty. An error is then
	// tmux not answering, or the session going while it was read.
	out, err := run("show-options", "-q", "-t", target, "-v", option)
	if err != nil {
		if strings.Contains(err.Error(), "can't find session") || noServer(err) {
			return "", nil
		}
		return "", err
	}
	return out, nil
}

func (r *Real) ServerRunning() (bool, error) {
	_, err := run("list-sessions", "-F", "#{session_id}")
	if err == nil {
		return true, nil
	}
	if noServer(err) {
		return false, nil
	}
	return false, err
}

func (r *Real) ServerVariable(name string) (string, error) {
	out, err := run("show-environment", "-g", name)
	if err != nil {
		if strings.Contains(err.Error(), "unknown variable") {
			return "", nil
		}
		return "", err
	}
	// A variable that is marked for removal is shown as "-NAME".
	value, _ := strings.CutPrefix(out, name+"=")
	if value == out {
		return "", nil
	}
	return value, nil
}

func (r *Real) ListSessions() ([]Session, error) {
	out, err := run("list-sessions", "-F", "#{session_name}")
	if err != nil {
		// If no server is running, treat as empty list.
		if strings.Contains(err.Error(), "no server running") || strings.Contains(err.Error(), "no current") {
			return nil, nil
		}
		return nil, err
	}
	if out == "" {
		return nil, nil
	}
	var sessions []Session
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			sessions = append(sessions, Session{Name: line})
		}
	}
	return sessions, nil
}

// --- Windows ---

func (r *Real) NewWindow(session string, name string, cwd string) (string, error) {
	out, err := run("new-window", "-a", "-t", exactSession(session), "-n", name, "-c", folderText(cwd), "-P", "-F", "#{window_id}")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func (r *Real) NewWindowInBackground(session string, name string, cwd string) (string, error) {
	out, err := run("new-window", "-d", "-a", "-t", exactSession(session), "-n", name, "-c", folderText(cwd), "-P", "-F", "#{window_id}")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func (r *Real) KillWindow(windowID string) error {
	return runSilent("kill-window", "-t", windowID)
}

func (r *Real) RenameWindow(windowID string, name string) error {
	return runSilent("rename-window", "-t", windowID, name)
}

func (r *Real) SetWindowOption(windowID string, option string, value string) error {
	return runSilent("set-option", "-w", "-t", windowID, option, value)
}

func (r *Real) UnsetWindowOption(windowID string, option string) error {
	return runSilent("set-option", "-w", "-u", "-t", windowID, option)
}

func (r *Real) GetWindowOption(windowID string, option string) (string, error) {
	out, err := run("show-options", "-w", "-t", windowID, "-v", option)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func (r *Real) WaitingOrBellWindowIDs(session string) (map[string]bool, error) {
	windows, _, err := waitingOrBell(session)
	return windows, err
}

func (r *Real) WaitingOrBellPaneIDs(session string) (map[string]bool, error) {
	_, panes, err := waitingOrBell(session)
	return panes, err
}

// waitingOrBell returns the windows and the panes of the session that wait
// for user attention, as WaitingOrBellWindowIDs and WaitingOrBellPaneIDs
// describe them. In a pane's format, tmux reads @bay-waiting from the pane
// and, when the pane has none, from its window.
func waitingOrBell(session string) (windows, panes map[string]bool, err error) {
	out, err := run("list-panes", "-s", "-t", exactSession(session), "-F", "#{window_id}\t#{pane_id}\t#{@bay-waiting}\t#{window_bell_flag}")
	if err != nil {
		return nil, nil, err
	}
	windows, panes = map[string]bool{}, map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		parts := strings.Split(strings.TrimRight(line, "\r"), "\t")
		if len(parts) == 4 && (parts[2] == "1" || parts[3] == "1") {
			windows[parts[0]] = true
			panes[parts[1]] = true
		}
	}
	return windows, panes, nil
}

func (r *Real) ListWindows(session string) ([]Window, error) {
	out, err := run("list-windows", "-t", exactSession(session), "-F", "#{window_id}\t#{window_name}\t#{window_index}")
	if err != nil {
		return nil, err
	}
	if out == "" {
		return nil, nil
	}
	var windows []Window
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) != 3 {
			return nil, fmt.Errorf("unexpected list-windows output: %q", line)
		}
		idx, err := strconv.Atoi(parts[2])
		if err != nil {
			return nil, fmt.Errorf("parsing window index %q: %w", parts[2], err)
		}
		windows = append(windows, Window{
			ID:    parts[0],
			Name:  parts[1],
			Index: idx,
		})
	}
	return windows, nil
}

func (r *Real) WindowExists(windowID string) (bool, error) {
	cmd := command("list-windows", "-t", windowID, "-F", "#{window_id}")
	err := cmd.Run()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
			return false, nil
		}
		return false, fmt.Errorf("tmux list-windows -t %s: %w", windowID, err)
	}
	return true, nil
}

func (r *Real) FindWindowByName(session string, name string) (string, error) {
	windows, err := r.ListWindows(session)
	if err != nil {
		return "", err
	}
	for _, w := range windows {
		if w.Name == name {
			return w.ID, nil
		}
	}
	return "", fmt.Errorf("window %q not found in session %q", name, session)
}

// sessionWindow returns a tmux target for a window in one session. A bare
// window id resolves to whichever session holding the window was used last.
func sessionWindow(session, window string) string {
	return exactSession(session) + ":" + window
}

func (r *Real) SelectWindow(session, windowID string) error {
	return runSilent("select-window", "-t", sessionWindow(session, windowID))
}

// --- Panes ---

func (r *Real) SelectPane(paneID string) error {
	return runSilent("select-pane", "-t", paneID)
}

func (r *Real) SplitWindow(targetID string, dir string, cwd string, before bool) (string, error) {
	out, err := run(splitWindowArgs(targetID, dir, cwd, before, false)...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// splitWindowArgs is the split-window command that prints the new pane's ID.
// background leaves the window's active pane as it is.
func splitWindowArgs(targetID string, dir string, cwd string, before, background bool) []string {
	flag := "-v"
	if dir == "h" {
		flag = "-h"
	}
	args := []string{"split-window"}
	if background {
		args = append(args, "-d")
	}
	if before {
		args = append(args, "-fb")
	}
	return append(args, "-t", targetID, flag, "-c", folderText(cwd), "-P", "-F", "#{pane_id}")
}

func (r *Real) KillPane(paneID string) error {
	return runSilent("kill-pane", "-t", paneID)
}

func (r *Real) SendKeys(paneID string, keys string) error {
	return runSilent("send-keys", "-t", paneID, keys, "Enter")
}

func (r *Real) CapturePane(paneID string, lines int) (string, error) {
	out, err := run("capture-pane", "-t", paneID, "-p", "-S", fmt.Sprintf("-%d", lines))
	if err != nil {
		return "", err
	}
	return out, nil
}

// capturesPerCommand bounds the panes read by one tmux command. tmux refuses
// a command of more than 1000 arguments or 16 KB, and CapturePanes uses 11
// arguments and about 100 bytes for a pane.
const capturesPerCommand = 80

func (r *Real) CapturePanes(paneIDs []string, lines int) (map[string]string, error) {
	content := make(map[string]string, len(paneIDs))
	for len(paneIDs) > 0 {
		batch := paneIDs[:min(len(paneIDs), capturesPerCommand)]
		format, end := captureEnd()
		var commands [][]string
		for _, id := range batch {
			commands = append(commands,
				[]string{"capture-pane", "-t", id, "-p", "-S", fmt.Sprintf("-%d", lines)},
				[]string{"display-message", "-p", format})
		}
		cmd := command(CommandLine(commands...)...)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		captures := strings.Split(string(out), end+"\n")
		read := min(len(captures)-1, len(batch))
		for i := range read {
			content[batch[i]] = strings.TrimSpace(captures[i])
		}
		if read < len(batch) {
			// tmux runs no command after one that fails.
			if !strings.Contains(stderr.String(), "can't find pane") {
				return content, fmt.Errorf("tmux capture-pane -t %s: %w (%s)", batch[read], errors.Join(err, errCutShort), strings.TrimSpace(stderr.String()))
			}
			read++
		}
		paneIDs = paneIDs[read:]
	}
	return content, nil
}

// captureEnd makes the text that ends each capture, and the tmux format that
// prints it. The two differ, so a pane that shows the command lines of
// running programs, this tmux command among them, does not show the text.
func captureEnd() (format, text string) {
	id := rand.Text()
	return "bay-capture-end##" + id, "bay-capture-end#" + id
}

var errCutShort = errors.New("the output is not whole")

func (r *Real) RespawnPane(paneID string, cwd string, command string, env []string) error {
	// -k kills the pane's process if still alive before respawning.
	// Without -k, respawn-pane fails on live panes with "pane still active".
	args := []string{"respawn-pane", "-k", "-t", paneID, "-c", folderText(cwd)}
	for _, kv := range env {
		args = append(args, "-e", kv)
	}
	if command != "" {
		args = append(args, command)
	}
	out, err := exec.Command("tmux", CommandLine(args)...).CombinedOutput()
	return respawnError(out, err)
}

// respawnError returns the error of a respawn that ended with err and printed
// out. It leaves out the command, which can hold an agent's long first
// instruction.
func respawnError(out []byte, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("tmux respawn-pane: %w (%s)", err, strings.TrimSpace(string(out)))
}

func (r *Real) SetPaneOption(paneID string, option string, value string) error {
	return runSilent("set-option", "-p", "-t", paneID, option, value)
}

func (r *Real) GetPaneOption(paneID string, option string) (string, error) {
	return run("show-options", "-pqv", "-t", paneID, option)
}

func (r *Real) PaneCommand(paneID string) (string, error) {
	out, err := run("display-message", "-p", "-t", paneID, "#{pane_id}\t#{pane_current_command}")
	if err != nil {
		return "", err
	}
	id, command, _ := strings.Cut(strings.TrimSpace(out), "\t")
	if id != paneID { // a missing pane answers with no ID
		return "", fmt.Errorf("pane %q not found", paneID)
	}
	return command, nil
}

func (r *Real) ListPanes(windowID string) ([]Pane, error) {
	out, err := run("list-panes", "-t", windowID, "-F", "#{pane_id}\t#{pane_pid}\t#{pane_active}\t#{pane_dead}\t#{pane_start_path}")
	if err != nil {
		return nil, err
	}
	if out == "" {
		return nil, nil
	}
	var panes []Pane
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		// The last pane's path is missing with its tab when it is empty,
		// because run trims its output.
		parts := strings.SplitN(line, "\t", 5)
		if len(parts) == 4 {
			parts = append(parts, "")
		}
		if len(parts) != 5 {
			return nil, fmt.Errorf("unexpected list-panes output: %q", line)
		}
		pid, err := strconv.Atoi(parts[1])
		if err != nil {
			return nil, fmt.Errorf("parsing pane PID %q: %w", parts[1], err)
		}
		panes = append(panes, Pane{
			ID:        parts[0],
			PID:       pid,
			Active:    parts[2] == "1",
			Dead:      parts[3] == "1",
			StartPath: parts[4],
		})
	}
	return panes, nil
}

func (r *Real) ListAllPanes() ([]Pane, error) {
	out, err := run("list-panes", "-a", "-F", "#{pane_id} #{window_id} #{pane_dead}")
	if err != nil {
		return nil, err
	}
	var panes []Pane
	for line := range strings.SplitSeq(out, "\n") {
		parts := strings.Fields(line)
		if len(parts) != 3 {
			return nil, fmt.Errorf("unexpected list-panes output: %q", line)
		}
		panes = append(panes, Pane{ID: parts[0], WindowID: parts[1], Dead: parts[2] == "1"})
	}
	return panes, nil
}

// paneRowFormat separates fields with a tab, which tmux does not allow in
// a session or window name.
const paneRowFormat = "#{session_name}\t#{window_id}\t#{window_name}\t#{window_layout}\t#{pane_id}\t#{pane_pid}\t#{pane_dead}\t#{" + SessionIDOption + "}\t#{pane_current_path}"

func (r *Real) ListPaneRows() ([]PaneRow, error) {
	// -u: in a locale that is not UTF-8, tmux otherwise prints "_" for each
	// character of a name outside ASCII.
	cmd := command("list-panes", "-a", "-F", paneRowFormat)
	cmd.Args = slices.Insert(cmd.Args, 1, "-u")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("tmux list-panes: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return parsePaneRows(strings.TrimSpace(string(out)))
}

func (r *Real) ServerStarted() (time.Time, error) {
	out, err := run("list-sessions", "-F", "#{start_time}")
	if err != nil {
		return time.Time{}, err
	}
	first, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	secs, err := strconv.ParseInt(first, 10, 64)
	if err != nil {
		return time.Time{}, fmt.Errorf("tmux start time %q: %w", first, err)
	}
	return time.Unix(secs, 0), nil
}

// parsePaneRows parses list-panes output in paneRowFormat.
func parsePaneRows(out string) ([]PaneRow, error) {
	var rows []PaneRow
	for line := range strings.SplitSeq(out, "\n") {
		if line == "" {
			continue
		}
		f := strings.SplitN(line, "\t", 9)
		if len(f) != 9 || !strings.HasPrefix(f[4], "%") {
			return nil, fmt.Errorf("unexpected list-panes output: %q", line)
		}
		pid, err := strconv.Atoi(f[5])
		if err != nil {
			return nil, fmt.Errorf("unexpected pane PID in list-panes output: %q", line)
		}
		rows = append(rows, PaneRow{
			Session: f[0], WindowID: f[1], WindowName: f[2], Layout: f[3],
			PaneID: f[4], PID: pid, Dead: f[6] == "1", SessionID: f[7], Folder: f[8],
		})
	}
	return rows, nil
}

func (r *Real) GetPanePID(paneID string) (int, error) {
	out, err := run("display-message", "-t", paneID, "-p", "#{pane_pid}")
	if err != nil {
		return 0, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return 0, fmt.Errorf("parsing pane PID %q: %w", out, err)
	}
	return pid, nil
}

func (r *Real) PaneExists(paneID string) (bool, error) {
	out, err := run("display-message", "-t", paneID, "-p", "pane #{pane_id}:#{pane_dead}")
	if err != nil {
		return false, err
	}
	switch strings.TrimSpace(out) {
	case "pane " + paneID + ":0":
		return true, nil
	case "pane " + paneID + ":1", "pane :": // remain-on-exit; no such pane
		return false, nil
	}
	// A server that is exiting can answer with nothing and no error.
	return false, fmt.Errorf("unexpected answer for pane %s: %q", paneID, out)
}

// snapshotEnd follows the panes in PaneSnapshot's output. Without it the
// output is not whole.
const snapshotEnd = "bay-panes-end"

// PaneSnapshot asks in one command sequence, so that all of it comes from one
// moment. A format takes a server, global window, window or pane option before
// the session's own, and a global session option for a session with none. So
// the sequence also prints the first two and the last, and a session is
// unclear when it shows one of those values or its panes show different ones.
// An empty server or global window option is not printed; every session then
// shows no marker. Reading each session with show-options would give its own
// value alone, but needs the sessions' names first, from an earlier moment.
func (r *Real) PaneSnapshot() (*PaneSnapshot, error) {
	out, err := runLine(CommandLine(
		[]string{"show-options", "-sqv", SessionIDOption},
		[]string{"show-options", "-gqv", SessionIDOption},
		[]string{"show-options", "-gwqv", SessionIDOption},
		[]string{"list-panes", "-a", "-F", "#{pane_id}\t#{pane_dead}\t#{" + SessionIDOption + "}\t#{session_name}"},
		[]string{"display-message", "-p", snapshotEnd})...)
	if err != nil {
		return nil, err
	}
	out, whole := strings.CutSuffix(out, "\n"+snapshotEnd)
	if !whole {
		return nil, fmt.Errorf("incomplete list-panes output: %q", out)
	}
	lines := strings.Split(out, "\n")
	above := map[string]bool{}
	for len(lines) > 0 && !strings.HasPrefix(lines[0], "%") && !strings.Contains(lines[0], "\t") && len(above) < 3 {
		above[lines[0]] = true
		lines = lines[1:]
	}
	if len(lines) == 0 {
		return nil, fmt.Errorf("list-panes named no pane: %q", out)
	}
	snap := &PaneSnapshot{Markers: map[string]string{}, Unclear: map[string]string{}, Live: map[string]bool{}}
	for _, line := range lines {
		parts := strings.SplitN(line, "\t", 4)
		if len(parts) != 4 || !strings.HasPrefix(parts[0], "%") || parts[3] == "" {
			return nil, fmt.Errorf("unexpected list-panes output: %q", line)
		}
		session, marker := parts[3], parts[2]
		if before, seen := snap.Markers[session]; seen && before != marker {
			snap.Unclear[session] = "a window or pane of it has the option"
		} else if above[marker] {
			snap.Unclear[session] = "the option is set on the server, or for all sessions or windows"
		}
		if _, seen := snap.Markers[session]; !seen {
			snap.Markers[session] = marker
		}
		if parts[1] == "0" {
			snap.Live[parts[0]] = true
		}
	}
	for session := range snap.Unclear {
		snap.Markers[session] = ""
	}
	return snap, nil
}

func (r *Real) GetPaneCursorY(paneID string) (int, error) {
	out, err := run("display-message", "-t", paneID, "-p", "#{cursor_y}")
	if err != nil {
		return 0, err
	}
	y, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		return 0, fmt.Errorf("parsing cursor_y %q: %w", out, err)
	}
	return y, nil
}

// --- Current context ---

// currentTarget returns a tmux target anchoring "current" queries to
// this process's own tmux context, or "" when there is nothing to
// anchor to.
//
// An untargeted `display-message -p` does NOT report the session that
// invoked bay. With no client context tmux falls back to the most
// recently active session on the server — attached or not — so any
// unrelated session that happens to be newer silently captures the
// answer. Background tooling that spawns detached sessions (an agent
// review harness, a build script) reliably outranks the user's dock.
//
// That fallback reaches every keybinding: bay's bindings run via tmux
// run-shell, which exports no TMUX_PANE, so an unanchored query is
// resolved against whatever session sorted first. The user presses a
// key in one dock and bay acts on another, or errors out with "not in
// a bay context" and the binding's trailing `|| true` swallows it.
//
// Two anchors, most precise first:
//
//   - $TMUX_PANE — an interactive shell's own pane.
//   - $TMUX ("socket,pid,session-id") — run-shell propagates the
//     session the binding fired in, so the trailing field identifies
//     the pressing client's session even with no pane in the
//     environment.
func currentTarget() string {
	if pane := os.Getenv("TMUX_PANE"); pane != "" {
		return pane
	}
	// Take the last field rather than index 2: a socket path may itself
	// contain a comma. The session ID is always last and always numeric.
	if parts := strings.Split(os.Getenv("TMUX"), ","); len(parts) >= 3 {
		if id := parts[len(parts)-1]; id != "" {
			if _, err := strconv.Atoi(id); err == nil {
				return "$" + id
			}
		}
	}
	return ""
}

// ErrNotInTmux is returned by the Current* accessors when the calling
// process is not running inside tmux at all.
var ErrNotInTmux = errors.New("not running inside tmux")

// currentFormat evaluates a tmux format against currentTarget().
//
// Outside tmux there is no "current" anything, and the untargeted
// query below would answer anyway — `display-message -p` does not fail
// with no client context, it reports the most recently active session
// on the server. Same fallback currentTarget() exists to dodge, except
// no anchor can help: the process has no tmux context to anchor to. So
// refuse the question instead. $TMUX is the signal, not $TMUX_PANE:
// run-shell and status-line #() jobs both export TMUX while leaving
// TMUX_PANE empty.
//
// On failure it retries untargeted. A stale $TMUX_PANE (its pane
// killed out from under a still-running shell) is the case that needs
// it, and the retry cannot resurrect the bug currentTarget() exists to
// fix: there the anchored query succeeds and simply returns the right
// answer.
func currentFormat(format string) (string, error) {
	if os.Getenv("TMUX") == "" {
		return "", ErrNotInTmux
	}
	if target := currentTarget(); target != "" {
		if out, err := run("display-message", "-t", target, "-p", format); err == nil {
			return strings.TrimSpace(out), nil
		}
	}
	out, err := run("display-message", "-p", format)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func (r *Real) CurrentSession() (string, error) {
	return currentFormat("#{session_name}")
}

func (r *Real) CurrentWindowID() (string, error) {
	return currentFormat("#{window_id}")
}

func (r *Real) CurrentPaneID() (string, error) {
	return currentFormat("#{pane_id}")
}

func (r *Real) CurrentPane() (CurrentPane, error) {
	out, err := currentFormat("#{pane_id}\t#{pane_pid}")
	if err != nil {
		return CurrentPane{}, err
	}
	id, pidText, _ := strings.Cut(out, "\t")
	pid, err := strconv.Atoi(pidText)
	if err != nil || !strings.HasPrefix(id, "%") {
		return CurrentPane{}, fmt.Errorf("unexpected answer for the current pane: %q", out)
	}
	return CurrentPane{ID: id, PID: pid}, nil
}

// --- Client display ---

// DisplayMessage shows a transient message in the tmux status line. The
// message is rendered with tmux format strings, so it may contain attribute
// codes like #[bold]name#[default]. Pass durationMs=0 to use tmux's
// display-time default; otherwise the message stays for that many
// milliseconds.
// DisplayMessageAsync fires tmux display-message without waiting for the
// tmux client process to return. Used when bay is running inside a tmux
// run-shell keybinding that's also doing visible tmux work (e.g. creating
// a pane): a synchronous DisplayMessage delays run-shell's exit, which
// delays tmux's redraw of the new pane.
//
// The child's stdio MUST be redirected to /dev/null. If it inherits bay's
// stdin/stdout/stderr, the child tmux client holds those pipes open until
// the message clears; tmux's run-shell waits on those pipes to close
// before considering bay "done," so the parent pane update stays blocked
// for the full display duration — defeating the point of the async call.
func (r *Real) DisplayMessageAsync(msg string, durationMs int) error {
	return showMessageAsync(msg, messageOpts(durationMs)...)
}

func (r *Real) DisplayMessage(msg string, durationMs int) error {
	return ShowMessage(runLine, msg, messageOpts(durationMs)...)
}

// FindDockEditorWindow returns the window ID of the dock-level editor
// window (tagged with @bay-dock-editor=1), or ("", false) if none exists.
func (r *Real) FindDockEditorWindow(session string) (string, bool) {
	out, err := run("list-windows", "-t", exactSession(session), "-F", "#{window_id}\t#{@bay-dock-editor}")
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(out, "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), "\t", 2)
		if len(parts) == 2 && parts[1] == "1" {
			return parts[0], true
		}
	}
	return "", false
}

// MoveWindow moves a window to a specific index.
func (r *Real) MoveWindow(session, windowID string, targetIndex int) error {
	return runSilent("move-window", "-s", sessionWindow(session, windowID), "-t", sessionWindow(session, strconv.Itoa(targetIndex)))
}

func (r *Real) MoveWindowAfter(session, windowID, afterWindowID string) error {
	return runSilent("move-window", "-a", "-s", sessionWindow(session, windowID), "-t", sessionWindow(session, afterWindowID))
}

func (r *Real) MoveWindowAfterInBackground(session, windowID, afterWindowID string) error {
	return runSilent("move-window", "-d", "-a", "-s", sessionWindow(session, windowID), "-t", sessionWindow(session, afterWindowID))
}

// DisplayPopup opens a tmux popup running the given command.
func (r *Real) DisplayPopup(cmd string) error {
	return runSilent("display-popup", "-E", cmd)
}

func (r *Real) Popup(title, cmd string) error {
	return runSilent("display-popup", "-E", "-T", title, "-w", "90%", "-h", "90%", cmd)
}

// ClientWidth returns the width in cells of the attached tmux client.
// Returns 100 (a reasonable default) if tmux can't report a width — e.g.
// no client attached, or the value can't be parsed.
func (r *Real) ClientWidth() (int, error) {
	out, err := run("display-message", "-p", "#{client_width}")
	if err != nil {
		return 100, nil
	}
	w, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil || w <= 0 {
		return 100, nil
	}
	return w, nil
}

// StatusReservedCells returns the actual visible width of the rendered
// status-left and status-right sections (capped at their respective *-length
// limits). This is the cells that are unavailable for window tabs.
//
// Using actual rendered widths instead of the configured *-length limits
// avoids wasting budget when limits are set high but content is short.
//
// Caveat: tmux evaluates `#(shell-command)` substitutions asynchronously and
// caches the result. On the first query, the cache may be cold and return
// empty for those segments. We fall back to the configured *-length in that
// case to stay conservative and avoid tabs overflowing into the empty region
// once the shell-substitution populates.
func (r *Real) StatusReservedCells() (int, error) {
	out, err := run("display-message", "-p", "#{T:status-left}\t#{T:status-right}")
	if err != nil {
		return 0, err
	}
	parts := strings.SplitN(out, "\t", 2)
	if len(parts) != 2 {
		return 0, fmt.Errorf("unexpected output: %q", out)
	}
	left := visibleWidth(parts[0])
	right := visibleWidth(parts[1])

	// Per-side: cap measured by configured length; fall back to length when
	// measured is 0 (likely an uncached `#(...)` substitution).
	leftLen, leftLenErr := optInt("status-left-length")
	rightLen, rightLenErr := optInt("status-right-length")
	if leftLenErr == nil {
		if left == 0 || left > leftLen {
			left = leftLen
		}
	}
	if rightLenErr == nil {
		if right == 0 || right > rightLen {
			right = rightLen
		}
	}
	return left + right, nil
}

// optInt fetches a tmux integer option via `show -gv`.
func optInt(name string) (int, error) {
	out, err := run("show", "-gv", name)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(out))
}

// visibleWidth returns the number of visible cells in a tmux-evaluated string,
// stripping #[...] style directives. Assumes most chars are single-width;
// multi-byte runes count as one cell each (close enough for status-bar text).
func visibleWidth(s string) int {
	n := 0
	for i := 0; i < len(s); {
		// Handle ## (literal #) and #[...] style directives.
		if i+1 < len(s) && s[i] == '#' {
			if s[i+1] == '#' {
				n++
				i += 2
				continue
			}
			if s[i+1] == '[' {
				end := strings.IndexByte(s[i+2:], ']')
				if end == -1 {
					break
				}
				i += 2 + end + 1
				continue
			}
		}
		_, size := utf8.DecodeRuneInString(s[i:])
		if size == 0 {
			break
		}
		n++
		i += size
	}
	return n
}
