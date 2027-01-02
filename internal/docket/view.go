package docket

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/commonfabric/bay/internal/tmux"
)

// Names of the tmux objects the view uses.
const (
	// The sessions' names begin with "_", which bay refuses for a dock.
	ViewSession  = tmux.ViewSession // holds the window with the sidebar
	ViewWindow   = "view"           //
	ItemSession  = "_docket-item"   // holds the window the right side shows
	StatusWindow = "status"         // the window that shows status pages
	DeskSession  = "_docket-desk"   // holds the desk agent's window
	DeskWindow   = "desk"           //
	KeyTable     = "docket"         // key table of clients attached to ViewSession
	SidebarWidth = 36
	// A leading "=" makes tmux match the session name exactly. Without it
	// "_docket" also matches "_docket-desk".
	sidebarPane   = "=" + ViewSession + ":" + ViewWindow + ".{left}"
	viewerPane    = "=" + ViewSession + ":" + ViewWindow + ".{right}"
	statusTarget  = "=" + ItemSession + ":" + StatusWindow
	deskTarget    = "=" + DeskSession + ":" + DeskWindow
	viewTarget    = "=" + ViewSession + ":" + ViewWindow
	itemTarget    = "=" + ItemSession + ":"
	StatusWelcome = "printf 'Choose an item in the list on the left.\\n'; exec cat"
	// The ends of the commands that start the sidebar and the client in
	// the right pane.
	sidebarSuffix = " docket sidebar"
	clientAttach  = "attach-session -t '=" + ItemSession + "'"
)

// oldClientAttach are the ends of that command under the session's earlier
// names. A client started so follows the session when it is renamed.
var oldClientAttach = []string{"attach-session -t '=docket-aux'", "attach-session -t '=_docket-aux'"}

// Tmux runs one tmux command and returns its standard output.
type Tmux func(args ...string) (string, error)

// View arranges the tmux session that shows the sidebar on the left and,
// on the right, the window of whichever item is chosen.
//
// The right pane runs a second tmux client attached to ItemSession. Showing
// an item links the item's window into ItemSession and selects it there. A
// linked window is the same window in both sessions, so it keeps its panes
// and keys typed in the right pane reach it. Each session has its own
// current window, so choosing an item does not move the item's own
// session, and that session's status line is not shown. ItemSession holds
// the status window and at most one linked window.
type View struct {
	Tmux Tmux
	// SidebarCommand is the shell command that runs the sidebar.
	SidebarCommand string
	// Build names the build of the program that SidebarCommand runs, or is
	// nil or returns "" when it is not known.
	Build func() string
	// Notice is why Setup changed nothing, or "".
	Notice string
	// TmuxCommand is the shell command for tmux, used to start the client
	// in the right pane.
	TmuxCommand string
	// BayWindow returns the tmux window of a bay given as "dock/bay", and
	// false when the bay is unknown or has no window.
	BayWindow func(ref string) (string, bool)
	// StatusCommand is the shell command that shows the status page of an
	// item or area.
	StatusCommand func(item string) string
	// RoundCommand is the shell command that shows the page of a headless
	// round, given as its number. bayRow is the row of the list that shows
	// the window of the round's bay, or empty when none does.
	RoundCommand func(round, bayRow string) string
	// Page is set while the right side shows the status page of the row
	// under the cursor in place of the row's window. A row with no window
	// shows its status page whether or not Page is set.
	Page bool
	// BayDir returns the folder of a bay given as "dock/bay", and false
	// when the bay is unknown.
	BayDir func(ref string) (string, bool)
	// HeaderFor, if set, returns the header for a row that is about to be
	// shown. tab is the bay whose window is shown, or "" for a status page.
	HeaderFor func(row Row, tab string) Header
	// BayKeys are bay's own tmux keys. The view binds them again so that
	// they act on the bay shown on the right.
	BayKeys []BayKey
	// StartDesk starts the desk agent's window when it is not running.
	StartDesk func() error
	// Width is the width a newly started sidebar is given: the width saved
	// from the last time the list was used. 0 means SidebarWidth.
	Width int
	// ListPane is the id of the list's own pane, such as "%3", when the
	// list itself runs the View. The other commands find the list's pane.
	ListPane string
	// last is what the right side was last made to show, and window the
	// id of the window that shows it. window is "" before anything is
	// shown.
	last   display
	window string
	// tab is the bay whose window the right side shows, as dock/bay, or ""
	// while it shows a status page or the desk.
	tab string
	// drewHeader says that the last show drew the header.
	drewHeader bool
	// noWindow says that the bay of tab has no window.
	noWindow bool
}

// display is what one call of show put on the right side.
type display struct {
	row     Row
	command string
	page    bool
}

// ListTarget returns the tmux target of the list's pane, for a program
// that sends the list keys.
func (v *View) ListTarget() string { return v.listTarget() }

// HasKeyboard reports whether the keyboard is in the list's pane, or, for
// right, in the right side. It is true when tmux cannot say.
func (v *View) HasKeyboard(right bool) bool {
	pane := v.listTarget()
	if right {
		pane = viewerPane
	}
	out, err := v.Tmux("display-message", "-p", "-t", pane, "#{pane_active}")
	return err != nil || strings.TrimSpace(out) != "0"
}

// listTarget returns the tmux target of the list's pane.
func (v *View) listTarget() string {
	if v.ListPane != "" {
		return v.ListPane
	}
	return sidebarPane
}

// windowID returns the id of a window, and "" when it does not exist.
// target is a window id such as "@7", or one of the "=session:window"
// targets above.
func (v *View) windowID(target string) string {
	out, err := v.Tmux("list-windows", "-a", "-F", "#{window_id} =#{session_name}:#{window_name}")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(out, "\n") {
		id, name, _ := strings.Cut(strings.TrimSpace(line), " ")
		if id == target || name == target {
			return id
		}
	}
	return ""
}

// has reports whether a window exists.
func (v *View) has(target string) bool {
	return v.windowID(target) != ""
}

// inDock reports whether the window is one of the dock session's windows.
// A window id kept from before a tmux server restart can name another
// session's window.
func (v *View) inDock(dock, window string) bool {
	out, err := v.Tmux("list-windows", "-t", "="+dock, "-F", "#{window_id}")
	if err != nil {
		return false
	}
	for _, id := range strings.Fields(out) {
		if id == window {
			return true
		}
	}
	return false
}

// itemWindows returns the ids of the windows in ItemSession.
func (v *View) itemWindows() ([]string, error) {
	out, err := v.Tmux("list-windows", "-t", itemTarget, "-F", "#{window_id}")
	if err != nil {
		return nil, fmt.Errorf("list the right pane's windows: %w", err)
	}
	return strings.Fields(out), nil
}

