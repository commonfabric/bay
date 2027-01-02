package cli

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/commonfabric/bay/internal/cleanup"
	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/occupant"
	"github.com/commonfabric/bay/internal/running"
	"github.com/commonfabric/bay/internal/tmux"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

func newDocketCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "docket",
		Short: "Navigate docket's work items beside their bay windows",
		Long: `Show docket's work items in a list beside the bay window of the chosen item.

docket is a separate tool that keeps a tree of work items. These commands
read its files, and 'bay docket new' writes a new item. The view changes an
item's level, by running 'docket set', when > or < is pressed in the list,
and closes an item, by running 'docket close', when x is pressed. On a status page its keys
dismiss or reverse a decision made without you, answer a trial and clear
an alert, by running 'docket dismiss', 'docket reverse', 'docket answer'
and 'docket clear', and on an area's page they review its ideas and
paused items, by running 'docket promote', 'docket keep' and
'docket drop'. It keeps its marks and the list's width in files of
its own in docket's folder.`,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return fmt.Errorf("unknown command %q for %q", args[0], cmd.CommandPath())
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error { return cmd.Help() },
	}
	cmd.AddCommand(
		newDocketViewCmd(),
		newDocketSidebarCmd(),
		newDocketKeysCmd(),
		newDocketStatusCmd(),
		newDocketRoundCmd(),
		newDocketCheckCmd(),
		newDocketTellCmd(),
		newDocketUnattendedCmd(),
		newDocketRunningCmd(),
		newDocketPriorityCmd(),
		newDocketNewCmd(),
	)
	return cmd
}

func realTmux(args ...string) (string, error) {
	if changesTmux(args) {
		if err := checkServer(); err != nil {
			return "", err
		}
	}
	return tmuxOutput(exec.Command("tmux", args...))
}

// listGuardHolds is how long a check of the tmux server holds for the list.
// The list runs in that server for as long as it runs, and asks again at
// each tick, so that no key waits for the answer.
const listGuardHolds = 5 * time.Second

// listTmux is realTmux for the list, with one guard for all its commands.
func listTmux(guard *serverGuard) func(args ...string) (string, error) {
	return func(args ...string) (string, error) {
		if changesTmux(args) {
			if err := guard.check(); err != nil {
				return "", err
			}
		}
		return tmuxOutput(exec.Command("tmux", args...))
	}
}

// tmuxOutput runs cmd, a tmux command, and returns what it printed. An
// error of a command that did not finish is kept for unfinished.
func tmuxOutput(cmd *exec.Cmd) (string, error) {
	args := cmd.Args[1:]
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if unfinished(err) {
		return "", fmt.Errorf("tmux %s did not finish: %w", args[0], err)
	}
	if err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("tmux %s: %s", args[0], msg)
	}
	return string(out), nil
}

// tmuxText returns text that tmux's display-message shows as it is.
func tmuxText(text string) string { return tmux.MessageText(text) }

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// shownOnTheRight reports whether the calling pane's window is one the
// view's right side holds. A client switched from there would be the
// right side's own client, so the caller is already in the view.
func shownOnTheRight() bool {
	pane := os.Getenv("TMUX_PANE")
	if pane == "" {
		return false
	}
	window, err := realTmux("display-message", "-p", "-t", pane, "#{window_id}")
	if err != nil {
		return false
	}
	held, err := realTmux("list-windows", "-t", "="+docket.ItemSession+":", "-F", "#{window_id}")
	if err != nil {
		return false
	}
	for _, id := range strings.Fields(held) {
		if id == strings.TrimSpace(window) {
			return true
		}
	}
	return false
}

// buildOf names the build of a program by the hash of its file, or returns ""
// when the file cannot be read.
func buildOf(program string) string {
	f, err := os.Open(program)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return fmt.Sprintf("%x", h.Sum(nil)[:8])
}

func newDocketView() (*docket.View, error) {
	self, err := selfProgram()
	if err != nil {
		return nil, err
	}
	manifestFile := bayPaths().ManifestFile
	oldWidth := ""
	if stateDir, err := docket.StateDir(); err == nil {
		oldWidth = oldWidthFile(stateDir)
	}
	width := loadWidth(bayPaths().DocketViewWidth, oldWidth)
	return &docket.View{
		Width:          width,
		Tmux:           realTmux,
		SidebarCommand: shellQuote(self) + configShellArgs() + " docket sidebar",
		Build:          sync.OnceValue(func() string { return buildOf(self) }),
		TmuxCommand:    "tmux",
		BayWindow: func(ref string) (string, bool) {
			dockName, _, _ := strings.Cut(ref, "/")
			bay := lookupBay(manifestFile, ref)
			if bay == nil {
				return "", false
			}
			windows := ownWindows(realTmux, dockName, bay)
			if len(windows) == 0 {
				return "", false
			}
			if len(windows) > 1 {
				flagged := flaggedWindows()
				for _, id := range windows {
					if flagged[dockName+"\t"+id] {
						return id, true
					}
				}
			}
			return windows[0], true
		},
		BayDir: func(ref string) (string, bool) {
			if bay := lookupBay(manifestFile, ref); bay != nil && bay.Path != "" {
				return bay.Path, true
			}
			return "", false
		},
		BayKeys: viewBayKeys(),
		StatusCommand: func(item string) string {
			return shellQuote(self) + " docket status " + shellQuote(item)
		},
		RoundCommand: func(round, row string) string {
			return shellQuote(self) + configShellArgs() + " docket round " + shellQuote(round) + " --row " + shellQuote(row)
		},
		StartDesk: func() error {
			out, err := exec.Command("docket", "desk", "--no-switch").CombinedOutput()
			if err != nil {
				return fmt.Errorf("%s", strings.TrimSpace(string(out)))
			}
			return nil
		},
	}, nil
}

func newDocketViewCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "view",
		Short: "Open the docket view: the item list, and the chosen item's bay window",
		Long: `Open the tmux session named "_docket".

Its window has the item list on the left. The right side shows the bay
window of the item chosen in the list, with all of that window's panes.
The bay window stays in its own tmux session and is not changed.

` + docket.KeysHelp + "\n\nMarks:\n" + legendText(),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			view, err := newDocketView()
			if err != nil {
				return err
			}
			// The hash is of the file as it is when the program starts.
			_ = view.Build()
			if err := view.Setup(); err != nil {
				return err
			}
			if view.Notice != "" {
				fmt.Fprintln(os.Stderr, view.Notice)
				if os.Getenv("TMUX") != "" {
					defer showMessage(refusalMillis, view.Notice)
				} else if stdinIsTTY() {
					fmt.Fprint(os.Stderr, "Press Enter to open it. ")
					_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
				}
			}
			if os.Getenv("TMUX") == "" {
				return newHost().Attach(docket.ViewSession, docket.ViewWindow)
			}
			if shownOnTheRight() {
				_, err = realTmux("select-pane", "-t", "="+docket.ViewSession+":"+docket.ViewWindow+".{left}")
				return err
			}
			client, err := view.OuterClient()
			if err != nil {
				return err
			}
			_, err = realTmux("switch-client", "-c", client, "-t", "="+docket.ViewSession+":"+docket.ViewWindow)
			return err
		},
	}
}

func newDocketSidebarCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "sidebar",
		Short:  "Run the item list in this terminal (started by 'bay docket view')",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			view, err := newDocketView()
			if err != nil {
				return err
			}
			// The hash is of the file as it is when the program starts.
			_ = view.Build()
			stateDir, err := docket.StateDir()
			if err != nil {
				return err
			}
			return runSidebar(view, stateDir)
		},
	}
}

// styles maps a docket.Span style to the terminal codes that draw it.
var styles = map[string]string{
	"area":     "\x1b[1;38;5;111m",
	"desk":     "\x1b[35m",
	"bay":      "\x1b[36m",
	"dim":      "\x1b[2m",
	"ready":    "\x1b[33m",
	"held":     "\x1b[31m",
	"question": "\x1b[1;33m",
	"blocking": "\x1b[1;31m",
	"key":      barKey,
	"waiting":  "\x1b[1;38;5;208m",
	"shown":    shownStyle,
	"twin":     twinStyle,
	"match":    "\x1b[1;7m",
	"heading":  "\x1b[1m",
	"closed":   "\x1b[2m",
	"age":      "\x1b[38;5;214m",
	"oldest":   "\x1b[1;31m",
	"remind1":  "\x1b[38;5;147m",
	"remind2":  "\x1b[38;5;177m",
	"remind3":  "\x1b[1;38;5;201m",
}

