package cli

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/commonfabric/bay/internal/monitor"
	"github.com/commonfabric/bay/internal/panes"
)

// serverGuard refuses changes to a tmux server that has the bays of another
// data folder. A nil guard refuses none.
type serverGuard struct {
	host       panes.Host
	dataFolder string

	// holds is how long a check that passed holds; 0 means guardHolds.
	holds time.Duration

	refreshing atomic.Bool

	mu      sync.Mutex
	passed  bool
	checked time.Time // when the last check passed
}

// guardHolds is how long a check that passed holds, so that a command that
// makes many changes does not ask before each one.
const guardHolds = time.Second

func (g *serverGuard) check() error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.passed && time.Since(g.checked) < cmp.Or(g.holds, guardHolds) {
		return nil
	}
	g.passed = false
	if err := g.ask(); err != nil {
		return err
	}
	g.passed, g.checked = true, time.Now()
	return nil
}

// refresh asks again without making a change wait for the answer. A check
// that no longer passes refuses the next change. While one refresh waits for
// tmux, another does nothing.
func (g *serverGuard) refresh() {
	if !g.refreshing.CompareAndSwap(false, true) {
		return
	}
	defer g.refreshing.Store(false)
	at := time.Now()
	err := g.ask()
	g.mu.Lock()
	defer g.mu.Unlock()
	g.passed, g.checked = err == nil, at
}

// ask is the check.
func (g *serverGuard) ask() error {
	// Without a tmux program there is no server that a command can change.
	if err := monitor.CheckServer(g.host, g.dataFolder); err != nil && !errors.Is(err, exec.ErrNotFound) {
		var other *monitor.OtherOwnerError
		if errors.As(err, &other) {
			return err
		}
		return fmt.Errorf("tmux is not changed while it is not known whose bays its server has: %w", err)
	}
	return nil
}

// serverGuards has the guard of this process for each tmux server and data
// folder that checkServer was asked about.
var serverGuards sync.Map

// checkServer is the check of a command that changes tmux by itself.
func checkServer() error {
	folder := bayPaths().DataDir
	about := [...]string{folder, os.Getenv("TMUX"), os.Getenv("TMUX_TMPDIR"), os.Getenv("PATH")}
	guard, _ := serverGuards.LoadOrStore(about, &serverGuard{host: newHost(), dataFolder: folder})
	return guard.(*serverGuard).check()
}

// guardedHost is a pane layer whose methods that change groups, tabs or
// panes, or what is typed or shown in them, first ask the guard.
type guardedHost struct {
	panes.Host
	guard *serverGuard
}

func newGuardedHost(h panes.Host, dataFolder string) guardedHost {
	return guardedHost{Host: h, guard: &serverGuard{host: h, dataFolder: dataFolder}}
}

func (h guardedHost) do(change func() error) error {
	if err := h.guard.check(); err != nil {
		return err
	}
	return change()
}

// guarded is do for a change that also returns a value.
func guarded[T any](h guardedHost, change func() (T, error)) (T, error) {
	if err := h.guard.check(); err != nil {
		var none T
		return none, err
	}
	return change()
}