// ensureItemSession starts the right pane's session when it is not running, as
// when it has been killed, and reports whether it started or
// renamed it.
func (v *View) ensureItemSession() (started bool, err error) {
	if v.has(statusTarget) {
		return false, nil
	}
	if v.renameOldSessions() {
		return true, nil
	}
	if _, err := v.Tmux("has-session", "-t", "="+ItemSession); err == nil {
		if _, err := v.Tmux("new-window", "-d", "-t", itemTarget, "-n", StatusWindow, StatusWelcome); err != nil {
			return false, fmt.Errorf("start the status window: %w", err)
		}
		return true, nil
	}
	if _, err := v.Tmux("new-session", "-d", "-s", ItemSession, "-n", StatusWindow, StatusWelcome); err != nil {
		return false, fmt.Errorf("start the status window: %w", err)
	}
	if _, err := v.Tmux("set-option", "-t", itemTarget, "status", "on"); err != nil {
		return true, fmt.Errorf("show the header: %w", err)
	}
	return true, nil
}

// setItemSession sets the options and keys of the right pane's session.
func (v *View) setItemSession() error {
	// The status window stays when the record's pager is quit, so the
	// next item's record can be shown in it.
	if _, err := v.Tmux("set-option", "-w", "-t", statusTarget, "remain-on-exit", "on"); err != nil {
		return fmt.Errorf("keep the status window: %w", err)
	}
	// The session's status line is the header, on the first row of the
	// right side.
	opts := [][2]string{{"status", "on"}, {"status-position", "top"}}
	if text, err := v.Tmux("show-options", "-qv", "-t", itemTarget, headerOption); err != nil || strings.TrimSpace(text) == "" {
		opts = append(opts, [2]string{headerOption, Header{}.Format(0)})
	}
	for _, opt := range opts {
		if _, err := v.Tmux("set-option", "-t", itemTarget, opt[0], opt[1]); err != nil {
			return fmt.Errorf("set %s of the header: %w", opt[0], err)
		}
	}
	return v.bindItemPrefix()
}

// headerOption is the tmux option that holds the header's text.
const headerOption = "status-format[0]"

// Tab returns the bay whose tab the right side shows, as dock/bay, or ""
// while it shows a status page or the desk.
func (v *View) Tab() string { return v.tab }

// DrewHeader reports whether the last Show drew the header that HeaderFor
// gave.
func (v *View) DrewHeader() bool { return v.drewHeader }

// TabOpened reports whether the tab shown had no window when it was shown,
// and its bay has one now.
func (v *View) TabOpened() bool {
	if v.tab == "" || !v.noWindow {
		return false
	}
	_, ok := v.BayWindow(v.tab)
	return ok
}

// SetHeader draws the header, in the columns the right side has now.
func (v *View) SetHeader(h Header) error {
	out, err := v.Tmux("display-message", "-p", "-t", viewerPane, "#{pane_width}", ";", "show-options", "-qv", "-t", itemTarget, headerOption)
	if err != nil {
		return err
	}
	columns, drawn, _ := strings.Cut(out, "\n")
	width, err := strconv.Atoi(strings.TrimSpace(columns))
	if err != nil {
		return fmt.Errorf("read the right side's width: %w", err)
	}
	text := h.Format(width)
	if text == strings.TrimSuffix(drawn, "\n") {
		return nil
	}
	_, err = v.Tmux(tmux.CommandLine([]string{"set-option", "-t", itemTarget, headerOption, text})...)
	return err
}

// oldSessions are the names that the view's sessions, and the windows they
// are known by, had in earlier versions, and their names now.
var oldSessions = []struct{ session, window, toSession, toWindow string }{
	{"docket", ViewWindow, ViewSession, ViewWindow},
	{"docket-aux", "record", ItemSession, StatusWindow},
	{"_docket-aux", "record", ItemSession, StatusWindow},
	{"docket-desk", DeskWindow, DeskSession, DeskWindow},
}

// oldItemKeyTables are the key tables of the right side's session under its
// earlier names.
var oldItemKeyTables = []string{"docket-aux", "docket-aux-prefix"}

// renameOldSessions gives a session of the view that still has an old name
// its name now, so that what runs in it, such as the desk's agent, keeps
// running. A session whose new name is in use stays as it is. It reports
// whether it renamed the right side's session.
func (v *View) renameOldSessions() (item bool) {
	for _, s := range oldSessions {
		old := "=" + s.session + ":" + s.window
		if !v.has(old) {
			continue
		}
		if _, err := v.Tmux("has-session", "-t", "="+s.toSession); err == nil {
			continue
		}
		// The session and the window are renamed in one step. The session
		// comes first: when tmux refuses it, the window keeps its name. A
		// session that has a window of the new name keeps both windows.
		args := []string{"rename-session", "-t", "=" + s.session, s.toSession}
		if s.window != s.toWindow && !v.has("="+s.session+":"+s.toWindow) {
			args = append(args, ";", "rename-window", "-t", "="+s.toSession+":"+s.window, s.toWindow)
		}
		if _, err := v.Tmux(args...); err == nil && s.toSession == ItemSession {
			item = true
			for _, table := range oldItemKeyTables {
				_, _ = v.Tmux("unbind-key", "-q", "-a", "-T", table)
			}
		}
	}
	return item
}