// bayWindows maps each bay, as dock/bay, to the ids of its windows, and
// keeps the lifecycle state of each bay that has one. It reads bay's
// state file, and the newest list of what runs in each pane, again only
// when the file has changed or a newer list is saved.
type bayWindows struct {
	read    time.Time
	list    string // the list of what runs that was read: its file, or when it was made
	windows map[string][]string
	states  map[string]string      // for each bay with a lifecycle state, the state word
	agents  map[string][]agentPane // for each bay, its agent panes in the order of their surface IDs
	running map[string]bool        // the bays in which the list of what runs names an agent
	limits  limitCache
	blocks  map[string]*manifest.CloseBlock // for each bay that could not be closed, why
	tabs    map[string]docket.TabFacts      // for each bay, its name, and its worktree's branch and PR
}

func (b *bayWindows) load() map[string][]string {
	file := bayPaths().ManifestFile
	changed, err := manifest.ChangedAt(file)
	if err != nil {
		return nil
	}
	// The list is the newer of the newest saved one and the view's own.
	listed, listFile := "", ""
	var savedMade time.Time
	if saved, err := running.SavedLists(bayPaths().DataDir); err == nil && len(saved) > 0 {
		last := saved[len(saved)-1]
		listed, listFile, savedMade = last.Path, last.Path, last.Made
	}
	var list *running.List
	if own := viewRunning.get(time.Now()); own != nil {
		if made, err := time.Parse(time.RFC3339, own.Made); err == nil && !made.Before(savedMade) {
			listed, listFile, list = own.Made, "", own
		}
	}
	if b.windows != nil && changed.Equal(b.read) && listed == b.list {
		return b.windows
	}
	m, err := manifest.Load(file)
	if err != nil {
		return b.windows
	}
	if listFile != "" {
		list, _ = running.Load(listFile)
	}
	b.list = listed
	b.read, b.windows, b.states = changed, map[string][]string{}, map[string]string{}
	b.blocks = map[string]*manifest.CloseBlock{}
	b.agents = map[string][]agentPane{}
	b.running = runningBays(list)
	b.tabs = map[string]docket.TabFacts{}
	for _, dock := range m.Docks {
		for _, bay := range dock.Bays {
			if bay.CloseBlocked != nil {
				b.blocks[dock.Name+"/"+bay.ID] = bay.CloseBlocked
			}
			if state := workState(&bay); state != "" {
				b.states[dock.Name+"/"+bay.ID] = state
			}
			ref := dock.Name + "/" + bay.ID
			if w := bay.Worktree; w != nil {
				b.tabs[ref] = docket.TabFacts{Name: bay.Name, Branch: w.Branch, PR: w.PR}
			} else {
				b.tabs[ref] = docket.TabFacts{Name: bay.Name}
			}
			for _, s := range bay.Surfaces {
				if s.Tmux != nil && s.Tmux.WindowID != "" {
					b.windows[ref] = append(b.windows[ref], dock.Name+"\t"+s.Tmux.WindowID)
				}
			}
			b.agents[ref] = agentPanes(dock.Name, &bay, list)
		}
	}
	return b.windows
}

// runningBays returns the bays, as dock/bay, with a pane in which list names
// an agent. list can be nil.
func runningBays(list *running.List) map[string]bool {
	bays := map[string]bool{}
	if list == nil {
		return bays
	}
	for _, p := range list.Panes {
		if p.Agent != nil && p.Bay != "" {
			bays[p.Dock+"/"+p.Bay] = true
		}
	}
	return bays
}

// waitingBays returns the bays, as dock/bay, with a window that bay marks
// as waiting for the person or that rang the terminal bell, as bay's own
// lists of waiting bays count them. A window is looked up in its dock's
// session, because a bell is recorded for each session the window is in.
// It returns nil when tmux cannot list the panes.
func waitingBays(windows map[string][]string, marks *tmuxMarks) map[string]bool {
	if marks == nil {
		return nil
	}
	waiting := map[string]bool{}
	for ref, ids := range windows {
		for _, id := range ids {
			if marks.windows[id] {
				waiting[ref] = true
			}
		}
	}
	return waiting
}

// busyAgents is what the records Claude Code keeps say about which
// agents are in the middle of a turn.
type busyAgents struct {
	bays  map[string]bool // the bays, as dock/bay, with such an agent in one of their windows
	panes map[string]bool // the panes, by tmux pane id, in which such an agent runs
}

// readBusy reads which Claude Code processes in the windows of bays are
// in the middle of a turn.
func readBusy(windows map[string][]string) busyAgents {
	return busyIn(windows, runningRecords())
}

// busyIn works out busyAgents from records. A window and a pane are each
// matched by their id alone, which tmux keeps for their life whatever
// session they are in.
func busyIn(windows map[string][]string, records []processRecord) busyAgents {
	busy := busyAgents{bays: map[string]bool{}, panes: map[string]bool{}}
	for _, rec := range records {
		if rec.Status != "busy" {
			continue
		}
		_, place, ok := strings.Cut(rec.Tmux, ":")
		window, pane, _ := strings.Cut(place, ".")
		if !ok || window == "" {
			continue
		}
		if pane != "" {
			busy.panes[pane] = true
		}
		for ref, ids := range windows {
			for _, id := range ids {
				if _, w, _ := strings.Cut(id, "\t"); w == window {
					busy.bays[ref] = true
				}
			}
		}
	}
	return busy
}

// runningRecords returns the records Claude Code keeps, in each login
// folder, for its processes that still run. A record whose process has
// ended is left behind when Claude Code does not exit cleanly.
func runningRecords() []processRecord {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	files, _ := filepath.Glob(filepath.Join(home, ".claude*", "sessions", "*.json"))
	var records []processRecord
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		var rec processRecord
		if json.Unmarshal(data, &rec) != nil || rec.PID <= 0 {
			continue
		}
		if err := syscall.Kill(rec.PID, 0); err != nil && !errors.Is(err, syscall.EPERM) {
			continue
		}
		records = append(records, rec)
	}
	return records
}

// waiting is waitingBays for the bays of b, and also the bays in which a
// Claude that took a conversation over waits for the person to let it go on.
func (b *bayWindows) waiting(marks *tmuxMarks) map[string]bool {
	waiting := waitingBays(b.load(), marks)
	if waiting == nil {
		return nil
	}
	for ref, panes := range b.agents {
		if slices.ContainsFunc(panes, func(p agentPane) bool { return p.asks }) {
			waiting[ref] = true
		}
	}
	return waiting
}

// ownWindows returns the windows recorded for the bay's surfaces that are
// shown to be the bay's own: the surface's recorded pane is in the recorded
// window of the dock's session, and has the surface's stamp. tmux gives the
// same ids to other panes and windows after it restarts, so a recorded id
// alone can name another bay's window.
func ownWindows(t docket.Tmux, dock string, bay *manifest.Bay) []string {
	out, err := t("list-panes", "-s", "-t", "="+dock, "-F", "#{window_id} #{pane_id} #{"+tmux.PaneSurfaceOption+"}")
	if err != nil {
		return nil
	}
	live := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		live[strings.TrimSpace(line)] = true
	}
	var windows []string
	for i := range bay.Surfaces {
		r := bay.Surfaces[i].Tmux
		stamp := engine.SurfaceStamp(bay.ID, &bay.Surfaces[i])
		if r == nil || r.WindowID == "" || r.PaneID == "" || stamp == "" || slices.Contains(windows, r.WindowID) {
			continue
		}
		if live[r.WindowID+" "+r.PaneID+" "+stamp] {
			windows = append(windows, r.WindowID)
		}
	}
	return windows
}

// flaggedWindows returns the windows, as session and window id joined by a
// tab, that rang the terminal bell or that have a pane bay marks as
// waiting. It returns nil when tmux cannot list them.
func flaggedWindows() map[string]bool {
	if marks := readTmuxMarks(); marks != nil {
		return marks.windows
	}
	return nil
}

// missingBays returns the bays the items name, as dock/bay, that bay's
// own list does not hold. It returns none when that list cannot be read.
func missingBays(items map[string]docket.Item) map[string]bool {
	missing := map[string]bool{}
	m, err := manifest.Load(bayPaths().ManifestFile)
	if err != nil {
		return missing
	}
	for _, item := range items {
		for _, ref := range item.BayRefs() {
			dockName, bayID, _ := strings.Cut(ref, "/")
			if dock := m.FindDock(dockName); dock == nil || dock.FindBayByID(bayID) == nil {
				missing[ref] = true
			}
		}
	}
	return missing
}