func (h guardedHost) NewGroup(name string) error {
	return h.do(func() error { return h.Host.NewGroup(name) })
}
func (h guardedHost) CloseGroup(name string) error {
	return h.do(func() error { return h.Host.CloseGroup(name) })
}
func (h guardedHost) CloseGroupOf(o panes.Owner) error {
	return h.do(func() error { return h.Host.CloseGroupOf(o) })
}
func (h guardedHost) RenameGroup(oldName, newName string) error {
	return h.do(func() error { return h.Host.RenameGroup(oldName, newName) })
}
func (h guardedHost) OpenTab(group, name, dir string) (string, error) {
	return guarded(h, func() (string, error) { return h.Host.OpenTab(group, name, dir) })
}
func (h guardedHost) OpenTabInBackground(group, name, dir string) (string, error) {
	return guarded(h, func() (string, error) { return h.Host.OpenTabInBackground(group, name, dir) })
}
func (h guardedHost) CloseTab(tabID string) error {
	return h.do(func() error { return h.Host.CloseTab(tabID) })
}
func (h guardedHost) CloseTabOf(o panes.Owner, tabID string) (bool, error) {
	return guarded(h, func() (bool, error) { return h.Host.CloseTabOf(o, tabID) })
}
func (h guardedHost) RenameTab(tabID, name string) error {
	return h.do(func() error { return h.Host.RenameTab(tabID, name) })
}
func (h guardedHost) RenameTabOf(o panes.Owner, tabID, name string) (bool, error) {
	return guarded(h, func() (bool, error) { return h.Host.RenameTabOf(o, tabID, name) })
}
func (h guardedHost) SelectTab(group, tabID string) error {
	return h.do(func() error { return h.Host.SelectTab(group, tabID) })
}
func (h guardedHost) MoveTab(group, tabID string, index int) error {
	return h.do(func() error { return h.Host.MoveTab(group, tabID, index) })
}
func (h guardedHost) MoveTabAfter(group, tabID, afterTabID string) error {
	return h.do(func() error { return h.Host.MoveTabAfter(group, tabID, afterTabID) })
}
func (h guardedHost) MoveTabAfterInBackground(group, tabID, afterTabID string) error {
	return h.do(func() error { return h.Host.MoveTabAfterInBackground(group, tabID, afterTabID) })
}
func (h guardedHost) HighlightTabOf(o panes.Owner, tabID string, on bool) (bool, error) {
	return guarded(h, func() (bool, error) { return h.Host.HighlightTabOf(o, tabID, on) })
}
func (h guardedHost) AddPane(targetID, dir, folder string, before bool) (string, error) {
	return guarded(h, func() (string, error) { return h.Host.AddPane(targetID, dir, folder, before) })
}
func (h guardedHost) AddPaneOf(o panes.Owner, tabID, paneID, dir, folder string, before, background bool) (string, error) {
	return guarded(h, func() (string, error) {
		return h.Host.AddPaneOf(o, tabID, paneID, dir, folder, before, background)
	})
}
func (h guardedHost) ClosePane(paneID string) error {
	return h.do(func() error { return h.Host.ClosePane(paneID) })
}
func (h guardedHost) ClosePaneOf(o panes.Owner, tabID, paneID string) (bool, error) {
	return guarded(h, func() (bool, error) { return h.Host.ClosePaneOf(o, tabID, paneID) })
}
func (h guardedHost) FocusPane(paneID string) error {
	return h.do(func() error { return h.Host.FocusPane(paneID) })
}
func (h guardedHost) Type(paneID, keys string) error {
	return h.do(func() error { return h.Host.Type(paneID, keys) })
}
func (h guardedHost) Restart(paneID, folder, command string, env []string) error {
	return h.do(func() error { return h.Host.Restart(paneID, folder, command, env) })
}
func (h guardedHost) SetMarker(at panes.Place, marker, value string) error {
	return h.do(func() error { return h.Host.SetMarker(at, marker, value) })
}
func (h guardedHost) SetTabMarkerOf(o panes.Owner, tabID, marker, value string) (bool, error) {
	return guarded(h, func() (bool, error) { return h.Host.SetTabMarkerOf(o, tabID, marker, value) })
}

// changesTmux reports whether a tmux command line, which may hold several
// commands with ";" between them, does more than read, or show something to
// the person who runs it.
func changesTmux(args []string) bool {
	first := true
	for _, arg := range args {
		if first && !strings.HasPrefix(arg, "list-") && !strings.HasPrefix(arg, "show-") {
			switch arg {
			case "has-session", "capture-pane", "display-message", "display-popup":
			default:
				return true
			}
		}
		first = arg == ";"
	}
	return false
}