// Setup creates what is missing of the two sessions and their panes, and
// sets the keys. It changes nothing that is already in place, so it is
// safe to run again.
func (v *View) Setup() error {
	stale, keep := v.otherList()
	if keep != "" {
		v.Notice = "the docket view is as it was, because " + keep
		return nil
	}
	renamed := v.renameOldSessions()
	if _, err := v.ensureItemSession(); err != nil {
		return err
	}
	if !v.has(viewTarget) {
		// The session can outlast its view window, as when another window
		// was made in it. The view window is then made in that session.
		start := []string{"new-session", "-d", "-s", ViewSession, "-n", ViewWindow, v.SidebarCommand}
		if _, err := v.Tmux("has-session", "-t", "="+ViewSession); err == nil {
			start = []string{"new-window", "-d", "-t", "=" + ViewSession + ":", "-n", ViewWindow, v.SidebarCommand}
		}
		if _, err := v.Tmux(start...); err != nil {
			return fmt.Errorf("start the sidebar: %w", err)
		}
	}
	pane, err := v.ensureViewer()
	if err != nil {
		return err
	}
	if renamed || stale {
		// The keys that Setup binds and the list that reads them come from
		// one build. A list of another build can take a key for something
		// else, or look for a session under its old name.
		if _, err := v.Tmux("respawn-pane", "-k", "-t", pane, v.SidebarCommand); err != nil {
			return fmt.Errorf("start the list again: %w", err)
		}
	}
	// The view's sessions show tmux's messages on the bottom row of the
	// terminal, wherever the status line of the bay sessions is. The
	// option is set on these sessions only.
	for _, opt := range [][2]string{{"key-table", KeyTable}, {"prefix", "None"}, {"prefix2", "None"}, {"status", "off"}, {"status-position", "bottom"}} {
		if _, err := v.Tmux("set-option", "-t", "="+ViewSession+":", opt[0], opt[1]); err != nil {
			return fmt.Errorf("set %s: %w", opt[0], err)
		}
	}
	// Clients attached to the view session use the docket key table. A key
	// with no binding there goes to the pane, so in the right pane it
	// reaches the second client and the window it shows.
	//
	//
	// The keys that act on the list from either pane send it function
	// keys. They work while the list is collapsed and while a pane of the
	// view is zoomed. They name the list's pane by its id, so they do
	// nothing once the list has exited.
	list := func(key string) []string {
		return []string{"send-keys", "-t", pane, key}
	}
	draws := tmux.ServerDrawsUnderMessages(v.Tmux)
	message := func(text string) []string { return tmux.MessageArgs(draws, text) }
	binds := [][]string{
		// The small letters change what the right side shows, and the
		// keyboard stays where it is: Option-j and Option-k step the list,
		// Option-h and Option-l the tabs of the item shown.
		append([]string{"M-j"}, list("F5")...),
		append([]string{"M-k"}, list("F6")...),
		{"M-h", "send-keys", "-t", pane, "F12", "T", "<"},
		{"M-l", "send-keys", "-t", pane, "F12", "T", ">"},
		// The capitals move the keyboard between the panes on the screen.
		// Option-J and Option-K go on to the right side's client, which
		// moves between the panes of the window shown.
		{"M-J", "select-pane", "-t", viewerPane, "\\;", "send-keys", "-t", viewerPane, "M-J"},
		{"M-K", "select-pane", "-t", viewerPane, "\\;", "send-keys", "-t", viewerPane, "M-K"},
		{"M-H", "select-pane", "-t", pane},
		{"M-L", "select-pane", "-t", viewerPane},
		// Option-r moves to the next row that needs the person. Option-g
		// and Option-/ move to the list and start a search.
		{"M-r", "send-keys", "-t", pane, "F12", "r"},
		// Option-, and Option-. go back and forward through the rows that
		// jumps left, as , and . do in the list.
		{"M-,", "send-keys", "-t", pane, "F12", ","},
		{"M-.", "send-keys", "-t", pane, "F12", "."},
		// Option-- goes to the row's parent.
		{"M--", "send-keys", "-t", pane, "F12", "-"},
		// Option-! goes to the status page for the whole tree, and back.
		{"M-!", "send-keys", "-t", pane, "F12", "!"},
		{"M-g", "select-pane", "-t", pane, "\\;", "send-keys", "-t", pane, "F12", "/"},
		{"M-/", "select-pane", "-t", pane, "\\;", "send-keys", "-t", pane, "F12", "/"},
		// Bay's command palette is not offered in the view.
		append([]string{"M-p"}, message("not in the docket view")...),
		append([]string{"M-N"}, list("F9")...),
		append([]string{"M-P"}, list("F10")...),
		append([]string{"M-Space"}, list("F7")...),
		// Switch the right side between the row's status page and its window.
		append([]string{"M-?"}, list("F8")...),
		// Collapse the list and move to the right side, or expand it.
		append([]string{"M-B"}, list("F11")...),
		// Option and a digit go to that row of the hotlist: the list is
		// sent F12, then the digit.
		// Bookmarks: the next key is read in a table of its own, which
		// sends the list F12, the list's key and the mark.
		append([]string{"M-'", "switch-client", "-T", markGoTable, "\\;"}, message("go to a mark: press its letter, or ' to go back")...),
		append([]string{"M-M", "switch-client", "-T", markSetTable, "\\;"}, message("mark the shown row: press a letter")...),
		// Dragging the line between the panes changes the list's width,
		// and a double click on that line gives it the first width again.
		{"MouseDrag1Border", "resize-pane", "-M"},
		{"DoubleClick1Border", "resize-pane", "-t", pane, "-x", fmt.Sprint(SidebarWidth)},
		// Option-d moves the keyboard to the other side.
		{"M-d", "if-shell", "-F", "#{pane_at_left}", "select-pane -t '" + viewerPane + "'", "select-pane -t '" + pane + "'"},
		// Leave the view: go back to the session the terminal came from,
		// or detach when it came from outside tmux.
		{"M-D", "if-shell", "-F", "#{client_last_session}", "switch-client -l", "detach-client"},
		// A mouse press moves the keyboard to the pane under it and is
		// passed on to that pane. The backslash keeps both commands in
		// the binding; a bare ";" would end the bind-key command.
		{"MouseDown1Pane", "select-pane", "-t", "=", "\\;", "send-keys", "-M"},
		// A drag on the right side, while it shows the status window and
		// the program there asked for presses but not for drags, as a
		// status page does, starts tmux's copy mode in the right pane.
		// The selection is then copied as in any tmux pane, by the
		// terminal's own client, so it reaches the system clipboard. Any
		// other drag is passed on to the pane under it.
		{"MouseDrag1Pane", "if-shell", "-F", "-t", "=", "#{pane_at_left}", "send-keys -M",
			"if-shell -F -t '" + itemTarget + "' '" + statusDragsCopy + "' 'copy-mode -M' 'send-keys -M'"},
	}
	for d := '1'; d <= '9'; d++ {
		binds = append(binds, append([]string{"M-" + string(d)}, "send-keys", "-t", pane, "F12", string(d)))
	}
	// The table belongs to the view. Emptying it first removes keys that an
	// earlier version bound.
	if _, err := v.Tmux("unbind-key", "-q", "-a", "-T", KeyTable); err != nil {
		return fmt.Errorf("clear the view's keys: %w", err)
	}
	for _, b := range binds {
		if _, err := v.Tmux(append([]string{"bind-key", "-T", KeyTable}, b...)...); err != nil {
			return fmt.Errorf("bind %s: %w", b[0], err)
		}
	}
	if err := v.bindMarks(pane); err != nil {
		return err
	}
	if err := v.bindBayKeys(draws, pane); err != nil {
		return err
	}
	return v.setItemSession()
}

// statusDragsCopy is true, in the right pane's session, while its window
// is the status window and the program there is not in a tmux mode and
// did not ask for reports of the mouse moving with a button held.
const statusDragsCopy = "#{&&:#{==:#{window_name}," + StatusWindow + "},#{!:#{||:#{pane_in_mode},#{mouse_button_flag},#{mouse_all_flag}}}}"

// The key tables of the client in the right pane.
const (
	itemKeyTable    = "docket-item"
	itemPrefixTable = "docket-item-prefix"
)