// noticeMillis is how long a notice stays on the terminal's bottom row.
const noticeMillis = 3000

// refusalMillis is how long a command shows why it did not do what it was
// asked.
const refusalMillis = 8000

// barStyle draws the line at the foot of the list and of a status page:
// dim text. barKey draws the name of a key in such a line in bold, and
// barText returns to the line's own text.
const (
	barStyle = "\x1b[2m"
	// shownStyle draws the row the right side shows while the cursor is
	// on another row: white text on a grey background.
	shownStyle = "\x1b[48;5;240;38;5;255m"
	// twinStyle draws the other copy of the cursor's row, in the hotlist or
	// in the tree: a darker grey background than shownStyle's. The row's
	// spans keep their own colors on it.
	twinStyle = "\x1b[48;5;236;38;5;252m"
	barKey    = "\x1b[22;1m"
	barText   = "\x1b[22;2m"
)

// barSpan returns one span of a bar with its terminal codes. The name of
// a key is bold, a span with a style of its own is drawn in that style,
// and the rest is the bar's dim text.
func barSpan(span docket.Span) string {
	switch code := styles[span.Style]; {
	case span.Style == "key":
		return barKey + span.Text + barText
	case code != "":
		return "\x1b[22m" + code + span.Text + "\x1b[0m" + barStyle
	}
	return span.Text
}

// styled returns a line with the terminal codes for its styles.
func styled(line docket.Line) string { return styledOn(line, "") }

// styledOn returns a line with the terminal codes for its styles, over the
// given codes, which stay in effect between and after the styled spans.
func styledOn(line docket.Line, base string) string {
	var b strings.Builder
	b.WriteString(base)
	for _, span := range line.Spans {
		if code := styles[span.Style]; code != "" {
			b.WriteString(code + span.Text + "\x1b[0m" + base)
		} else {
			b.WriteString(span.Text)
		}
	}
	return b.String()
}

func newDocketKeysCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "keys",
		Short:  "Show the docket view's help: the marks and the keys",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			stateDir, err := docket.StateDir()
			if err != nil {
				return err
			}
			return page(keysPage(stateDir))
		},
	}
}

// legendText is the legend of the list's marks as plain text.
func legendText() string {
	var b strings.Builder
	for _, line := range docket.Legend() {
		b.WriteString(line.String() + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// The list keeps its marks and its hotlist in the root item's folder, as
// docket data. The view is the only program that writes these files.
// Before the root item existed they were view-marks.json and
// view-hotlist.json in docket's folder; each is read from there when the
// new file is missing, and removed when the new file is written.
const (
	marksName      = "marks.json"
	oldMarksName   = "view-marks.json"
	hotlistName    = "hotlist.json"
	oldHotlistName = "view-hotlist.json"
	// hotlistPlaceName keeps where the hotlist's section is in the list,
	// and dismissedName when each item's reminder was last dismissed.
	// Neither had an earlier copy in docket's folder.
	hotlistPlaceName = "hotlist-place.json"
	dismissedName    = "reminders-dismissed.json"
)

// rootFile is the path of a file in the root item's folder.
func rootFile(stateDir, name string) string {
	return filepath.Join(stateDir, "items", docket.RootItem, name)
}

// loadViewData reads a file the list keeps in the root item's folder into
// v, or the file's old copy in docket's folder when the new one is missing
// and oldName names one.
func loadViewData(stateDir, name, oldName string, v any) {
	data, err := os.ReadFile(rootFile(stateDir, name))
	if errors.Is(err, fs.ErrNotExist) && oldName != "" {
		data, err = os.ReadFile(filepath.Join(stateDir, oldName))
	}
	if err == nil {
		_ = json.Unmarshal(data, v)
	}
}

// saveViewData writes v to a file in the root item's folder, replacing the
// file atomically, and removes the file's old copy.
func saveViewData(stateDir, name, oldName string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	path := rootFile(stateDir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0o644)
	}
	if err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	if oldName != "" {
		_ = os.Remove(filepath.Join(stateDir, oldName))
	}
	return nil
}

// loadMarks reads the list's marks: for each mark, the name of its row. A
// mark on docket.OldDeskRow is a mark on the desk.
func loadMarks(stateDir string) map[string]string {
	marks := map[string]string{}
	loadViewData(stateDir, marksName, oldMarksName, &marks)
	for mark, name := range marks {
		if name == docket.OldDeskRow {
			marks[mark] = docket.DeskRow
		}
	}
	return marks
}

func saveMarks(stateDir string, marks map[string]string) error {
	return saveViewData(stateDir, marksName, oldMarksName, marks)
}

// loadHotlist reads the list's hotlist: the names of its rows, in order.
func loadHotlist(stateDir string) []string {
	var names []string
	loadViewData(stateDir, hotlistName, oldHotlistName, &names)
	return names
}

func saveHotlist(stateDir string, names []string) error {
	return saveViewData(stateDir, hotlistName, oldHotlistName, names)
}

// hotlistPlace is where the hotlist's section is: after the item at the
// top of the tree that After names, or first when After is "".
type hotlistPlace struct {
	After string `json:"after"`
}

func loadHotlistPlace(stateDir string) string {
	var place hotlistPlace
	loadViewData(stateDir, hotlistPlaceName, "", &place)
	return place.After
}

func saveHotlistPlace(stateDir, after string) error {
	return saveViewData(stateDir, hotlistPlaceName, "", hotlistPlace{After: after})
}

// loadDismissed reads when each item's reminder was last dismissed.
func loadDismissed(stateDir string) map[string]time.Time {
	dismissed := map[string]time.Time{}
	loadViewData(stateDir, dismissedName, "", &dismissed)
	return dismissed
}

// mergeDismissed adds to dismissed the dismissals in the file that are
// later than its own, so that the dismissals of another view running at
// the same time are kept.
func mergeDismissed(stateDir string, dismissed map[string]time.Time) {
	for name, at := range loadDismissed(stateDir) {
		if at.After(dismissed[name]) {
			dismissed[name] = at
		}
	}
}

// saveDismissed merges dismissed with the file, then keeps the dismissals
// of the items that are still open, under each item's name now.
func saveDismissed(stateDir string, dismissed map[string]time.Time, items map[string]docket.Item) error {
	mergeDismissed(stateDir, dismissed)
	renames := docket.Renames(items)
	kept := map[string]time.Time{}
	for name, at := range dismissed {
		name = docket.Renamed(name, renames)
		if items[name].Status == "open" && at.After(kept[name]) {
			kept[name] = at
		}
	}
	return saveViewData(stateDir, dismissedName, "", kept)
}

// oldWidthFile is where the list's width was kept before it moved to bay's
// data folder. loadWidth reads it when the new file is missing, and
// saveWidth removes it.
func oldWidthFile(stateDir string) string { return filepath.Join(stateDir, "view-width.json") }

// loadWidth reads the list's saved width, and 0 when none is saved.
func loadWidth(path, oldPath string) int {
	var saved struct {
		Width int `json:"width"`
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) && oldPath != "" {
		data, err = os.ReadFile(oldPath)
	}
	if err == nil {
		_ = json.Unmarshal(data, &saved)
	}
	if saved.Width < docket.CollapsedBelow {
		return 0
	}
	return saved.Width
}

func saveWidth(path, oldPath string, width int) error {
	data, err := json.Marshal(map[string]int{"width": width})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return err
	}
	if oldPath != "" {
		_ = os.Remove(oldPath)
	}
	return nil
}

// viewState is what the list keeps between runs: the key of the row the
// right side last showed, the areas that are folded, and for each item the
// bay whose tab the right side showed last.
type viewState struct {
	Row    string            `json:"row"`
	Folded []string          `json:"folded,omitempty"`
	Tabs   map[string]string `json:"tabs,omitempty"`
}

// loadViewState reads the list's saved state. A file that is missing or
// cannot be read gives the state of a list that starts for the first
// time.
func loadViewState(path string) viewState {
	var saved viewState
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &saved)
	}
	return saved
}

func saveViewState(path string, state viewState) error {
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// keysPage is the text of the keys popup: the keys, the marks that are
// set, then the legend.
func keysPage(stateDir string) []docket.Line {
	heading := func(text string) docket.Line {
		return docket.Line{Spans: []docket.Span{{Text: text, Style: "heading"}}}
	}
	// The six marks come first, so that what a row's mark means is read
	// without scrolling.
	lines := append([]docket.Line{heading("The mark before an item says who has the next move:")}, docket.MarkLegend()...)
	lines = append(lines, docket.Line{})
	for _, text := range strings.Split(docket.KeysHelp, "\n") {
		style := ""
		if strings.HasSuffix(text, ":") && !strings.HasPrefix(text, " ") {
			style = "heading"
		}
		lines = append(lines, docket.Line{Spans: []docket.Span{{Text: text, Style: style}}})
	}
	items, _ := docket.LoadItemsWithBays(stateDir, bayPaths().ManifestFile)
	lines = append(lines, docket.Line{}, docket.Line{Spans: []docket.Span{{Text: "Your bookmarks:", Style: "heading"}}})
	lines = append(lines, docket.MarkLines(loadMarks(stateDir), items)...)
	lines = append(lines, docket.Line{}, heading("The other marks and colors:"))
	return append(lines, docket.OtherLegend()...)
}

// page shows lines in the terminal and waits. j, k, Space, the arrows and
// the wheel scroll. q, Esc or Enter closes. Without a terminal it prints
// the lines and returns.
func page(lines []docket.Line) error {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) || !term.IsTerminal(int(os.Stdout.Fd())) {
		for _, line := range lines {
			fmt.Println(line.String())
		}
		return nil
	}
	old, err := term.MakeRaw(fd)
	if err != nil {
		return err
	}
	defer term.Restore(fd, old)
	fmt.Print("\x1b[?25l\x1b[?1000h\x1b[?1006h")
	defer fmt.Print("\x1b[?1006l\x1b[?1000l\x1b[?25h")
	top := 0
	buf := make([]byte, 256)
	pending := ""
	for {
		_, height, err := term.GetSize(fd)
		if err != nil {
			height = 24
		}
		top = max(0, min(top, len(lines)-height))
		var b strings.Builder
		b.WriteString("\x1b[H")
		for k := 0; k < height; k++ {
			if top+k < len(lines) {
				b.WriteString(styled(lines[top+k]))
			}
			b.WriteString("\x1b[K")
			if k < height-1 {
				b.WriteString("\r\n")
			}
		}
		fmt.Print(b.String())
		n, err := os.Stdin.Read(buf)
		if err != nil {
			return nil
		}
		var keys []string
		keys, pending = docket.ParseKeys(pending + string(buf[:n]))
		for _, key := range keys {
			switch key {
			case "q", "esc", "enter", "ctrl-c":
				return nil
			case "j", "down", "wheeldown":
				top++
			case "k", "up", "wheelup":
				top--
			case " ":
				top += height - 1
			case "g":
				top = 0
			case "G":
				top = len(lines)
			}
		}
	}
}

// popup opens a tmux popup that runs one of this program's docket
// commands. The title is shown as it is.
func popup(title, width, height, command string) error {
	self, err := selfProgram()
	if err != nil {
		return err
	}
	_, err = realTmux("display-popup", "-E", "-T", tmux.FormatText(" "+title+" "), "-w", width, "-h", height, shellQuote(self)+configShellArgs()+" docket "+command)
	return err
}

// showKeys opens a popup that lists the view's keys and the meaning of
// the list's marks.
func showKeys(stateDir string) error {
	lines := keysPage(stateDir)
	width := 0
	for _, line := range lines {
		width = max(width, len([]rune(line.String())))
	}
	// The popup is as large as its text, and no larger than the terminal
	// allows. Text that does not fit is scrolled.
	maxWidth, maxHeight := 0, 0
	if out, err := realTmux("display-message", "-p", "#{client_width} #{client_height}"); err == nil {
		_, _ = fmt.Sscan(out, &maxWidth, &maxHeight)
	}
	return popup("docket view help", fmt.Sprint(fitPopup(width+4, maxWidth)), fmt.Sprint(fitPopup(len(lines)+2, maxHeight)), "keys")
}

// fitPopup returns the size to give a popup that wants want cells along
// one side of a terminal with room cells: want, or two fewer than room
// when want is larger. With room unknown, 0, it returns want.
func fitPopup(want, room int) int {
	if room > 2 && want > room-2 {
		return room - 2
	}
	return want
}

// showMessage shows text on the terminal's bottom row for so many
// milliseconds, or until a key when 0.
func showMessage(millis int, text string) { showMessageWith(realTmux, millis, text) }

func showMessageWith(run func(...string) (string, error), millis int, text string) {
	_ = tmux.ShowMessage(run, tmuxText(text), "-d", fmt.Sprint(millis))
}

// readKeys sends the name of each key and mouse press read from the
// terminal, as docket.ParseKeys names them.
// closeArgs are docket's arguments for closing an item in the list.
func closeArgs(item, outcome, reason string, keep bool, ignored []string) []string {
	args := []string{"close", item, outcome}
	if reason != "" {
		args = append(args, reason)
	}
	args = append(args, "--in-list")
	if keep {
		args = append(args, "--keep-bays")
	}
	if len(ignored) > 0 {
		args = append(args, "--ignore-questions", strings.Join(ignored, ","))
	}
	return args
}

// closedNotice says that an item was closed, and what becomes of its bays.
// decisions is how many of its decisions are not dismissed.
func closedNotice(item, outcome string, keep bool, bays, decisions int) string {
	note := item + " is closed as " + outcome
	switch {
	case bays > 0 && keep:
		note += "; what it had open in bay is kept"
	case bays > 0:
		note += "; cleanup follows in about 15 seconds"
	}
	if decisions > 0 {
		note += fmt.Sprintf("; listed until its decisions are dismissed (%d)", decisions)
	}
	return note
}

// inspectBay says what closing a bay now would lose,
// and names the content it was found in. The content is read before and
// after the check, and a bay that changed in between is not checked.
func inspectBay(eng *engine.Engine, ref string) docket.FinishBay {
	found := docket.FinishBay{Ref: ref}
	failed := func(err error) docket.FinishBay {
		found.Found = &manifest.CloseBlock{Kind: manifest.BlockError, Detail: err.Error()}
		return found
	}
	dock, id, _ := strings.Cut(ref, "/")
	m, err := eng.LoadManifest()
	if err != nil {
		return failed(err)
	}
	d := m.FindDock(dock)
	if d == nil || d.FindBayByID(id) == nil {
		return failed(fmt.Errorf("bay %s is not found", ref))
	}
	bay := d.FindBayByID(id)
	found.Named, found.Path = bay.Item, bay.Path
	if err := eng.CloseRefused(dock, id); err != nil {
		found.Refused = true
		return failed(err)
	}
	look, err := eng.LookAt(d, bay)
	if err != nil {
		return failed(err)
	}
	found.Found, found.Snapshot = look.Block, look.Content
	return found
}

// foreignWindow names a window or pane that the bay records and that is
// not shown to be its own, or "" when there is none. tmux gives its ids out
// again after its server restarts.
func foreignWindow(eng *engine.Engine, ref string) string {
	dockName, id, _ := strings.Cut(ref, "/")
	m, err := eng.LoadManifest()
	if err != nil {
		return err.Error()
	}
	dock := m.FindDock(dockName)
	if dock == nil || dock.FindBayByID(id) == nil {
		return "its record"
	}
	panes, err := eng.BayPanes(dock, dock.FindBayByID(id))
	if err != nil {
		return err.Error()
	}
	return panes.Foreign
}

// stillClosed returns an error unless docket has the row's item as closed
// and the item a bay names is that item, by its name or an old name.
func stillClosed(row, named string) error {
	stateDir, err := docket.StateDir()
	if err != nil {
		return err
	}
	items, err := docket.LoadItems(stateDir)
	if err != nil {
		return err
	}
	renames := docket.Renames(items)
	item := docket.Renamed(row, renames)
	if docket.Renamed(named, renames) != item {
		return errors.New("it no longer works on " + row)
	}
	if items[item].Status != "closed" {
		return errors.New(row + " is open again")
	}
	return nil
}