// itemBlocked are the tmux commands the right pane's prefix keys do not
// run. Each acts on the session or the client of the right pane, which
// belong to the view: it would detach the client, attach it to another
// session, add to, rename or end the view's session, or show another of
// the session's windows in place of the one the list chose.
var itemBlocked = map[string]bool{
	"detach-client": true, "switch-client": true, "attach-session": true,
	"choose-tree": true, "choose-client": true, "choose-session": true,
	"new-session": true, "rename-session": true, "kill-session": true, "kill-server": true,
	"new-window": true, "break-pane": true, "move-window": true, "link-window": true,
	"select-window": true, "next-window": true, "previous-window": true, "last-window": true,
	"find-window": true,
}

// listedBinding reads a line of list-keys output. It returns the key of a
// binding in table, and whether the binding runs a command of itemBlocked.
// ok is false for a line of another table.
func listedBinding(line, table string) (key string, blocked, ok bool) {
	fields := strings.Fields(line)
	at := slices.Index(fields, table)
	if len(fields) < at+3 || at < 1 || fields[at-1] != "-T" {
		return "", false, false
	}
	for _, f := range fields[at+2:] {
		blocked = blocked || itemBlocked[f]
	}
	return fields[at+1], blocked, true
}

// itemPrefixBindings returns tmux commands that copy the prefix table
// listed by list-keys into itemPrefixTable. A binding that runs a command
// of itemBlocked shows a message instead.
func itemPrefixBindings(listing string, draws bool) string {
	var b strings.Builder
	for _, line := range strings.Split(listing, "\n") {
		key, blocked, ok := listedBinding(line, "prefix")
		if !ok {
			continue
		}
		if blocked {
			message := tmux.MessageArgs(draws, "not in the docket view: this key acts on the view")
			text := len(message) - 1
			fmt.Fprintf(&b, "bind-key -T %s %s %s '%s'\n", itemPrefixTable, key, strings.Join(message[:text], " "), message[text])
			continue
		}
		fmt.Fprintln(&b, strings.Replace(line, "-T prefix ", "-T "+itemPrefixTable+" ", 1))
	}
	return b.String()
}

// mouseKeys are the beginnings of the names tmux gives mouse keys.
var mouseKeys = []string{"Mouse", "Wheel", "SecondClick", "DoubleClick", "TripleClick"}

// isMouseKey reports whether key, such as M-MouseDown3Pane, is a mouse key.
func isMouseKey(key string) bool {
	for len(key) > 2 && key[1] == '-' {
		key = key[2:]
	}
	for _, m := range mouseKeys {
		if strings.HasPrefix(key, m) {
			return true
		}
	}
	return false
}

// itemMouseBindings returns tmux commands that copy the mouse keys of the
// root table listed by list-keys into itemKeyTable, so that clicks, drags
// and the wheel act in the right pane as they do in any other tmux pane.
// A binding that runs a command of itemBlocked is left out.
func itemMouseBindings(listing string) string {
	var b strings.Builder
	for _, line := range strings.Split(listing, "\n") {
		key, blocked, ok := listedBinding(line, "root")
		if !ok || blocked || !isMouseKey(key) {
			continue
		}
		fmt.Fprintln(&b, strings.Replace(line, "-T root ", "-T "+itemKeyTable+" ", 1))
	}
	return b.String()
}

// bindItemPrefix gives the right pane's client a prefix of its own. tmux
// has one prefix table for every session, so the session of the right
// pane turns tmux's prefix off and binds the same prefix keys to a copy
// of the prefix table, from which the commands of itemBlocked are left
// out. tmux does not look in the root table for a key missing from a
// session's own key table, so the root table's mouse keys are copied into
// the right pane's table too. The copies are made each time the view is
// set up.
func (v *View) bindItemPrefix() error {
	pane := v.listTarget()
	for _, opt := range [][2]string{{"key-table", itemKeyTable}, {"prefix", "None"}, {"prefix2", "None"}} {
		if _, err := v.Tmux("set-option", "-t", itemTarget, opt[0], opt[1]); err != nil {
			return fmt.Errorf("set %s for the right pane: %w", opt[0], err)
		}
	}
	listing, err := v.Tmux("list-keys", "-T", "prefix")
	if err != nil {
		return fmt.Errorf("read the prefix keys: %w", err)
	}
	rootListing, err := v.Tmux("list-keys", "-T", "root")
	if err != nil {
		return fmt.Errorf("read the root keys: %w", err)
	}
	commands := itemPrefixBindings(listing, tmux.ServerDrawsUnderMessages(v.Tmux)) + itemMouseBindings(rootListing) + v.itemBayKeys() + headerClick(pane)
	for _, opt := range []string{"prefix", "prefix2"} {
		out, err := v.Tmux("show-options", "-gv", opt)
		if key := strings.TrimSpace(out); err == nil && key != "" && key != "None" {
			commands += fmt.Sprintf("bind-key -T %s %s switch-client -T %s\n", itemKeyTable, key, itemPrefixTable)
		}
	}
	for _, table := range []string{itemKeyTable, itemPrefixTable} {
		if _, err := v.Tmux("unbind-key", "-q", "-a", "-T", table); err != nil {
			return fmt.Errorf("clear the keys of %s: %w", table, err)
		}
	}
	f, err := os.CreateTemp("", "bay-docket-keys-*.conf")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, werr := f.WriteString(commands)
	if err := f.Close(); werr != nil || err != nil {
		return fmt.Errorf("write the right pane's keys: %w", errors.Join(werr, err))
	}
	if _, err := v.Tmux("source-file", f.Name()); err != nil {
		return fmt.Errorf("bind the right pane's keys: %w", err)
	}
	return nil
}

// BayKey is one of bay's own tmux keys.
type BayKey struct {
	Table   string // the chord's key table, or "" for the root table
	Key     string
	Command string // the shell command a bay key runs, or a tmux command when Tmux is set
	Tmux    bool   // Command is a tmux command and runs as it is
	Verb    string // the tmux command that runs Command in a shell: run-shell or a display-popup
	Global  bool   // a tmux command bay binds in every session, such as moving between panes
	Always  bool   // a popup that opens also when the right side shows no bay
}

// dirOption holds the folder of the bay shown on the right, or nothing
// when the right side shows no bay.
const (
	dirOption = "@docket-bay-dir"
	dirFormat = "#{" + dirOption + "}"
)

// openOption holds the folder in which the keys that open an agent, a shell
// or an editor act: that of the tab shown, or on an item's status page that
// of the tab shown last.
const (
	openOption = "@docket-open-dir"
	openFormat = "#{" + openOption + "}"
)

// opens reports whether the key opens an agent, a shell or an editor.
func (k BayKey) opens() bool {
	verb, _, _ := strings.Cut(strings.TrimPrefix(k.Command, "bay "), " ")
	return k.Verb == "run-shell" && (verb == "agent" || verb == "shell" || verb == "edit")
}

// ownKeys are the keys of bay's root table that the view binds itself.
var ownKeys = map[string]bool{
	"M-j": true, "M-k": true, "M-J": true, "M-K": true,
	"M-h": true, "M-l": true, "M-H": true, "M-L": true, "M-/": true, "M-r": true, "M-g": true, "M-?": true, "M-p": true, "M-!": true, "M--": true, "M-,": true, "M-.": true,
}

// chordTable names the view's copy of one of bay's chord key tables.
func chordTable(table string) string { return "docket-" + table }

// bayKeyCommand returns the tmux command the view binds a bay key to. A
// bay command runs from the folder of the bay shown, in the pane the
// right side's client has current: bay finds its bay from its working
// directory. A key that opens something on a status page then has the list,
// whose pane is list, show the tab.
func bayKeyCommand(k BayKey, draws bool, list string) string {
	if k.Tmux {
		// A chord's key switches to the view's copy of the table. Bay's
		// command separates commands as a configuration file does, with
		// \; . The view passes the command as one argument, in which a
		// bare ; separates them.
		command := strings.ReplaceAll(k.Command, "switch-client -T bay-", "switch-client -T "+chordTable("bay-"))
		command = strings.ReplaceAll(command, `\;`, ";")
		if draws {
			command = tmux.DrawingBinding(command, tmux.PastList)
		}
		return command
	}
	// display-popup expands formats in its start directory and not in
	// its shell command; run-shell expands them in its shell command and
	// not in its start directory. With no bay shown the key does nothing.
	if k.Always {
		return fmt.Sprintf(`%s -t %s -d "%s" "%s"`, k.Verb, itemTarget, dirFormat, k.Command)
	}
	if strings.HasPrefix(k.Verb, "display-popup") {
		return fmt.Sprintf(`if-shell -F "%s" "%s -t %s -d '%s' '%s || true'"`, dirFormat, k.Verb, itemTarget, dirFormat, k.Command)
	}
	run := func(dir string) string {
		return fmt.Sprintf(`%s -t %s "[ -n '%s' ] && cd '%s' && %s || true"`, k.Verb, itemTarget, dir, dir, k.Command)
	}
	if k.opens() {
		return run(openFormat) + fmt.Sprintf(` ; if-shell -F "%s" "" "send-keys -t '%s' F12 O"`, dirFormat, list)
	}
	return run(dirFormat)
}

// PopupArgs returns tmux's arguments that open a popup where a bay key with
// Always opens it. verb is the key's Verb.
func PopupArgs(verb, command string) []string {
	return append(strings.Fields(verb), "-t", itemTarget, "-d", dirFormat, command)
}

// bindBayKeys binds bay's keys that run bay, and the chords that lead to
// them, in the view's key tables.
func (v *View) bindBayKeys(draws bool, list string) error {
	chords := map[string]bool{}
	for _, k := range v.BayKeys {
		if k.Table != "" {
			chords[chordTable(k.Table)] = true
		}
	}
	for table := range chords {
		if _, err := v.Tmux("unbind-key", "-q", "-a", "-T", table); err != nil {
			return fmt.Errorf("clear the keys of %s: %w", table, err)
		}
	}
	for _, k := range v.BayKeys {
		table := KeyTable
		if k.Global {
			continue
		} else if k.Table != "" {
			table = chordTable(k.Table)
		} else if ownKeys[k.Key] {
			continue
		}
		if _, err := v.Tmux("bind-key", "-T", table, k.Key, bayKeyCommand(k, draws, list)); err != nil {
			return fmt.Errorf("bind %s: %w", k.Key, err)
		}
	}
	return nil
}

// itemBayKeys returns the tmux commands that bind bay's global keys, such
// as the ones that move between panes, in the right side's key table. The
// view's own table passes them to the right side, where they act on the
// window shown.
func (v *View) itemBayKeys() string {
	var b strings.Builder
	for _, k := range v.BayKeys {
		if k.Global && k.Table == "" {
			fmt.Fprintf(&b, "bind-key -T %s %s %s\n", itemKeyTable, k.Key, k.Command)
		}
	}
	return b.String()
}

// headerClick returns the tmux commands that send the list a click on a tab
// in the header: F12, T and the tab's letter. A click on another part of the
// header does nothing. tmux gives the second and third of several quick
// clicks names of their own, also when they are on different tabs.
func headerClick(list string) string {
	var b strings.Builder
	for _, key := range []string{"MouseDown1Status", "SecondClick1Status", "TripleClick1Status"} {
		fmt.Fprintf(&b, "bind-key -T %s %s if-shell -F '#{m:[a-z],#{mouse_status_range}}' \"run-shell -C \\\"send-keys -t '%s' F12 T #{mouse_status_range}\\\"\"\n", itemKeyTable, key, list)
	}
	return b.String()
}

// setBayDir records the folder of the bay shown on the right, or clears
// it when the right side shows no bay, and the folder in which the keys that
// open something act.
func (v *View) setBayDir(dir, open string) {
	_, _ = v.Tmux(tmux.CommandLine(dirCommand(dirOption, dir), dirCommand(openOption, open))...)
}

// dirCommand is the tmux command that sets one of the options that hold a
// folder.
func dirCommand(option, dir string) []string {
	// The keys' commands quote the folder.
	if dir == "" || strings.ContainsAny(dir, "'\"\\$`") {
		return []string{"set-option", "-gu", option}
	}
	return []string{"set-option", "-g", option, dir}
}

// The key tables that read the mark after Option-' and Option-M.
const (
	markGoTable  = "docket-mark-go"
	markSetTable = "docket-mark-set"
)

// markKeys are the keys that can name a mark.
const markKeys = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

// bindMarks empties and fills the two bookmark tables. Each table is filled
// by one tmux command. Emptying it is a command of its own: tmux drops
// keys bound in the same command that empties their table. A key that is
// not bound in the table ends the wait and does nothing.
func (v *View) bindMarks(pane string) error {
	for _, t := range []struct{ table, key string }{{markGoTable, "'"}, {markSetTable, "m"}} {
		if _, err := v.Tmux("unbind-key", "-q", "-a", "-T", t.table); err != nil {
			return fmt.Errorf("clear the keys of %s: %w", t.table, err)
		}
		keys := markKeys
		if t.key == "'" {
			// ' after Option-' returns to the row the last jump left.
			keys += "'"
		}
		var args []string
		for _, k := range keys {
			if args != nil {
				args = append(args, ";")
			}
			args = append(args, "bind-key", "-T", t.table, string(k), "send-keys", "-t", pane, "F12", t.key, string(k))
		}
		if _, err := v.Tmux(args...); err != nil {
			return fmt.Errorf("bind the keys of %s: %w", t.table, err)
		}
	}
	return nil
}