// baySession says what runs in a bay's windows, or "" when nothing does.
func baySession(eng *engine.Engine, ref string) string {
	dockName, id, _ := strings.Cut(ref, "/")
	m, err := eng.LoadManifest()
	if err != nil {
		return err.Error()
	}
	dock := m.FindDock(dockName)
	if dock == nil {
		return ""
	}
	bay := dock.FindBayByID(id)
	if bay == nil {
		return ""
	}
	c := &cleanup.Cleaner{Engine: eng, System: occupant.RealSystem{}}
	return sessionText(c.Sessions(dock, bay))
}

func sessionText(b *manifest.CloseBlock) string {
	switch {
	case b == nil:
		return ""
	case b.Detail != "":
		return b.Detail
	}
	return b.Short()
}

// inspectFinish finds what is left in the bays of the half-closed item the
// row stands for.
func inspectFinish(row docket.Row, baysOf func(string) []string) docket.Finish {
	name, _, _ := strings.Cut(row.Name, " ")
	f := docket.Finish{Item: name}
	eng, err := newEngine()
	for _, ref := range baysOf(name) {
		found := docket.FinishBay{Ref: ref}
		if err != nil {
			found.Found = &manifest.CloseBlock{Kind: manifest.BlockError, Detail: err.Error()}
		} else {
			found = inspectBay(eng, ref)
			found.Session = baySession(eng, ref)
			found.Foreign = foreignWindow(eng, ref)
		}
		f.Bays = append(f.Bays, found)
	}
	return f
}

// itemsWatch says when the list has to read the items. Once it has said so
// it goes on until they have been read.
type itemsWatch struct {
	links bayLinkWatch
	stamp string
	seen  time.Time
	due   bool
}

func newItemsWatch(manifestFile, stamp string) *itemsWatch {
	return &itemsWatch{links: bayLinkWatch{path: manifestFile}, stamp: stamp, due: true}
}

func (w *itemsWatch) stale() bool {
	if w.links.changed() {
		w.due = true
	}
	if info, err := os.Stat(w.stamp); err == nil && info.ModTime().After(w.seen) {
		w.seen, w.due = info.ModTime(), true
	}
	return w.due
}

// read says that the items have been read.
func (w *itemsWatch) read() { w.due = false }

// listJobs runs, one at a time, work that takes too long for the list's key
// loop. What a job returns is run by the loop.
type listJobs struct {
	done  chan func() string
	doing string
	// changed is called before work starts and after it ends.
	changed func()
}

func newListJobs() *listJobs { return &listJobs{done: make(chan func() string, 1), changed: func() {}} }

// start runs work, unless other work runs, and returns a note that says so.
func (j *listJobs) start(what string, work func() func() string) (note string) {
	if j.doing != "" {
		return "still " + j.doing + "; press the key again when that is done"
	}
	j.doing = what
	j.changed()
	go func() { j.done <- work() }()
	return what + " …"
}

// finish runs what a job returned, and returns its note.
func (j *listJobs) finish(done func() string) (note string) {
	j.doing = ""
	defer j.changed()
	return done()
}

// askIfThere asks when the cursor is still on the row the key was pressed
// on, and no other prompt waits.
func askIfThere(s *docket.Sidebar, row string, ask func()) (note string) {
	if s.Current().Name != row || !s.Idle() {
		return "checked; press x on the row again to be asked"
	}
	ask()
	return s.Notice()
}

func noteOf(note string, err error) string {
	if err != nil {
		return err.Error()
	}
	return note
}

// finishClose closes the bays the person agreed to close. Each is closed
// as cleanup closes one, under a claim, with what the person was shown
// compared immediately before the removal.
func finishClose(f docket.Finish) (note string, err error) {
	eng, err := newEngine()
	if err != nil {
		return "", err
	}
	return finishWith(f, finisher(eng, occupant.RealSystem{}, stillClosed))
}

// finisher closes one bay of a half-closed item.
func finisher(eng *engine.Engine, sys occupant.System, closed func(row, named string) error) func(item string, b docket.FinishBay) error {
	return func(item string, b docket.FinishBay) error {
		dock, id, _ := strings.Cut(b.Ref, "/")
		c := &cleanup.Cleaner{Engine: eng, System: sys}
		return eng.CloseForItem(engine.ItemClose{
			Dock: dock, Bay: id, Item: b.Named, Path: b.Path,
			Approved: &engine.Approved{Content: b.Snapshot, LosesFiles: b.Found != nil && b.Found.Files > 0},
			Still: func(d *manifest.Dock, bay *manifest.Bay) error {
				if err := closed(item, bay.Item); err != nil {
					return err
				}
				if runs := sessionText(c.Sessions(d, bay)); runs != "" && runs != b.Session {
					return errors.New("what runs there has changed since you were asked; press x again")
				}
				return nil
			},
		})
	}
}

func finishWith(f docket.Finish, closeOne func(item string, b docket.FinishBay) error) (note string, err error) {
	var left []string
	for _, b := range f.Bays {
		if b.Refused && b.Found != nil {
			left = append(left, b.Ref+" is left: "+b.Found.Detail)
			continue
		}
		if b.Found != nil && b.Found.Kind == manifest.BlockError {
			left = append(left, b.Ref+" could not be checked, so it is left")
			continue
		}
		if err := closeOne(f.Item, b); err != nil {
			left = append(left, b.Ref+" is left: "+err.Error())
		}
	}
	if len(left) > 0 {
		return "", errors.New(strings.Join(left, "; "))
	}
	return f.Item + " is closed whole", nil
}

// followUp makes an item beside a closed one, and links each to the other.
func followUp(of, parent, text string) (name string, err error) {
	out, err := runDocket("capture", "--parent", parent, text)
	if err != nil {
		return "", fmt.Errorf("docket capture: %s", out)
	}
	name = strings.TrimSpace(out)
	for _, args := range [][]string{
		{"link", name, of}, {"link", of, name},
		{"log", name, "A follow-up of " + of + "."},
		{"log", of, "A follow-up was made: " + name + "."},
	} {
		if out, err := runDocket(args...); err != nil {
			return name, fmt.Errorf("%s is made; docket %s: %s", name, args[0], out)
		}
	}
	return name, nil
}