// ListHidden reports whether the right pane is zoomed, which hides the
// list.
func (v *View) ListHidden() bool {
	out, err := v.Tmux("display-message", "-p", "-t", v.listTarget(), "#{window_zoomed_flag}#{pane_active}")
	return err == nil && strings.TrimSpace(out) == "10"
}

// FillsWindow reports whether the list has the view's window to itself:
// a pane is zoomed, or the right pane has gone.
func (v *View) FillsWindow() bool {
	out, err := v.Tmux("display-message", "-p", "-t", v.listTarget(), "#{window_zoomed_flag} #{window_panes}")
	if err != nil {
		return false
	}
	zoomed, panes, _ := strings.Cut(strings.TrimSpace(out), " ")
	return zoomed == "1" || panes == "1"
}

// WindowWidth returns the width of the view's window, which follows the
// terminal attached to it, and 0 when tmux cannot say.
func (v *View) WindowWidth() int {
	out, err := v.Tmux("display-message", "-p", "-t", v.listTarget(), "#{window_width}")
	if err != nil {
		return 0
	}
	width, _ := strconv.Atoi(strings.TrimSpace(out))
	return width
}

// Collapse shrinks the sidebar to CollapsedWidth and moves the keyboard to
// the right pane.
func (v *View) Collapse() error {
	if err := v.SetWidth(CollapsedWidth); err != nil {
		return err
	}
	_, err := v.Tmux("select-pane", "-t", viewerPane)
	return err
}

// SetWidth gives the sidebar a width in columns.
func (v *View) SetWidth(width int) error {
	_, err := v.Tmux("resize-pane", "-t", v.listTarget(), "-x", fmt.Sprint(width))
	return err
}

// listEnded is what the sidebar's pane shows when the sidebar's program
// ended with an error or was killed. tmux keeps the pane then, and draws
// this on one line cut to the pane's width, so what to do comes first.
const listEnded = "List ended. Run: docket view  (#{?pane_dead_signal,killed by signal #{pane_dead_signal},exit status #{pane_dead_status}}; any terminal will do)"

// ensureViewer starts whichever of the view window's two panes is
// missing: the sidebar on the left, or the client on the right, and
// returns the id of the sidebar's pane. A pane is recognized by the end of
// the command it was started with, so a sidebar started by another copy of
// bay is recognized too. A pane whose program has ended is started again
// in place.
//
// The sidebar's pane is kept when its program ends with an error or is
// killed, and shows how it ended, so that a list that has gone is
// explained.
func (v *View) ensureViewer() (string, error) {
	sidebar, err := v.ensurePanes()
	if err != nil {
		return "", err
	}
	// A tmux older than these options refuses them, and the pane then
	// closes when the sidebar ends.
	if _, err := v.Tmux("set-option", "-p", "-t", sidebar, "remain-on-exit", "failed"); err == nil {
		_, _ = v.Tmux("set-option", "-p", "-t", sidebar, "remain-on-exit-format", listEnded)
	}
	return sidebar, nil
}

// buildOption is the tmux option, on the list's pane, that has the process ID
// of the pane's program and the build of the list. The option outlasts the
// list, and the process ID says whether it is of the program that runs now.
const buildOption = "@docket-list-build"

// MarkBuild says in pane, the list's own, which build the list is. The list
// calls it when it starts.
func (v *View) MarkBuild(pane string) {
	if build := v.build(); pane != "" && build != "" {
		_, _ = v.Tmux("set-option", "-pF", "-t", pane, buildOption, "#{pane_pid} "+build)
	}
}

func (v *View) build() string {
	if v.Build == nil {
		return ""
	}
	return v.Build()
}

// busyOption is the tmux option, on the list's pane, that says what the list
// is doing that must not be cut short. It has the process ID of the pane's
// program first, as buildOption does.
const busyOption = "@docket-list-busy"

// MarkBusy says in pane, the list's own, what the list is doing that must not
// be cut short, or with "" that it does nothing of the kind.
func (v *View) MarkBusy(pane, doing string) {
	if pane == "" {
		return
	}
	if doing == "" {
		_, _ = v.Tmux("set-option", "-pu", "-t", pane, busyOption)
		return
	}
	_, _ = v.Tmux("set-option", "-pF", "-t", pane, busyOption, "#{pane_pid} "+strings.ReplaceAll(doing, "#", "##"))
}

// otherList looks at the list that runs. When it is of another build than
// this one, stale is true, and it has to be started again. When it may not be
// started again, keep says why: another program started it, or it is busy.
// It may also not be when this build cannot be named. Both are empty when no
// list runs.
func (v *View) otherList() (stale bool, keep string) {
	build := v.build()
	if v.Build == nil || !v.has(viewTarget) {
		return false, ""
	}
	out, err := v.Tmux("list-panes", "-t", viewTarget, "-F", "#{pane_dead}\t#{pane_pid}\t#{"+buildOption+"}\t#{"+busyOption+"}\t#{pane_start_command}")
	if err != nil {
		return false, ""
	}
	for line := range strings.SplitSeq(out, "\n") {
		f := strings.SplitN(line, "\t", 5)
		if len(f) != 5 || f[0] == "1" {
			continue
		}
		command := startCommand(f[4])
		if !strings.HasSuffix(command, sidebarSuffix) {
			continue
		}
		if command != v.SidebarCommand {
			return false, "another program started its list: " + strings.TrimSuffix(command, sidebarSuffix) + ". To use this one, end the view with 'tmux kill-session -t =" + ViewSession + "' and run the command again"
		}
		if build == "" {
			return false, "the file of this program could not be read, so it is not known whether its list is of the same build"
		}
		if f[2] == f[1]+" "+build {
			return false, ""
		}
		if doing, ok := strings.CutPrefix(f[3], f[1]+" "); ok {
			return true, "its list is of another build and is busy (" + doing + "). Run the command again when that is done"
		}
		return true, ""
	}
	return false, ""
}

// startCommand is the command of a pane as it was given to tmux, which prints
// it inside double quotes and with a backslash before some characters.
func startCommand(printed string) string {
	inside, ok := strings.CutPrefix(strings.TrimSpace(printed), `"`)
	if !ok {
		return printed
	}
	inside = strings.TrimSuffix(inside, `"`)
	return strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\$`, `$`).Replace(inside)
}

func (v *View) ensurePanes() (string, error) {
	out, err := v.Tmux("list-panes", "-t", viewTarget, "-F", "#{pane_id}\t#{pane_start_command}\t#{pane_dead}")
	if err != nil {
		return "", fmt.Errorf("list the view's panes: %w", err)
	}
	// The client attaches to the tmux server the view runs on. Its socket
	// is written into the command, which then needs no shell's variables.
	socket, err := v.Tmux("display-message", "-p", "#{socket_path}")
	if err != nil {
		return "", fmt.Errorf("find the tmux server's socket: %w", err)
	}
	client := "env -u TMUX " + v.TmuxCommand + " -S '" + strings.ReplaceAll(strings.TrimSpace(socket), "'", `'\''`) + "' " + clientAttach
	sidebar, viewer := "", false
	for _, line := range strings.Split(out, "\n") {
		id, command, _ := strings.Cut(strings.TrimSpace(line), "\t")
		command, dead, _ := strings.Cut(command, "\t")
		// tmux prints the command inside double quotes.
		command = strings.Trim(command, "\"")
		isSidebar := sidebar == "" && strings.HasSuffix(command, sidebarSuffix)
		isViewer := strings.HasSuffix(command, clientAttach) ||
			slices.ContainsFunc(oldClientAttach, func(old string) bool { return strings.HasSuffix(command, old) })
		if dead == "1" && (isSidebar || isViewer) {
			// The pane's program has ended. It is started again in the
			// same pane, which keeps its place and width.
			restart := client
			if isSidebar {
				restart = v.SidebarCommand
			}
			if _, err := v.Tmux("respawn-pane", "-k", "-t", id, restart); err != nil {
				return "", fmt.Errorf("start the pane %s again: %w", id, err)
			}
		}
		if isSidebar {
			sidebar = id
		}
		viewer = viewer || isViewer
	}
	if sidebar != "" && viewer {
		return sidebar, nil
	}
	if !viewer {
		if _, err := v.Tmux("split-window", "-h", "-d", "-t", viewTarget, client); err != nil {
			return "", fmt.Errorf("start the right pane: %w", err)
		}
	}
	if sidebar == "" {
		id, err := v.Tmux("split-window", "-h", "-b", "-f", "-d", "-P", "-F", "#{pane_id}", "-t", viewTarget, v.SidebarCommand)
		if err != nil {
			return "", fmt.Errorf("start the sidebar: %w", err)
		}
		sidebar = strings.TrimSpace(id)
	}
	// A pane was started, so the sidebar gets the saved width. A width
	// chosen later is kept.
	width := SidebarWidth
	if v.Width >= CollapsedBelow {
		width = v.Width
	}
	_, err = v.Tmux("resize-pane", "-t", sidebar, "-x", fmt.Sprint(width))
	return sidebar, err
}

// viewerClient returns the tty of the client running in the right pane.
func (v *View) viewerClient() (string, error) {
	tty, err := v.Tmux("display-message", "-p", "-t", viewerPane, "#{pane_tty}")
	if err != nil {
		return "", err
	}
	tty = strings.TrimSpace(tty)
	clients, err := v.Tmux("list-clients", "-F", "#{client_tty}")
	if err != nil {
		return "", err
	}
	for _, c := range strings.Fields(clients) {
		if c == tty {
			return tty, nil
		}
	}
	return "", fmt.Errorf("the right pane has no tmux client yet")
}

// KeepViewer moves the right pane's client back to ItemSession when it
// is attached to another session, and returns the name of that session.
// It returns "" when the client is in ItemSession or there is no right
// pane. A right pane that shows ViewSession draws the view inside
// itself, and tmux then sizes the view's window to the right pane, again
// and again, so that the window narrows until the terminal is used.
func (v *View) KeepViewer() (string, error) {
	tty, err := v.Tmux("display-message", "-p", "-t", viewerPane, "#{pane_tty}")
	if err != nil {
		return "", nil
	}
	tty = strings.TrimSpace(tty)
	clients, err := v.Tmux("list-clients", "-F", "#{client_tty}\t#{client_session}")
	if err != nil {
		return "", err
	}
	for line := range strings.SplitSeq(clients, "\n") {
		client, session, _ := strings.Cut(line, "\t")
		if client != tty || session == ItemSession {
			continue
		}
		if _, err := v.Tmux("switch-client", "-c", tty, "-t", itemTarget); err != nil {
			return "", err
		}
		return session, nil
	}
	return "", nil
}

// OuterClient returns the tty of the client that tmux takes as current
// for a command this process runs, for a command that moves that client.
// It refuses the right pane's client: that client always shows
// ItemSession.
func (v *View) OuterClient() (string, error) {
	tty, err := v.Tmux("display-message", "-p", "#{client_tty}")
	if err != nil {
		return "", err
	}
	tty = strings.TrimSpace(tty)
	if tty == "" {
		return "", fmt.Errorf("no tmux client is current")
	}
	if viewer, err := v.viewerClient(); err == nil && viewer == tty {
		return "", fmt.Errorf("the current tmux client is the view's right side")
	}
	return tty, nil
}

// Show makes the right pane display the row's window: the desk, the
// row's bay window, or the item's record when it has no bay window. With
// focus set it also moves the keyboard to the right pane. The returned
// note says what was shown when that is not the bay window itself.
// markSeen clears what the person sees when the view shows a window: bay's
// waiting marks of the window and of each of its panes, and the bell flag
// on the dock's tab. tmux clears a tab's
// bell flag only when the tab becomes current, so when the flag is set the
// window is made current in the dock's session and the window that was
// current there is made current again. When the window is already
// current, another window is made current first. A window that is
// selected only to restore the dock keeps its waiting marks, which bay's
// select hooks would otherwise clear. The monitor sets the window's mark
// again while the agent's prompt is still on screen.
func (v *View) markSeen(dock, window string) {
	target := "=" + dock + ":" + window
	_, _ = v.Tmux("set-option", "-wu", "-t", target, "@bay-waiting")
	if panes, err := v.Tmux("list-panes", "-t", target, "-F", "#{pane_id}"); err == nil {
		for _, pane := range strings.Fields(panes) {
			_, _ = v.Tmux("set-option", "-pu", "-t", pane, "@bay-waiting")
		}
	}
	bell, err := v.Tmux("display-message", "-p", "-t", target, "#{window_bell_flag}")
	if err != nil || strings.TrimSpace(bell) != "1" {
		return
	}
	current, err := v.Tmux("display-message", "-p", "-t", "="+dock+":", "#{window_id}")
	current = strings.TrimSpace(current)
	if err != nil || current == "" {
		return
	}
	if current != window {
		if _, err := v.Tmux("select-window", "-t", target); err == nil {
			v.selectKeepingMark(dock, current)
		}
		return
	}
	windows, err := v.Tmux("list-windows", "-t", "="+dock, "-F", "#{window_id}")
	if err != nil {
		return
	}
	for _, other := range strings.Fields(windows) {
		if other != window {
			v.selectKeepingMark(dock, other)
			_, _ = v.Tmux("select-window", "-t", target)
			return
		}
	}
}

// selectKeepingMark makes a window current in its dock and keeps the
// waiting marks of the window and of its current pane as they were.
func (v *View) selectKeepingMark(dock, window string) {
	target := "=" + dock + ":" + window
	var marks []string
	for _, scope := range []string{"-w", "-p"} {
		mark, err := v.Tmux("show-options", scope+"qv", "-t", target, "@bay-waiting")
		if mark = strings.TrimSpace(mark); err == nil && mark != "" && mark != "0" {
			marks = append(marks, scope, mark)
		}
	}
	if _, err := v.Tmux("select-window", "-t", target); err != nil {
		return
	}
	for i := 0; i < len(marks); i += 2 {
		_, _ = v.Tmux("set-option", marks[i], "-t", target, "@bay-waiting", marks[i+1])
	}
}

func (v *View) Show(row Row, focus bool) (note string, err error) {
	return v.show(row, focus, "")
}

// ShowPage shows, on the right side, what a shell command draws in the
// status window.
func (v *View) ShowPage(row Row, command string) error {
	_, err := v.show(row, false, command)
	return err
}

// show makes the right side show the row. When it returns an error the
// right side still shows what it showed before.
func (v *View) show(row Row, focus bool, command string) (note string, err error) {
	p, quick := v.placementOf(row, command)
	if quick {
		if window, ok := v.quickShow(row, p, focus); ok {
			v.last, v.window, v.tab = display{row, command, v.Page}, window, p.tab
			v.noWindow, v.drewHeader = p.window == "", v.HeaderFor != nil
			return p.note, nil
		}
	}
	if started, err := v.ensureItemSession(); err != nil {
		return "", err
	} else if started {
		if err := v.setItemSession(); err != nil {
			return "", err
		}
	}
	if _, err := v.ensureViewer(); err != nil {
		return "", err
	}
	client, err := v.viewerClient()
	if err != nil {
		return "", err
	}
	if row.Round != "" && command == "" {
		command = v.RoundCommand(row.Round, row.BayRow)
	}
	window, dock, dir, tab := "", "", "", ""
	switch {
	case v.Page || row.Area || command != "":
		// The status page is shown below, in the status window.
	case row.Desk:
		if !v.has(deskTarget) {
			if err := v.StartDesk(); err != nil {
				return "", fmt.Errorf("start the desk: %w", err)
			}
		}
		window = v.windowID(deskTarget)
	case len(row.Bays) > 0:
		// The tab of a bay with no window is shown too, with the item's
		// status page in it, so that the keys act on that tab.
		tab = row.Bays[0]
		if v.BayDir != nil {
			dir, _ = v.BayDir(tab)
		}
		bayDock, _, _ := strings.Cut(tab, "/")
		if id, ok := v.BayWindow(tab); ok && v.inDock(bayDock, id) {
			window, dock = id, bayDock
		} else {
			note = noWindow(tab)
		}
	}
	record := v.windowID(statusTarget)
	if window == "" {
		if command == "" {
			command = v.StatusCommand(strings.Fields(row.Name)[0])
		}
		if _, err := v.Tmux("respawn-window", "-k", "-t", statusTarget, command); err != nil {
			return "", fmt.Errorf("show the status page: %w", err)
		}
		window = record
	}
	if window == "" {
		return "", fmt.Errorf("the status window was closed; run 'bay docket view' again")
	}
	held, err := v.itemWindows()
	if err != nil {
		return "", err
	}
	linked := false
	for _, id := range held {
		linked = linked || id == window
	}
	if !linked {
		if _, err := v.Tmux("link-window", "-d", "-s", window, "-t", itemTarget); err != nil {
			return "", fmt.Errorf("bring %s into the right pane: %w", window, err)
		}
	}
	if _, err := v.Tmux("switch-client", "-c", client, "-t", itemTarget+window); err != nil {
		return "", fmt.Errorf("show %s: %w", window, err)
	}
	// The right side shows the row from here on, so a later step that
	// fails gives a note, not an error.
	v.last, v.window, v.tab = display{row, command, v.Page}, window, tab
	v.noWindow, v.drewHeader = dock == "", false
	if dock != "" {
		v.markSeen(dock, window)
	}
	v.setBayDir(dir, cmp.Or(dir, p.open))
	// Remove the window shown before. unlink-window refuses to remove a
	// window from the only session that holds it, so a window whose own
	// session has gone stays here and keeps running.
	for _, id := range held {
		if id == window || id == record {
			continue
		}
		if _, err := v.Tmux("unlink-window", "-t", itemTarget+id); err != nil {
			note = strings.TrimSpace(note + " " + id + " is held only by the view and was kept")
		}
	}
	if focus {
		if _, err := v.Tmux("select-pane", "-t", viewerPane); err != nil {
			note = strings.TrimSpace(note + " the keyboard stays where it is: " + err.Error())
		}
	}
	return note, nil
}

// noWindow is the note of a bay's tab that shows the status page.
func noWindow(ref string) string { return ref + " has no window; showing the status page" }

// lastTabDir is the folder of the row's tab that was shown last, or "".
func (v *View) lastTabDir(row Row) string {
	if v.BayDir == nil || row.Desk || len(row.Bays) == 0 {
		return ""
	}
	dir, _ := v.BayDir(row.Bays[0])
	return dir
}

// placementOf says what quickShow has to show for a row, or false when the
// row needs the steps of show: the desk, whose window may have to be
// started.
func (v *View) placementOf(row Row, command string) (p placement, ok bool) {
	if row.Round != "" && command == "" {
		command = v.RoundCommand(row.Round, row.BayRow)
	}
	switch {
	case command != "":
		return placement{command: command}, true
	case v.Page || row.Area || (!row.Desk && len(row.Bays) == 0):
		name, _, _ := strings.Cut(row.Name, " ")
		return placement{command: v.StatusCommand(name), open: v.lastTabDir(row)}, name != ""
	case row.Desk:
		return p, false
	}
	p.tab = row.Bays[0]
	p.dir = v.lastTabDir(row)
	p.open = p.dir
	if id, ok := v.BayWindow(p.tab); ok {
		p.window = id
		p.dock, _, _ = strings.Cut(p.tab, "/")
		return p, true
	}
	name, _, _ := strings.Cut(row.Name, " ")
	p.command, p.note = v.StatusCommand(name), noWindow(p.tab)
	return p, true
}

// Restore shows again what the right side was last made to show, when the
// right side shows another window: as when that window closed and tmux
// chose another window of ItemSession, or a new window took the place of
// the bay's window. It reports whether it tried to show anything. When
// that show fails, Restore does nothing more until a show succeeds, so the
// failure is reported once.
func (v *View) Restore() (restored bool, note string, err error) {
	if v.window == "" {
		return false, "", nil
	}
	out, err := v.Tmux("list-windows", "-t", itemTarget, "-F", "#{window_active} #{window_id}")
	if err != nil {
		return false, "", nil
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "1 "+v.window {
			return false, "", nil
		}
	}
	page := v.Page
	v.Page = v.last.page
	note, err = v.show(v.last.row, false, v.last.command)
	v.Page = page
	if err != nil {
		v.window = ""
	}
	return true, note, err
}