func boundedCommand(limit time.Duration, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

// carryOnTimeout bounds a 'bay sf carry-on' that the list runs. It may ask
// each login for its usage, copies the conversation, and waits for Claude to
// start in the new pane.
const carryOnTimeout = 3 * time.Minute

// carryOn carries on the session in a pane under another login.
func carryOn(p docket.PaneRef) (note string, err error) {
	dock, bayID, _ := strings.Cut(p.Bay, "/")
	self, err := selfProgram()
	if err != nil {
		return "", err
	}
	out, err := boundedCommand(carryOnTimeout, self, append(configArgs(), "surface", "carry-on", p.Pane, "--bay", bayID, "--dock", dock)...)
	text := strings.TrimSpace(string(out))
	if err != nil {
		if text == "" {
			text = err.Error()
		}
		return "", fmt.Errorf("%s/%s was not carried on: %s", p.Bay, p.Pane, strings.TrimPrefix(text, "Error: "))
	}
	return text, nil
}

// listWidth follows the width of the list's pane, to keep the width the
// list is given and not one that a change in the terminal's size gives it.
type listWidth struct {
	drawn  int // the list's width when it was last drawn
	window int // the width of the view's window at that time
	saved  int // the width saved for the next start
}

// changed is called when the list is drawn at a new width. window is the
// width of the view's window, and passing is true while the list is
// collapsed or has the window to itself. It returns a width to give the list back,
// or 0, and whether to save the new width.
func (w *listWidth) changed(width, window int, passing bool) (restore int, save bool) {
	w.drawn = width
	resized := window != w.window
	w.window = window
	switch {
	case passing:
		return 0, false
	case resized && w.saved >= docket.CollapsedBelow:
		if width != w.saved {
			return w.saved, false
		}
		return 0, false
	}
	w.saved = width
	return 0, true
}

func readKeys(keys chan<- string) {
	buf := make([]byte, 256)
	pending := ""
	for {
		n, err := os.Stdin.Read(buf)
		if err != nil {
			close(keys)
			return
		}
		var names []string
		names, pending = docket.ParseKeys(pending + string(buf[:n]))
		for _, name := range names {
			keys <- name
		}
	}
}

func runSidebar(view *docket.View, stateDir string) error {
	fd := int(os.Stdin.Fd())
	old, err := term.MakeRaw(fd)
	if err != nil {
		return fmt.Errorf("the sidebar needs a terminal: %w", err)
	}
	defer term.Restore(fd, old)
	// Use the alternate screen, hide the cursor, and ask for mouse presses
	// and for reports of the pane gaining and losing the keyboard.
	fmt.Print("\x1b[?1049h\x1b[?25l\x1b[?1000h\x1b[?1006h\x1b[?1004h")
	defer fmt.Print("\x1b[?1004l\x1b[?1006l\x1b[?1000l\x1b[?25h\x1b[?1049l")

	guard := &serverGuard{host: newHost(), dataFolder: bayPaths().DataDir, holds: listGuardHolds}
	view.Tmux = listTmux(guard)
	view.MarkBuild(os.Getenv("TMUX_PANE"))
	manifestPath := bayPaths().ManifestFile
	items, err := docket.LoadItemsWithBays(stateDir, manifestPath)
	if err != nil {
		return err
	}
	sidebar := docket.NewSidebar(items)
	sidebar.RefreshReviews(manifestPath)
	if order, err := docket.LoadRootOrder(stateDir); err == nil {
		sidebar.SetRootOrder(order)
	}
	sidebar.SetMissing(missingBays(items))
	var windows bayWindows
	marks := readTmuxMarks()
	busy := readBusy(windows.load())
	sidebar.SetWaiting(windows.waiting(marks))
	sidebar.SetPanes(windows.paneFacts(marks, busy.panes, time.Now()))
	sidebar.SetBusy(busy.bays)
	sidebar.SetRunning(windows.running)
	sidebar.SetStates(windows.states)
	sidebar.SetBlocks(windows.blocks)
	// The marks are kept in a file so that they outlast the list. A mark
	// whose item is closed or gone is forgotten.
	sidebar.SetMarks(loadMarks(stateDir))
	forgetMarks := func() {
		if sidebar.ForgetMarks() {
			_ = saveMarks(stateDir, sidebar.Marks())
		}
	}
	forgetMarks()
	sidebar.SetHotlist(loadHotlist(stateDir))
	sidebar.SetHotlistPlace(loadHotlistPlace(stateDir))
	saveHot := func() error {
		if err := saveHotlist(stateDir, sidebar.Hotlist()); err != nil {
			return err
		}
		return saveHotlistPlace(stateDir, sidebar.HotlistPlace())
	}
	forgetHotlist := func() {
		if sidebar.ForgetHotlist() {
			_ = saveHot()
		}
	}
	forgetHotlist()
	// A session starts in the background.
	started := make(chan startResult, 8)
	branches := make(chan branchResult, 8)
	openings := make(chan openingResult, 8)
	starts := startsInProgress{}
	// docket doctor checks docket's files after each load, in the
	// background, and the desk's row shows how many problems it finds. A
	// load during a check starts one more check when it ends.
	checked := make(chan int, 1)
	checking, again := false, false
	check := func() {
		if checking {
			again = true
			return
		}
		checking = true
		go func() {
			checked <- len(doctorFindings())
		}()
	}
	check()
	// When each bay was last worked in is read from the transcripts in the
	// background, and the ages are worked out after each scan and load.
	// The reminders are worked out with the ages, and the waits are
	// measured again after each scan.
	watch := newAgeWatch(stateDir)
	watch.follow(items, missingBays(items))
	go watch.run()
	dismissed := loadDismissed(stateDir)
	showAges := func() bool {
		now := time.Now()
		mergeDismissed(stateDir, dismissed)
		ages, reminders := watch.ages(now, dismissed)
		changed := sidebar.SetAges(docket.Levels(ages))
		return sidebar.SetReminders(reminders, now) || changed
	}
	showAges()
	// The list starts with the areas folded that were folded before, on
	// the row the right side still shows from before.
	state := loadViewState(bayPaths().DocketViewRow)
	sidebar.SetFolds(state.Folded)
	sidebar.SetTabs(state.Tabs)
	sidebar.ReturnTo(state.Row)
	state.Folded = sidebar.Folds()
	// The list starts at the width it had when it was last used. A width
	// the list is later given is saved, except a collapsed one and one a
	// zoomed pane gives it. When the terminal changes size, tmux changes
	// the list's width too; the saved width is then given back to it.
	view.ListPane = os.Getenv("TMUX_PANE")
	sidebar.SetFocused(view.HasKeyboard(false))
	if view.Width >= docket.CollapsedBelow {
		_ = view.SetWidth(view.Width)
	}
	widths := listWidth{drawn: view.Width, saved: view.Width, window: view.WindowWidth()}
	// What a key has to tell the person is shown for a few seconds across
	// the bottom row of the terminal, from whichever side the key came,
	// and whether or not the list can be seen. The list has no line for it.
	flash := func(text string) {
		if text == "" {
			return
		}
		showMessage(noticeMillis, strings.Join(strings.Fields(text), " "))
	}
	note := ""
	shownOnce := false // the list has shown a row since it started
	// The header is drawn again when the right side shows something else,
	// and at each tick, as a mark, a branch or the width may have changed.
	drawHeader := func() {
		sidebar.SetTabShown(view.Tab() != "")
		_ = view.SetHeader(sidebar.Header(view.Tab(), windows.tabs))
	}
	view.HeaderFor = func(row docket.Row, tab string) docket.Header {
		return sidebar.HeaderFor(row, tab, windows.tabs)
	}
	// showRow shows the cursor's row on the right side. After !, the desk's
	// row shows the status page for the whole tree, whatever the right side
	// shows for other rows.
	// closed is a tab whose window has closed while the right side showed
	// it, and beside the tab to show once the item no longer has it.
	var closed, beside string
	showRow := func(focus bool) {
		closed = ""
		page := view.Page
		view.Page = page || sidebar.AtWholeTree()
		shown, err := view.Show(sidebar.Shown(), focus)
		view.Page = page
		note = shown
		if err != nil {
			note = err.Error()
		} else {
			shownOnce = true
			sidebar.Showed()
			state.Row, state.Tabs = sidebar.ShownKey(), sidebar.Tabs()
			_ = saveViewState(bayPaths().DocketViewRow, state)
			if view.DrewHeader() {
				sidebar.SetTabShown(view.Tab() != "")
			} else {
				drawHeader()
			}
		}
	}
	// A prompt whose keys the list cannot show is shown in full on the
	// terminal's bottom row, until the key is pressed.
	showPrompt := func() {
		if sidebar.PromptMessage(true) == "" {
			return
		}
		if prompt := sidebar.PromptMessage(view.ListHidden()); prompt != "" {
			showMessage(0, prompt)
		}
	}
	draw := func() {
		width, height, err := term.GetSize(fd)
		if err != nil {
			width, height = docket.SidebarWidth, 40
		}
		lines, cursor := sidebar.RenderLines(width, height)
		if err == nil && width != widths.drawn {
			restore, save := widths.changed(width, view.WindowWidth(), sidebar.Collapsed() || view.FillsWindow())
			if restore > 0 {
				_ = view.SetWidth(restore)
			}
			if save {
				_ = saveWidth(bayPaths().DocketViewWidth, oldWidthFile(stateDir), width)
			}
		}
		var b strings.Builder
		b.WriteString("\x1b[H")
		for k, line := range lines {
			text := line.String()
			pad := strings.Repeat(" ", max(0, width-docket.TextWidth(text)))
			switch {
			case k == cursor:
				b.WriteString("\x1b[7m" + text + pad + "\x1b[0m")
			case line.Shown:
				b.WriteString(shownStyle + text + pad + "\x1b[0m")
			case line.Twin:
				b.WriteString(styledOn(line, twinStyle) + pad + "\x1b[0m")
			case line.Bar:
				b.WriteString(barStyle)
				for _, span := range line.Spans {
					b.WriteString(barSpan(span))
				}
				b.WriteString(pad + "\x1b[0m")
			default:
				b.WriteString(styled(line))
			}
			b.WriteString("\x1b[K")
			if k < len(lines)-1 {
				b.WriteString("\r\n")
			}
		}
		fmt.Print(b.String())
	}
	// docket rewrites the stamp whenever it changes an item.
	// closing has the tabs that Option-W is closing, and since when. The
	// list leaves them out from the key press on, until the close ends or
	// gives up.
	closing := map[string]time.Time{}
	defer takeClosing(view.Tmux, view.ListPane)()
	itemsChanged := newItemsWatch(manifestPath, filepath.Join(stateDir, "changed"))
	reload := func() {
		sidebar.RefreshReviews(manifestPath)
		items, err := docket.LoadItemsWithBays(stateDir, manifestPath)
		if err != nil {
			flash(err.Error())
			return
		}
		itemsChanged.read()
		for ref := range closing {
			items = docket.WithoutBay(items, ref)
		}
		sidebar.SetItems(items)
		if order, err := docket.LoadRootOrder(stateDir); err == nil {
			sidebar.SetRootOrder(order)
		}
		missing := missingBays(items)
		sidebar.SetMissing(missing)
		watch.follow(items, missing)
		showAges()
		forgetMarks()
		forgetHotlist()
		check()
	}

	// A double click is timed when its presses are read, so that the time
	// the list takes to show a row does not count.
	read, keys := make(chan string), make(chan string, 64)
	go readKeys(read)
	go func() {
		var clicks docket.DoubleClicks
		for key := range read {
			keys <- clicks.Name(key, time.Now())
		}
		close(keys)
	}()
	resized := make(chan os.Signal, 1)
	signal.Notify(resized, syscall.SIGWINCH)
	viewRunning = newLiveRunning()
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()

	jobs := newListJobs()
	// While the list closes, starts or carries on something, or while an
	// opening is edited, 'bay docket view' does not start the list again.
	editing := 0
	markBusy := func() {
		doing := jobs.doing
		switch {
		case doing != "":
		case len(starts) > 0:
			doing = "starting a session"
		case editing > 0:
			doing = "an opening is being edited"
		}
		view.MarkBusy(view.ListPane, doing)
	}
	jobs.changed = markBusy
	markBusy()
	var shows putOff
	// settle carries out what an event asks of the right side, then shows
	// the note and the prompt.
	settle := func(action docket.Action) {
		if action == docket.Show || action == docket.ShowAndFocus {
			showRow(action == docket.ShowAndFocus)
			// A collapsed list, or one hidden by a zoomed right
			// pane, cannot show where the cursor is, so the row's
			// name is shown for a moment.
			if note == "" && (sidebar.Collapsed() || view.ListHidden()) {
				row := sidebar.Current()
				note = row.Name
				if row.Area {
					note = "area: " + row.Name
				}
			}
		}
		flash(note)
		note = ""
		showPrompt()
	}
	draw()
	for {
		select {
		case key, ok := <-keys:
			if !ok {
				return nil
			}
			// These events move no row. Each still settles a show put off
			// while it waited behind them.
			if key == "focus-in" || key == "focus-out" || key == "ctrl-c" || strings.HasPrefix(key, "release:") {
				switch {
				case key == "ctrl-c":
					// The view's tmux keys send keys to this pane, so the
					// list keeps running.
					note = "the list keeps running; ? shows how to leave the view"
				case strings.HasPrefix(key, "release:"):
					// The list acts on a mouse press, so its release
					// does nothing.
				default:
					sidebar.SetFocused(key == "focus-in")
				}
				if action := shows.after(docket.None, len(keys)); action != docket.None || note != "" {
					settle(action)
				}
				draw()
				continue
			}
			note = ""
			if key == "S" {
				sidebar.SetStartFacts(startFacts.load())
			}
			var action docket.Action
			if press, at, _ := strings.Cut(key, ":"); press == "click" || press == "double" {
				line, column, _ := strings.Cut(at, ":")
				l, _ := strconv.Atoi(line)
				c, _ := strconv.Atoi(column)
				if press == "double" {
					action = sidebar.DoubleClick(l, c)
				} else {
					action = sidebar.Click(l, c)
				}
			} else {
				held := sidebar.SecondOpening()
				action = sidebar.Key(key)
				// An opening whose question was given up is not kept.
				releaseOpening(held, sidebar.SecondOpening(), action)
			}
			note = sidebar.Notice()
			if folds := sidebar.Folds(); !slices.Equal(folds, state.Folded) {
				state.Folded = folds
				_ = saveViewState(bayPaths().DocketViewRow, state)
			}
			if action == docket.Quit {
				// Leave the view without closing it: return the terminal
				// to the tmux session it came from, or detach it when it
				// came from outside tmux. The list keeps running.
				if client, err := view.OuterClient(); err != nil {
					note = err.Error()
				} else if _, err := realTmux("switch-client", "-c", client, "-l"); err != nil {
					if _, err := realTmux("detach-client", "-t", client); err != nil {
						note = err.Error()
					}
				}
				action = docket.None
			}
			var err error
			switch action {
			case docket.Help:
				err = showKeys(stateDir)
			case docket.NewItem:
				err = openItemPopup(rowItem(sidebar.Current().Name))
				reload()
			case docket.State:
				view.Page = !view.Page
				action = docket.Show
			case docket.Window:
				view.Page = false
				action = docket.ShowAndFocus
			case docket.ShowTab:
				view.Page = false
				action = docket.Show
			case docket.TabClosing:
				was, now := closing, tabsClosing(view.Tmux)
				closing = map[string]time.Time{}
				for _, ref := range now {
					closing[ref] = cmp.Or(was[ref], time.Now())
				}
				shownTab, next := view.Tab(), ""
				_, closes := closing[shownTab]
				if closes {
					next = sidebar.TabBeside(shownTab)
				}
				reload()
				// A tab that was kept is shown again.
				kept := ""
				for ref := range was {
					if _, still := closing[ref]; !still && sidebar.HasTab(ref) {
						kept = ref
					}
				}
				switch {
				case closes:
					sidebar.SetTab(next)
					action = docket.Show
				case kept != "":
					sidebar.SetTab(kept)
					action = docket.Show
				default:
					drawHeader()
					action = docket.None
				}
			case docket.StatusOf:
				view.Page = true
				action = docket.Show
			case docket.Collapse:
				err = view.Collapse()
			case docket.Expand:
				err = view.SetWidth(sidebar.FullWidth())
			case docket.ResetWidth:
				err = view.SetWidth(docket.SidebarWidth)
			case docket.MarksChanged:
				err = saveMarks(stateDir, sidebar.Marks())
			case docket.HotlistChanged:
				err = saveHot()
			case docket.Dismiss:
				item := sidebar.DismissRequest()
				dismissed[item] = time.Now()
				err = saveDismissed(stateDir, dismissed, sidebar.Items())
				showAges()
				note = item + "'s reminder is dismissed until an agent's turn there ends again"
			case docket.MoveSibling:
				item, flag, sibling := sidebar.SiblingRequest()
				out, runErr := exec.Command("docket", "set", item, flag, sibling).CombinedOutput()
				if runErr != nil {
					err = fmt.Errorf("docket set %s %s %s: %s", item, flag, sibling, strings.TrimSpace(string(out)))
				} else {
					note = item + " moved " + strings.TrimPrefix(flag, "--") + " " + sibling
					reload()
				}
			case docket.CloseItem:
				keep, ignored := sidebar.CloseOptions()
				item, outcome, reason := sidebar.CloseRequest()
				args := closeArgs(item, outcome, reason, keep, ignored)
				out, runErr := exec.Command("docket", args...).CombinedOutput()
				if runErr != nil {
					err = fmt.Errorf("docket close %s: %s", item, strings.TrimSpace(string(out)))
				} else {
					note = closedNotice(item, outcome, keep, len(sidebar.BaysOf(item)), sidebar.UndismissedOf(item))
					reload()
				}
				if len(ignored) > 0 {
					// The right side leaves the page of open entries.
					action = docket.Show
				}
			case docket.ShowOpenEntries:
				if err = view.ShowPage(sidebar.Shown(), view.StatusCommand(sidebar.Asked())+" --closing"); err == nil {
					sidebar.Showed()
				}
			case docket.InspectFinish:
				row := sidebar.Current()
				name, _, _ := strings.Cut(row.Name, " ")
				bays := sidebar.BaysOf(name)
				note = jobs.start("checking "+name, func() func() string {
					f := inspectFinish(row, func(string) []string { return bays })
					return func() string {
						return askIfThere(sidebar, row.Name, func() { sidebar.AskFinish(f) })
					}
				})
			case docket.FinishClose:
				f := sidebar.FinishRequest()
				note = jobs.start("closing "+f.Item, func() func() string {
					done, err := finishClose(f)
					return func() string {
						reload()
						return noteOf(done, err)
					}
				})
			case docket.StartSession:
				r := sidebar.StartRequest()
				var begin bool
				if note, begin = starts.begin(r); begin {
					markBusy()
					go func() { started <- startSession(r) }()
				}
			case docket.CarryOn:
				p := sidebar.CarryOnRequest()
				note = jobs.start("carrying on "+p.Bay+"/"+p.Pane, func() func() string {
					done, err := carryOn(p)
					return func() string {
						reload()
						return noteOf(done, err)
					}
				})
			case docket.EditOpening:
				r := sidebar.EditRequest()
				editing++
				markBusy()
				go func() { openings <- openingInPopup(r) }()
			case docket.CheckBranch:
				ask := sidebar.StartAsk()
				go func() { branches <- checkBranch(ask) }()
			case docket.Reopen:
				item, level := sidebar.ReopenRequest()
				out, runErr := runDocket("reopen", item, "--level", level)
				if runErr != nil {
					err = fmt.Errorf("docket reopen %s: %s", item, out)
				} else {
					note = item + " is open again, at " + level
					// Docket names the closed items above it that it opened.
					if _, above, ok := strings.Cut(out, "; "); ok {
						note += "; " + above
					}
					reload()
					action = sidebar.GoTo(item)
				}
			case docket.FollowUp:
				var name string
				name, err = followUp(sidebar.FollowUpRequest())
				reload()
				if name != "" {
					note = name + " is made"
					action = sidebar.GoTo(name)
				}
			case docket.Deeper, docket.Nearer:
				item, level, ok := sidebar.LevelChange(action)
				switch {
				case item == "":
					note = "only an item has a level"
				case !ok:
					note = item + " is already at that end"
				default:
					out, runErr := exec.Command("docket", "set", item, "--level", level).CombinedOutput()
					if runErr != nil {
						err = fmt.Errorf("docket set %s --level %s: %s", item, level, strings.TrimSpace(string(out)))
					} else {
						note = item + " is now " + level
						reload()
					}
				}
			}
			if err != nil {
				note = err.Error()
			}
			if action != docket.Show && action != docket.ShowAndFocus {
				action = docket.None
			}
			settle(shows.after(action, len(keys)))
		case b := <-branches:
			sidebar.BranchChecked(b.ask, b.unmerged)
			showPrompt()
		case o := <-openings:
			o.settle(sidebar.OpeningEdited(o.req, o.file, o.ok))
			editing--
			markBusy()
			flash(o.note)
			showPrompt()
		case r := <-started:
			starts.end(r.key)
			markBusy()
			reload()
			if r.ok && sidebar.CanShowStarted(r.item) && (r.role == "" || sidebar.GoToBay(r.item, r.bay)) {
				view.Page = false
				sidebar.ShowCurrent()
				showRow(false)
			}
			if note == "" || !r.ok {
				note = r.note
			}
			flash(note)
			note = ""
			showPrompt()
		case done := <-jobs.done:
			flash(jobs.finish(done))
			showPrompt()
		case <-watch.scanned:
			if !showAges() {
				continue
			}
		case <-resized:
			drawHeader()
		case n := <-checked:
			checking = false
			if again {
				again = false
				check()
			}
			if !sidebar.SetProblems(n) {
				continue
			}
		case <-tick.C:
			go guard.refresh()
			if session, err := view.KeepViewer(); err == nil && session != "" {
				flash("the right side showed " + session + "; it shows the item's window again")
			}
			marks := readTmuxMarks()
			busy := readBusy(windows.load())
			changed := sidebar.SetWaiting(windows.waiting(marks))
			changed = sidebar.SetPanes(windows.paneFacts(marks, busy.panes, time.Now())) || changed
			changed = sidebar.SetBusy(busy.bays) || changed
			changed = sidebar.SetRunning(windows.running) || changed
			changed = sidebar.SetStates(windows.states) || changed
			changed = sidebar.SetBlocks(windows.blocks) || changed
			// The list starts on the row the right side showed before. At
			// its first tick, once the view's panes are made, it shows
			// that row again, as its window may have changed while no list
			// ran. When that row could not be found, the right side asks
			// for a row to be chosen.
			if !shownOnce {
				shownOnce = true
				switch {
				case sidebar.Showing() == "":
					if err := view.ShowPage(docket.Row{}, docket.StatusWelcome); err != nil {
						flash(err.Error())
					}
				case sidebar.ShowsOther() == "":
					settle(docket.Show)
				}
				changed = true
			}
			// The right side's window can change without the list: it
			// closes, and tmux shows another window of the right pane's
			// session. The right side is made to show its row again.
			tab := view.Tab()
			if restored, shown, err := view.Restore(); restored {
				if tab != "" && view.Tab() == "" {
					closed, beside = tab, sidebar.TabBeside(tab)
				}
				if err != nil {
					shown = err.Error()
				}
				flash(strings.TrimSpace("the right side's window changed, so it shows its row again. " + shown))
			}
			// A close that ended without a word no longer hides its tab.
			for ref, since := range closing {
				if time.Since(since) > closingFor {
					delete(closing, ref)
					forgetClosing(view.Tmux, ref)
					itemsChanged.due = true
				}
			}
			if itemsChanged.stale() {
				reload()
				changed = true
			} else {
				changed = sidebar.RefreshReviews(manifestPath) || changed
			}
			if closed != "" && !sidebar.HasTab(closed) && beside != "" && sidebar.ShowsOther() == "" {
				sidebar.SetTab(beside)
				settle(docket.Show)
				changed = true
			}
			drawHeader()
			if !changed {
				continue
			}
		}
		draw()
	}
}

// lookupBay returns the bay named "dock/bay" in the manifest, or nil.
// bayLinkWatch reports when the links between bays and items in bay's
// manifest change. The manifest is rewritten often for other reasons, so
// the links are compared, not the file's time alone.
type bayLinkWatch struct {
	path  string
	read  time.Time
	links string
}

// changed reads the manifest when its file has changed and reports whether
// its links differ from those of the last call.
func (w *bayLinkWatch) changed() bool {
	changed, err := manifest.ChangedAt(w.path)
	if err != nil || changed.Equal(w.read) {
		return false
	}
	m, err := manifest.Load(w.path)
	if err != nil {
		return false
	}
	w.read = changed
	var b strings.Builder
	for _, l := range docket.BayLinksFromManifest(m) {
		b.WriteString(l.Ref + "\t" + l.Item + "\t" + l.Role + "\n")
	}
	if b.String() == w.links {
		return false
	}
	w.links = b.String()
	return true
}

func lookupBay(manifestFile, ref string) *manifest.Bay {
	dockName, bayID, ok := strings.Cut(ref, "/")
	if !ok {
		return nil
	}
	m, err := manifest.Load(manifestFile)
	if err != nil {
		return nil
	}
	dock := m.FindDock(dockName)
	if dock == nil {
		return nil
	}
	return dock.FindBayByID(bayID)
}

// viewBayKeys lists bay's own keys for the docket view to bind again. In
// place of the chord that Option+o begins, and its key tables, the view has
// a popup.
func viewBayKeys() []docket.BayKey {
	var keys []docket.BayKey
	for _, kb := range bayKeybindings {
		if kb.table != "" {
			continue
		}
		if kb.key == "M-o" {
			keys = append(keys, docket.BayKey{Key: kb.key, Command: agentPopupCommand, Verb: agentPopupVerb})
			continue
		}
		if kb.key == "M-c" {
			keys = append(keys, docket.BayKey{Key: kb.key, Command: itemPopupCommand, Verb: itemPopupVerb, Always: true})
			continue
		}
		keys = append(keys, docket.BayKey{
			Table: kb.table, Key: kb.key, Command: kb.cmd,
			Tmux: kb.isTmuxCommand, Verb: kb.tmuxVerb, Global: kb.global,
		})
	}
	return keys
}

// putOff decides when the list shows the cursor's row. While more keys
// wait, only the cursor moves, so a held key does not show every row it
// passes. The row is shown after the last key waiting, whatever that key
// is: a mouse release or a focus report settles a show as a key does.
type putOff struct {
	owed bool // the cursor moved and its row has not been shown
}

// after returns what to do once an event that asked for action is
// handled, given how many keys wait behind it.
func (p *putOff) after(action docket.Action, waiting int) docket.Action {
	switch {
	case action == docket.Show && waiting > 0:
		p.owed = true
		return docket.None
	case action == docket.None && p.owed && waiting == 0:
		action = docket.Show
	}
	if action == docket.Show || action == docket.ShowAndFocus {
		p.owed = false
	}
	return action
}
