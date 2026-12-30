//go:build integration

// Integration tests for tmux primitives against a real tmux server. These
// pin the Mock's modeled behavior to ground truth — for any sequence the
// mock claims produces a particular pane order, the same sequence on real
// tmux is asserted to produce the same order.
//
// These tests start a tmux server on an isolated socket (`-L bay-test-...`)
// so they don't disturb the user's running tmux. They're skipped by
// default; run them explicitly:
//
//   go test -tags=integration ./internal/tmux/
//
// Requires tmux to be installed and on PATH.

package tmux

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// integrationServer wraps a tmux server running on a private socket
// path, so the test's commands can't touch the user's regular tmux
// state.
type integrationServer struct {
	socketPath string
	t          *testing.T
}

// startTmux starts a new tmux server on a private socket and registers
// a cleanup hook that kills the server and removes the socket dir when
// the test ends.
//
// The socket dir lives directly under /tmp rather than t.TempDir()
// because tmux enforces a ~104-character limit on socket paths
// (sockaddr_un.sun_path) and t.TempDir on macOS returns long
// /var/folders/.../T/TestName.../001 paths that overflow it. /tmp is
// available on every Unix host bay supports.
//
// Using `-S <path>` (vs `-L <name>`) lets us control the socket
// location, which sidesteps the dead-socket leak that happens with
// `-L`: tmux's kill-server drops the server but does not unlink the
// socket file, so socket files would accumulate in $TMUX_TMPDIR.
func startTmux(t *testing.T) *integrationServer {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "bayit-")
	if err != nil {
		t.Fatalf("mkdir tmp: %v", err)
	}
	s := &integrationServer{
		socketPath: filepath.Join(dir, "s"),
		t:          t,
	}
	t.Cleanup(func() {
		s.killServer()
		_ = os.RemoveAll(dir)
	})
	return s
}

// setupSession is the shared prologue for the integration tests below:
// starts a private tmux server, creates a session, and returns the
// initial window ID and root pane ID.
func setupSession(t *testing.T) (s *integrationServer, winID, rootPaneID string) {
	t.Helper()
	s = startTmux(t)
	s.newDetachedSession("test")
	winID = s.firstWindowID("test")
	rootPaneID = s.listPaneIDs(winID)[0]
	return
}

func (s *integrationServer) tmuxCmd(args ...string) (string, error) {
	full := append([]string{"-S", s.socketPath}, args...)
	out, err := exec.Command("tmux", full...).CombinedOutput()
	if err != nil {
		return strings.TrimSpace(string(out)), fmt.Errorf("tmux %s: %w (%s)",
			strings.Join(full, " "), err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func (s *integrationServer) mustCmd(args ...string) string {
	s.t.Helper()
	out, err := s.tmuxCmd(args...)
	if err != nil {
		s.t.Fatalf("%v", err)
	}
	return out
}

func (s *integrationServer) realImplementation(t *testing.T) *Real {
	t.Helper()
	realTmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatalf("find tmux: %v", err)
	}
	wrapperDir := t.TempDir()
	wrapperPath := filepath.Join(wrapperDir, "tmux")
	script := "#!/bin/sh\nexec \"$TMUX_REAL_BIN\" -S \"$TMUX_SOCKET_PATH\" \"$@\"\n"
	if err := os.WriteFile(wrapperPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write tmux wrapper: %v", err)
	}
	t.Setenv("TMUX_REAL_BIN", realTmux)
	t.Setenv("TMUX_SOCKET_PATH", s.socketPath)
	t.Setenv("PATH", wrapperDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return NewReal()
}

func (s *integrationServer) killServer() {
	_ = exec.Command("tmux", "-S", s.socketPath, "kill-server").Run()
}

func (s *integrationServer) newDetachedSession(name string) {
	// -d: detached. -x/-y: pin a known terminal size so split-window
	// success doesn't depend on the test runner's TERM.
	s.mustCmd("new-session", "-d", "-s", name, "-x", "200", "-y", "60")
}

// firstWindowID returns the ID of the active window in the session.
func (s *integrationServer) firstWindowID(session string) string {
	return s.mustCmd("display-message", "-t", session, "-p", "#{window_id}")
}

// listPaneIDs returns pane IDs in tmux's natural depth-first order.
func (s *integrationServer) listPaneIDs(target string) []string {
	out := s.mustCmd("list-panes", "-t", target, "-F", "#{pane_id}")
	return strings.Split(out, "\n")
}

// split runs split-window and returns the new pane ID.
func (s *integrationServer) split(target, dir string, before bool) string {
	args := []string{"split-window"}
	if before {
		args = append(args, "-fb")
	}
	flag := "-v"
	if dir == "h" {
		flag = "-h"
	}
	args = append(args, "-t", target, flag, "-c", "/tmp", "-P", "-F", "#{pane_id}")
	return s.mustCmd(args...)
}

// killPane kills a pane by ID. Mirror of the SplitWindow helper for
// callsite symmetry — keeps tmux command details out of test bodies.
func (s *integrationServer) killPane(paneID string) {
	s.mustCmd("kill-pane", "-t", paneID)
}

// paneGeometry returns (left, top, width, height) for a pane.
func (s *integrationServer) paneGeometry(paneID string) (left, top, width, height int) {
	out := s.mustCmd("display-message", "-t", paneID, "-p",
		"#{pane_left} #{pane_top} #{pane_width} #{pane_height}")
	if _, err := fmt.Sscanf(out, "%d %d %d %d", &left, &top, &width, &height); err != nil {
		s.t.Fatalf("parsing geometry %q: %v", out, err)
	}
	return
}

// --- Tests ---

// TestIntegration_SplitNestsBinaryTree mirrors TestMockLayout_SplitNestsBinaryTree.
// Two successive splits against the previous pane should yield three panes
// in their creation order in real tmux too.
func TestIntegration_SplitNestsBinaryTree(t *testing.T) {
	s, win, root := setupSession(t)
	a := s.split(root, "v", false)
	b := s.split(a, "v", false)

	got := s.listPaneIDs(win)
	want := []string{root, a, b}
	if !slices.Equal(got, want) {
		t.Errorf("pane order = %v, want %v", got, want)
	}
}

// TestIntegration_SplitBeforeWrapsRoot mirrors TestMockLayout_SplitBeforeWrapsRoot.
// `split-window -fb` should insert the new pane at the top/left of the
// window, ahead of any existing panes.
func TestIntegration_SplitBeforeWrapsRoot(t *testing.T) {
	s, win, root := setupSession(t)
	b := s.split(root, "v", false)
	prepended := s.split(root, "v", true)

	got := s.listPaneIDs(win)
	want := []string{prepended, root, b}
	if !slices.Equal(got, want) {
		t.Errorf("pane order = %v, want %v", got, want)
	}

	// The prepended pane must occupy the topmost row in the window.
	_, prependedTop, _, _ := s.paneGeometry(prepended)
	_, rootTop, _, _ := s.paneGeometry(root)
	if prependedTop >= rootTop {
		t.Errorf("prepended pane top=%d not above root top=%d", prependedTop, rootTop)
	}
}

// TestIntegration_KillPaneCollapsesBinarySplit mirrors
// TestMockLayout_KillPaneCollapsesBinarySplit. After killing one of two
// sibling panes, the survivor should be the only pane left in the window
// (tmux's binary-split tree collapses).
func TestIntegration_KillPaneCollapsesBinarySplit(t *testing.T) {
	s, win, root := setupSession(t)
	other := s.split(root, "v", false)
	s.killPane(other)

	got := s.listPaneIDs(win)
	want := []string{root}
	if !slices.Equal(got, want) {
		t.Errorf("after kill, pane order = %v, want %v", got, want)
	}
}

// TestIntegration_MixedAxisLayout exercises the same shape as
// TestSurfaceRestore_LayoutMixedAxisStaysIntact: a horizontal split on the
// outer axis with a vertical split inside the right half.
func TestIntegration_MixedAxisLayout(t *testing.T) {
	s, win, root := setupSession(t)
	right := s.split(root, "h", false)
	rightBottom := s.split(right, "v", false)

	got := s.listPaneIDs(win)
	want := []string{root, right, rightBottom}
	if !slices.Equal(got, want) {
		t.Errorf("pane order = %v, want %v", got, want)
	}

	// Geometry sanity: root and right share the same row (horizontal
	// split); right and rightBottom share the same column (vertical
	// split inside right's region).
	rootLeft, rootTop, _, _ := s.paneGeometry(root)
	rightLeft, rightTop, _, _ := s.paneGeometry(right)
	rightBottomLeft, rightBottomTop, _, _ := s.paneGeometry(rightBottom)

	if rootTop != rightTop {
		t.Errorf("root and right not on same row: root_top=%d right_top=%d", rootTop, rightTop)
	}
	if rootLeft >= rightLeft {
		t.Errorf("root_left=%d not left of right_left=%d", rootLeft, rightLeft)
	}
	if rightLeft != rightBottomLeft {
		t.Errorf("right and rightBottom not in same column: right_left=%d rightBottom_left=%d",
			rightLeft, rightBottomLeft)
	}
	if rightTop >= rightBottomTop {
		t.Errorf("right_top=%d not above rightBottom_top=%d", rightTop, rightBottomTop)
	}
}

// TestIntegration_StackedCloseRestoreSequence simulates the user-reported
// "delete last of three, restore appends" scenario at the tmux primitive
// level. Build [root, middle, bottom], close bottom, re-add by splitting
// against middle (matching SurfaceAdd's `lastSurfaceInLayoutGroup` behavior),
// and verify the new pane lands at the visual end.
func TestIntegration_StackedCloseRestoreSequence(t *testing.T) {
	s, win, root := setupSession(t)
	middle := s.split(root, "v", false)
	bottom := s.split(middle, "v", false)

	got := s.listPaneIDs(win)
	want := []string{root, middle, bottom}
	if !slices.Equal(got, want) {
		t.Fatalf("initial pane order = %v, want %v", got, want)
	}

	// Close the last pane, then re-add by splitting against the now-last
	// surviving sibling — this is what bay's restore does.
	s.killPane(bottom)
	got = s.listPaneIDs(win)
	if !slices.Equal(got, []string{root, middle}) {
		t.Fatalf("after kill, pane order = %v, want %v", got, []string{root, middle})
	}

	restored := s.split(middle, "v", false)
	got = s.listPaneIDs(win)
	want = []string{root, middle, restored}
	if !slices.Equal(got, want) {
		t.Errorf("after restore, pane order = %v, want %v", got, want)
	}
}

// TestIntegration_SessionOptionsTargetExact pins the workaround for a
// tmux quirk that motivated resolveSessionTarget in real.go: on tmux
// 3.6a, set-option / show-options reject the "=name" exact-match
// prefix that has-session and rename-session honor. Targeting by bare
// name then prefix-matches sibling sessions, so writing to "loom"
// when only "loom-old" exists silently writes to "loom-old". The
// $session_id form ($1, $2, ...) is unambiguous; bay's real impl
// resolves the name to that ID via list-sessions before issuing
// option commands.
//
// If a future tmux version restores `=name` semantics for option
// commands, this test still passes (the $id approach also works);
// the test fails only if tmux's targeting semantics regress in a way
// that would let the prefix-match bug back in.
func TestIntegration_SessionOptionsTargetExact(t *testing.T) {
	s := startTmux(t)
	s.newDetachedSession("loom-old")
	r := s.realImplementation(t)

	// The prefix-match bug is easiest to catch when only the longer
	// sibling exists: a bare `-t loom` would silently target
	// "loom-old". Real.SetSessionOption must resolve exact names first
	// and reject the missing target instead.
	if err := r.SetSessionOption("loom", "@bay-test-marker", "WRONG"); err == nil {
		t.Fatal("SetSessionOption(\"loom\") succeeded while only loom-old exists")
	}
	if got, err := r.GetSessionOption("loom-old", "@bay-test-marker"); err != nil || got != "" {
		t.Fatalf("loom-old marker after failed loom write = %q, err=%v; want empty", got, err)
	}

	if err := r.SetSessionOption("loom-old", "@bay-test-marker", "VALUE-OLD"); err != nil {
		t.Fatalf("SetSessionOption(\"loom-old\"): %v", err)
	}
	if got, err := r.GetSessionOption("loom", "@bay-test-marker"); err != nil || got != "" {
		t.Fatalf("GetSessionOption(\"loom\") = %q, err=%v; want empty while loom is absent", got, err)
	}

	if err := r.NewSession("loom"); err != nil {
		t.Fatalf("NewSession(\"loom\"): %v", err)
	}
	if err := r.SetSessionOption("loom", "@bay-test-marker", "VALUE-LOOM"); err != nil {
		t.Fatalf("SetSessionOption(\"loom\"): %v", err)
	}

	if got, err := r.GetSessionOption("loom", "@bay-test-marker"); err != nil || got != "VALUE-LOOM" {
		t.Errorf("loom marker = %q, err=%v; want VALUE-LOOM", got, err)
	}
	if got, err := r.GetSessionOption("loom-old", "@bay-test-marker"); err != nil || got != "VALUE-OLD" {
		t.Errorf("loom-old marker = %q, err=%v; want VALUE-OLD", got, err)
	}
}

// TestIntegration_CurrentSessionAnchoring pins the tmux behavior that
// makes currentTarget() necessary.
//
// With no client context, tmux resolves an untargeted query against the
// most recently active session on the server — not the session that
// invoked the command. bay's keybindings run via run-shell, which
// exports TMUX but no TMUX_PANE, so before anchoring, a key pressed in
// one dock resolved to whichever session happened to be newest
// (including a detached one spawned by unrelated background tooling).
func TestIntegration_CurrentSessionAnchoring(t *testing.T) {
	s := startTmux(t)
	s.newDetachedSession("alpha")
	// beta is created second, so it is the most recently active session
	// and wins any untargeted resolution.
	s.newDetachedSession("beta")

	alphaID := s.mustCmd("display-message", "-t", "alpha", "-p", "#{session_id}")
	if !strings.HasPrefix(alphaID, "$") {
		t.Fatalf("unexpected session id %q", alphaID)
	}

	r := s.realImplementation(t)

	// Reproduce the run-shell environment: TMUX names alpha's session,
	// TMUX_PANE is absent.
	t.Setenv("TMUX", fmt.Sprintf("%s,1234,%s", s.socketPath, strings.TrimPrefix(alphaID, "$")))
	t.Setenv("TMUX_PANE", "")

	// Ground truth: untargeted resolution picks beta, not the invoking
	// session. If tmux ever stops doing this, the fix is no longer
	// load-bearing and this test should be the thing that says so.
	if got := s.mustCmd("display-message", "-p", "#{session_name}"); got != "beta" {
		t.Errorf("untargeted display-message = %q, want %q "+
			"(tmux no longer prefers the newest session)", got, "beta")
	}

	// The fix: anchored to TMUX's session, bay sees alpha.
	got, err := r.CurrentSession()
	if err != nil {
		t.Fatalf("CurrentSession: %v", err)
	}
	if got != "alpha" {
		t.Errorf("CurrentSession() = %q, want %q", got, "alpha")
	}
}

// TestIntegration_CurrentPaneIDAnchoring covers the destructive edge of
// the same bug: `bay close self` / `bay sf close self` resolve the
// target from the current pane, so an unanchored answer closes a
// surface in the wrong session.
func TestIntegration_CurrentPaneIDAnchoring(t *testing.T) {
	s := startTmux(t)
	s.newDetachedSession("alpha")
	alphaPane := s.listPaneIDs(s.firstWindowID("alpha"))[0]
	s.newDetachedSession("beta")
	betaPane := s.listPaneIDs(s.firstWindowID("beta"))[0]

	r := s.realImplementation(t)

	// The run-shell environment again: no TMUX_PANE to fall back on.
	// (tmux honors TMUX_PANE natively when it is set, so anchoring only
	// has to earn its keep when it is absent — exactly the keybinding
	// case, and exactly when `close self` is destructive.)
	alphaID := s.mustCmd("display-message", "-t", "alpha", "-p", "#{session_id}")
	t.Setenv("TMUX", fmt.Sprintf("%s,1234,%s", s.socketPath, strings.TrimPrefix(alphaID, "$")))
	t.Setenv("TMUX_PANE", "")

	got, err := r.CurrentPaneID()
	if err != nil {
		t.Fatalf("CurrentPaneID: %v", err)
	}
	if got != alphaPane {
		t.Errorf("CurrentPaneID() = %q, want %q (beta's pane is %q)", got, alphaPane, betaPane)
	}
}

// TestIntegration_ListPanesReportsDeadPane pins ListWindows parsing and Pane.Dead to tmux's
// pane_dead: a pane whose process exits under remain-on-exit stays in
// the window and must read as dead, since its PID is stale.
func TestIntegration_ListPanesReportsDeadPane(t *testing.T) {
	s, winID, rootPaneID := setupSession(t)
	s.mustCmd("set-option", "-w", "-t", winID, "remain-on-exit", "on")
	deadPane := s.mustCmd("split-window", "-t", rootPaneID, "-P", "-F", "#{pane_id}", "true")
	r := s.realImplementation(t)

	// The lookup reaches the pane through the session's window list.
	windows, err := r.ListWindows("test")
	if err != nil || len(windows) != 1 || windows[0].ID != winID {
		t.Fatalf("ListWindows = %+v, %v; want window %s", windows, err, winID)
	}

	byID := func() map[string]Pane {
		panes, err := r.ListPanes(winID)
		if err != nil {
			t.Fatalf("ListPanes: %v", err)
		}
		m := map[string]Pane{}
		for _, p := range panes {
			m[p.ID] = p
		}
		return m
	}
	deadline := time.Now().Add(5 * time.Second)
	panes := byID()
	for !panes[deadPane].Dead && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
		panes = byID()
	}
	if !panes[deadPane].Dead {
		t.Fatalf("pane %s never reported dead: %+v", deadPane, panes)
	}
	if panes[rootPaneID].Dead {
		t.Fatalf("live root pane reported dead: %+v", panes[rootPaneID])
	}
	all, err := r.ListAllPanes()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range all {
		if p.WindowID != winID || p.Dead != (p.ID == deadPane) {
			t.Errorf("ListAllPanes has %+v; the dead pane is %s", p, deadPane)
		}
	}
	if len(all) != 2 {
		t.Errorf("ListAllPanes has %d panes, want 2", len(all))
	}
}

// TestIntegration_WindowTargetsNameTheSession checks that SelectWindow and
// MoveWindowAfter act in the named session when the window is also linked
// into another session that was used more recently.
func TestIntegration_WindowTargetsNameTheSession(t *testing.T) {
	s := startTmux(t)
	s.newDetachedSession("dock")
	first := s.firstWindowID("dock")
	s.mustCmd("new-window", "-d", "-t", "=dock:")
	s.newDetachedSession("aux")
	s.mustCmd("link-window", "-s", "=dock:"+first, "-t", "=aux:")
	r := s.realImplementation(t)

	added := s.mustCmd("new-window", "-d", "-t", "=dock:", "-P", "-F", "#{window_id}")
	if err := r.MoveWindowAfter("dock", added, first); err != nil {
		t.Fatalf("MoveWindowAfter: %v", err)
	}
	dockWindows := strings.Split(s.mustCmd("list-windows", "-t", "=dock", "-F", "#{window_id}"), "\n")
	if len(dockWindows) != 3 || dockWindows[1] != added {
		t.Errorf("dock windows = %v, want %s second", dockWindows, added)
	}
	if aux := s.mustCmd("list-windows", "-t", "=aux", "-F", "#{window_id}"); strings.Contains(aux, added) {
		t.Errorf("aux windows = %q, want no %s", aux, added)
	}

	if err := r.SelectWindow("dock", first); err != nil {
		t.Fatalf("SelectWindow: %v", err)
	}
	if got := s.mustCmd("display-message", "-t", "=dock:", "-p", "#{window_id}"); got != first {
		t.Errorf("dock's current window = %s, want %s", got, first)
	}
}

// TestIntegration_BackgroundWindowKeepsTheCurrentWindow checks that
// creating and moving a window in the background leaves the session's
// current window current.
func TestIntegration_BackgroundWindowKeepsTheCurrentWindow(t *testing.T) {
	s, first, _ := setupSession(t)
	s.mustCmd("new-window", "-d", "-t", "=test:")
	r := s.realImplementation(t)

	win, err := r.NewWindowInBackground("test", "bg", "/tmp")
	if err != nil {
		t.Fatal(err)
	}
	if got := s.firstWindowID("test"); got != first {
		t.Errorf("after creating, current window = %s, want %s", got, first)
	}
	windows := strings.Split(s.mustCmd("list-windows", "-t", "=test", "-F", "#{window_id}"), "\n")
	if err := r.MoveWindowAfterInBackground("test", win, windows[len(windows)-1]); err != nil {
		t.Fatal(err)
	}
	if got := s.firstWindowID("test"); got != first {
		t.Errorf("after moving, current window = %s, want %s", got, first)
	}
}

// TestIntegration_KillSessionKillsWindowsLinkedElsewhere checks that a
// window of a killed session does not keep running in another session it
// is linked into.
func TestIntegration_KillSessionKillsWindowsLinkedElsewhere(t *testing.T) {
	s := startTmux(t)
	s.newDetachedSession("dock")
	shared := s.firstWindowID("dock")
	s.mustCmd("new-window", "-d", "-t", "=dock:")
	s.newDetachedSession("aux")
	s.mustCmd("link-window", "-d", "-s", "=dock:"+shared, "-t", "=aux:")
	r := s.realImplementation(t)

	if err := r.KillSession("dock"); err != nil {
		t.Fatalf("KillSession: %v", err)
	}
	if aux := s.mustCmd("list-windows", "-t", "=aux", "-F", "#{window_id}"); strings.Contains(aux, shared) {
		t.Errorf("aux windows = %q, want no %s", aux, shared)
	}
	if out, err := s.tmuxCmd("has-session", "-t", "=dock"); err == nil {
		t.Errorf("dock session still exists: %s", out)
	}
}

// A pane option stays when the pane is respawned, and a pane split from it
// does not have it.
func TestIntegration_PaneOption(t *testing.T) {
	s, win, pane := setupSession(t)
	r := s.realImplementation(t)
	get := func(id string) string {
		t.Helper()
		v, err := r.GetPaneOption(id, "@bay-test")
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if got := get(pane); got != "" {
		t.Errorf("before it is set: %q", got)
	}
	if err := r.SetPaneOption(pane, "@bay-test", "1"); err != nil {
		t.Fatal(err)
	}
	if err := r.RespawnPane(pane, t.TempDir(), "sleep 60", nil); err != nil {
		t.Fatal(err)
	}
	split := s.split(pane, "v", false)
	if a, b := get(pane), get(split); a != "1" || b != "" {
		t.Errorf("respawned pane %q, split pane %q in %s; want 1 and none", a, b, win)
	}
}

func TestIntegration_RespawnPaneReportsACommandTooLong(t *testing.T) {
	s, _, pane := setupSession(t)
	err := s.realImplementation(t).RespawnPane(pane, t.TempDir(), "sleep 60 "+strings.Repeat("#", 17000), nil)
	if err == nil || !strings.Contains(err.Error(), "too long") || len(err.Error()) > 200 {
		t.Errorf("err = %.300v", err)
	}
}

// TestMain lets the test binary play a process inside a tmux window:
// with BAY_TEST_KILL_SESSION set, it kills that session from inside it.
func TestMain(m *testing.M) {
	if name := os.Getenv("BAY_TEST_KILL_SESSION"); name != "" {
		_ = NewReal().KillSession(name)
		time.Sleep(10 * time.Second)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// TestIntegration_KillSessionFromInsideKillsEveryWindow runs KillSession
// in the session's first window. Killing that window ends the process, so
// it must be killed last, or the windows after it keep running.
func TestIntegration_KillSessionFromInsideKillsEveryWindow(t *testing.T) {
	s := startTmux(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s.newDetachedSession("keep")
	s.mustCmd("new-session", "-d", "-s", "dock", "-e", "BAY_TEST_KILL_SESSION=dock", "sleep 3; exec "+exe)
	s.mustCmd("new-window", "-d", "-t", "=dock:", "sleep 60")
	s.mustCmd("new-window", "-d", "-t", "=dock:", "sleep 60")
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := s.tmuxCmd("has-session", "-t", "=dock"); err != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("the session survived: %s", s.mustCmd("list-windows", "-a", "-F", "#{session_name}:#{window_index} #{pane_current_command}"))
}

// TestIntegration_ListPanesReportsStartPath pins Pane.StartPath to the
// folder a pane was started in, which stays when its shell changes folder.
func TestIntegration_ListPanesReportsStartPath(t *testing.T) {
	s, winID, rootPaneID := setupSession(t)
	dir := t.TempDir() // holds no tab
	pane := s.mustCmd("split-window", "-t", rootPaneID, "-c", dir, "-P", "-F", "#{pane_id}", "cd / && exec sleep 60")
	r := s.realImplementation(t)
	panes, err := r.ListPanes(winID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range panes {
		if p.ID == pane {
			found = true
			if p.StartPath != dir {
				t.Errorf("StartPath = %q, want %q", p.StartPath, dir)
			}
		}
	}
	if !found {
		t.Errorf("pane %s is not in %+v", pane, panes)
	}
}

// TestIntegration_PanesOpenInTheFolderGiven opens a pane in each way bay
// opens one, in folders whose names hold what tmux reads in a format.
func TestIntegration_PanesOpenInTheFolderGiven(t *testing.T) {
	s, winID, root := setupSession(t)
	s.mustCmd("set-option", "-t", "test", SessionIDOption, "id-1")
	// A pane given no command runs this one, which starts sooner than a
	// person's shell.
	s.mustCmd("set-option", "-g", "default-command", "exec sleep 60")
	r := s.realImplementation(t)
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	inWindow := func(id string, err error) (string, error) {
		if err != nil {
			return "", err
		}
		return s.listPaneIDs(id)[0], nil
	}
	ways := map[string]func(dir string) (string, error){
		"new":        func(dir string) (string, error) { return inWindow(r.NewWindow("test", "w", dir)) },
		"background": func(dir string) (string, error) { return inWindow(r.NewWindowInBackground("test", "w", dir)) },
		"split":      func(dir string) (string, error) { return r.SplitWindow(root, "h", dir, false) },
		"split owned": func(dir string) (string, error) {
			return r.SplitWindowOf(Owner{Session: "test", ID: "id-1"}, winID, root, "h", dir, false, true)
		},
		"respawn": func(dir string) (string, error) {
			id, err := inWindow(r.NewWindowInBackground("test", "w", parent))
			if err != nil {
				return "", err
			}
			return id, r.RespawnPane(id, dir, "", nil)
		},
	}
	for _, name := range []string{"a#S", "b##S", "c#{session_name}", "d#(true)", "e#[x]", "f##[x]", "g###[x]", "h#,#}", "i 100% %H", "it's", "end#", "j;", "k;;", `l\;`, "m#;"} {
		dir := filepath.Join(parent, name)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for way, open := range ways {
			pane, err := open(dir)
			if err != nil {
				t.Fatalf("%s in %q: %v", way, name, err)
			}
			if got := s.mustCmd("display-message", "-p", "-t", pane, "#{pane_start_path}"); got != dir {
				t.Errorf("%s: start folder %q, want %q", way, got, dir)
			}
			// The pane starts in another folder when tmux cannot enter
			// the one it was given.
			got := ""
			for deadline := time.Now().Add(5 * time.Second); got != dir && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
				got = s.mustCmd("display-message", "-p", "-t", pane, "#{pane_current_path}")
			}
			if got != dir {
				t.Errorf("%s: the pane is in %q, want %q", way, got, dir)
			}
			s.mustCmd("kill-pane", "-t", pane)
		}
	}
}

// TestIntegration_TextThatEndsInASemicolon gives tmux names, option values,
// keys and commands whose last character is ";".
func TestIntegration_TextThatEndsInASemicolon(t *testing.T) {
	s, winID, _ := setupSession(t)
	s.mustCmd("set-option", "-t", "test", SessionIDOption, "id-1")
	r := s.realImplementation(t)
	owner := Owner{Session: "test", ID: "id-1"}
	name := func() string { return s.mustCmd("display-message", "-p", "-t", winID, "#{window_name}") }
	for _, text := range []string{"a;", "b;;"} {
		if err := r.RenameWindow(winID, text); err != nil || name() != text {
			t.Errorf("rename to %q: name %q, %v", text, name(), err)
		}
		if ok, err := r.RenameWindowOf(owner, winID, "of "+text); !ok || err != nil || name() != "of "+text {
			t.Errorf("owned rename to %q: name %q, %v, %v", "of "+text, name(), ok, err)
		}
	}
	for _, text := range []string{"a;", "b;;", `c\;`} {
		if err := r.SetWindowOption(winID, "@text", text); err != nil {
			t.Error(err)
		}
		if got, err := r.GetWindowOption(winID, "@text"); err != nil || got != text {
			t.Errorf("option %q: %q, %v", text, got, err)
		}
	}

	pane := s.mustCmd("new-window", "-d", "-t", "test", "-P", "-F", "#{pane_id}", "exec sleep 60")
	shows := func(want string) {
		t.Helper()
		got := ""
		for deadline := time.Now().Add(5 * time.Second); !strings.Contains(got, want) && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			got = s.mustCmd("capture-pane", "-p", "-t", pane)
		}
		if !strings.Contains(got, want) {
			t.Errorf("the pane shows %q, want %q", got, want)
		}
	}
	if err := r.RespawnPane(pane, "/", `echo "$TEXT"; exec cat;`, []string{"TEXT=set;"}); err != nil {
		t.Fatal(err)
	}
	shows("set;")
	if err := r.SendKeys(pane, "typed;"); err != nil {
		t.Fatal(err)
	}
	shows("typed;")
}

// TestIntegration_PaneStateWhenServerIsGone pins the difference between a
// pane that is gone and a server that does not answer.
func TestIntegration_PaneStateWhenServerIsGone(t *testing.T) {
	s, _, root := setupSession(t)
	r := s.realImplementation(t)
	if err := r.SetSessionOption("test", SessionIDOption, "id-1"); err != nil {
		t.Fatal(err)
	}
	s.newDetachedSession("other session")
	s.mustCmd("set-option", "-g", "remain-on-exit", "on")
	dead := s.mustCmd("new-window", "-d", "-t", "test:", "-P", "-F", "#{pane_id}", "true")
	var snap *PaneSnapshot
	var err error
	for i := 0; i < 50; i++ {
		if snap, err = r.PaneSnapshot(); err != nil {
			t.Fatal(err)
		}
		if !snap.Live[dead] {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !snap.Live[root] || snap.Live[dead] || len(snap.Live) != 2 {
		t.Errorf("live = %v, want %s and the other session's pane, without %s", snap.Live, root, dead)
	}
	if len(snap.Markers) != 2 || snap.Markers["test"] != "id-1" || snap.Markers["other session"] != "" {
		t.Errorf("markers = %v", snap.Markers)
	}
	for pane, want := range map[string]bool{root: true, dead: false, "%999": false} {
		if got, err := r.PaneExists(pane); err != nil || got != want {
			t.Errorf("PaneExists(%s) = %v, %v; want %v", pane, got, err, want)
		}
	}

	// The option anywhere but on a session: the sessions it hides or fills in
	// for are unclear, and the others keep their own. The dead pane is told
	// from the live one throughout.
	for _, tc := range []struct {
		scope       []string
		value       string
		test, other bool // unclear
	}{
		{[]string{"-s"}, "x", true, true},
		{[]string{"-g"}, "x", false, true},
		{[]string{"-g"}, "id-1", true, true},
		{[]string{"-gw"}, "x", true, true},
		{[]string{"-p", "-t", dead}, "x", true, false},
		{[]string{"-w", "-t", "test:"}, "x", true, false},
		{[]string{"-w", "-t", "other session:"}, "x", false, false},
	} {
		s.mustCmd(append(append([]string{"set-option"}, tc.scope...), SessionIDOption, tc.value)...)
		snap, err := r.PaneSnapshot()
		if err != nil {
			t.Fatalf("%v: %v", tc.scope, err)
		}
		if (snap.Unclear["test"] != "") != tc.test || (snap.Unclear["other session"] != "") != tc.other {
			t.Errorf("%v %s: unclear = %v", tc.scope, tc.value, snap.Unclear)
		}
		if want := map[bool]string{true: "", false: "id-1"}[tc.test]; snap.Markers["test"] != want {
			t.Errorf("%v %s: marker = %q, want %q", tc.scope, tc.value, snap.Markers["test"], want)
		}
		if !snap.Live[root] || snap.Live[dead] {
			t.Errorf("%v: live = %v", tc.scope, snap.Live)
		}
		s.mustCmd(append(append([]string{"set-option", "-u"}, tc.scope...), SessionIDOption)...)
	}

	s.killServer()
	if snap, err := r.PaneSnapshot(); err == nil || snap != nil {
		t.Errorf("PaneSnapshot with no server = %v, %v; want an error", snap, err)
	}
	if got, err := r.PaneExists(root); err == nil {
		t.Errorf("PaneExists with no server = %v, nil; want an error", got)
	}
}

// TestIntegration_PastListIsEmptyOutsideTheView pins that a message shown
// anywhere but in the docket view starts at the left.
func TestIntegration_PastListIsEmptyOutsideTheView(t *testing.T) {
	s, _, _ := setupSession(t)
	if got := s.mustCmd("display-message", "-p", PastList+"x"); got != "x" {
		t.Errorf("PastList outside the view = %q", strings.TrimSuffix(got, "x"))
	}
}

// TestIntegration_PaneOptionKeepsItsText pins that a value with characters
// that tmux gives a meaning is read back as it was written.
func TestIntegration_PaneOptionKeepsItsText(t *testing.T) {
	s, _, pane := setupSession(t)
	r := s.realImplementation(t)
	for _, want := range []string{
		`{"dock":"a b","bay":"b1001","surface":1,"session":"0f","pane":"%5"}`,
		`{"dock":"a;b#{pane_id}$HOME'\"é\\","bay":"home","surface":12,"session":"","pane":""}`,
	} {
		if err := r.SetPaneOption(pane, "@bay-test", want); err != nil {
			t.Fatal(err)
		}
		if got, err := r.GetPaneOption(pane, "@bay-test"); err != nil || got != want {
			t.Errorf("read %q, %v; wrote %q", got, err, want)
		}
	}
	if err := r.SetPaneOption(pane, "@bay-test", ""); err != nil {
		t.Fatal(err)
	}
	if got, err := r.GetPaneOption(pane, "@bay-test"); err != nil || got != "" {
		t.Errorf("after clearing: %q, %v", got, err)
	}
}

// TestIntegration_CurrentPane pins that one command reads the pane and its
// process.
func TestIntegration_CurrentPane(t *testing.T) {
	s, _, pane := setupSession(t)
	r := s.realImplementation(t)
	t.Setenv("TMUX", s.socketPath+",1,0")
	t.Setenv("TMUX_PANE", pane)
	pid, err := r.GetPanePID(pane)
	if err != nil {
		t.Fatal(err)
	}
	want := CurrentPane{ID: pane, PID: pid}
	if got, err := r.CurrentPane(); err != nil || got != want {
		t.Errorf("read %+v, %v; want %+v", got, err, want)
	}
}

// TestIntegration_WaitingMarkOfAPane pins how a pane's waiting mark is
// read and removed: a pane's own mark hides its window's, a pane without
// one reads its window's, and the select hooks remove the marks of what
// is selected.
func TestIntegration_WaitingMarkOfAPane(t *testing.T) {
	s, win, p := setupSession(t)
	r := s.realImplementation(t)
	q := s.split(p, "h", false)
	waiting := func() (map[string]bool, map[string]bool) {
		t.Helper()
		windows, err := r.WaitingOrBellWindowIDs("test")
		if err != nil {
			t.Fatal(err)
		}
		panes, err := r.WaitingOrBellPaneIDs("test")
		if err != nil {
			t.Fatal(err)
		}
		return windows, panes
	}

	if windows, panes := waiting(); len(windows) != 0 || len(panes) != 0 {
		t.Fatalf("with no mark: windows %v, panes %v", windows, panes)
	}

	// A mark on one pane: that pane and its window wait.
	s.mustCmd("set-option", "-p", "-t", q, "@bay-waiting", "1")
	if windows, panes := waiting(); !windows[win] || !panes[q] || panes[p] {
		t.Errorf("a mark on %s: windows %v, panes %v", q, windows, panes)
	}

	// A mark on the window: each pane without its own reads it.
	s.mustCmd("set-option", "-pu", "-t", q, "@bay-waiting")
	s.mustCmd("set-option", "-w", "-t", win, "@bay-waiting", "1")
	if windows, panes := waiting(); !windows[win] || !panes[p] || !panes[q] {
		t.Errorf("a mark on %s: windows %v, panes %v", win, windows, panes)
	}

	// A pane's own value hides its window's.
	s.mustCmd("set-option", "-p", "-t", q, "@bay-waiting", "0")
	if _, panes := waiting(); !panes[p] || panes[q] {
		t.Errorf("%s set to 0 under a marked window: panes %v", q, panes)
	}
	s.mustCmd("set-option", "-wu", "-t", win, "@bay-waiting")
	s.mustCmd("set-option", "-pu", "-t", q, "@bay-waiting")

	// The select hooks remove marks only in a window that a client shows.
	cmd := exec.Command("tmux", "-S", s.socketPath, "source-file", "-")
	cmd.Stdin = strings.NewReader(strings.Join(ClearWaitingHooks, "\n") + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("source-file: %v: %s", err, out)
	}
	other := s.mustCmd("new-window", "-d", "-t", "test", "-P", "-F", "#{window_id}")
	x := s.mustCmd("list-panes", "-t", other, "-F", "#{pane_id}")
	y := s.split(x, "h", false) // the other window's current pane is now y
	s.mustCmd("set-option", "-p", "-t", x, "@bay-waiting", "1")
	s.mustCmd("select-pane", "-t", x)
	if _, panes := waiting(); !panes[x] {
		t.Errorf("selecting %s with no client removed its mark: %v", x, panes)
	}
	s.mustCmd("select-pane", "-t", y)

	client := exec.Command("tmux", "-S", s.socketPath, "-C", "attach", "-t", "test")
	stdin, err := client.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stdin.Close(); _ = client.Wait() })
	for i := 0; s.mustCmd("display-message", "-p", "-t", win, "#{window_active_clients}") == "0"; i++ {
		if i == 50 {
			t.Fatal("the control client did not attach")
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Selecting a pane, in the window the client shows.
	s.mustCmd("select-pane", "-t", p)
	s.mustCmd("set-option", "-p", "-t", p, "@bay-waiting", "1")
	s.mustCmd("set-option", "-p", "-t", q, "@bay-waiting", "1")
	s.mustCmd("select-pane", "-t", q)
	if _, panes := waiting(); !panes[p] || panes[q] {
		t.Errorf("after selecting %s: panes %v; want only %s", q, panes, p)
	}

	// Selecting a pane of a window the client does not show keeps its mark;
	// the pane is then current there.
	if _, panes := waiting(); !panes[x] {
		t.Fatalf("%s lost its mark: %v", x, panes)
	}
	s.mustCmd("select-pane", "-t", x)
	if _, panes := waiting(); !panes[x] {
		t.Errorf("selecting %s in a window nobody shows removed its mark", x)
	}

	// Changing to that window removes its mark and its current pane's.
	s.mustCmd("set-option", "-w", "-t", other, "@bay-waiting", "1")
	s.mustCmd("next-window", "-t", "test")
	if windows, panes := waiting(); panes[x] || panes[y] || windows[other] {
		t.Errorf("after next-window to %s: windows %v, panes %v", other, windows, panes)
	}
	if v := s.mustCmd("show-options", "-wqv", "-t", other, "@bay-waiting"); v != "" {
		t.Errorf("the window's mark after changing to it: %q", v)
	}

	// Killing the current pane removes the mark of the pane that is then
	// current.
	s.mustCmd("set-option", "-p", "-t", y, "@bay-waiting", "1")
	s.mustCmd("kill-pane", "-t", x)
	if _, panes := waiting(); panes[y] {
		t.Errorf("after killing the current pane, %s keeps its mark", y)
	}

	// Changing the client to another session removes the marks of the
	// window it then shows and of that window's current pane.
	s.newDetachedSession("second")
	sw := s.firstWindowID("second")
	sp := s.listPaneIDs(sw)[0]
	s.mustCmd("set-option", "-p", "-t", sp, "@bay-waiting", "1")
	s.mustCmd("set-option", "-w", "-t", sw, "@bay-waiting", "1")
	name := s.mustCmd("list-clients", "-F", "#{client_name}")
	s.mustCmd("switch-client", "-c", name, "-t", "second")
	for i := 0; s.mustCmd("show-options", "-pqv", "-t", sp, "@bay-waiting") != ""; i++ {
		if i == 50 {
			t.Fatalf("after switching the client to %s, its pane keeps its mark", "second")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if v := s.mustCmd("show-options", "-wqv", "-t", sw, "@bay-waiting"); v != "" {
		t.Errorf("after switching the client, the window's mark is %q", v)
	}
}

// Real tmux prints the hook each stale line sets as StaleClearWaitingHooks
// records it, and each current line's hook as ClearWaitingHookShown gives
// it, so that setup can find them on a running server.
func TestIntegration_StaleClearWaitingHooksAsShown(t *testing.T) {
	s, _, _ := setupSession(t)
	var lines []string
	for _, h := range StaleClearWaitingHooks {
		lines = append(lines, h.Line)
	}
	cmd := exec.Command("tmux", "-S", s.socketPath, "source-file", "-")
	cmd.Stdin = strings.NewReader(strings.Join(append(lines, ClearWaitingHooks...), "\n") + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("source-file: %v: %s", err, out)
	}
	shown := map[string]bool{}
	for _, line := range strings.Split(s.mustCmd("show-hooks", "-g"), "\n") {
		slot, command, _ := strings.Cut(strings.TrimSpace(line), " ")
		name, _, _ := strings.Cut(slot, "[")
		shown[name+" "+command] = true
		shown[slot+" "+command] = true
	}
	for _, h := range StaleClearWaitingHooks {
		if !shown[h.Name+" "+h.Command] {
			t.Errorf("tmux does not show %q as %q", h.Line, h.Name+" "+h.Command)
		}
	}
	for _, line := range ClearWaitingHooks {
		if !shown[ClearWaitingHookShown(line)] {
			t.Errorf("tmux does not show %q as %q", line, ClearWaitingHookShown(line))
		}
	}
}

// The owner-checked commands act only on a window or pane of a session that
// has the owner's ID, and the Mock answers as tmux does.
func TestIntegration_OwnerChecked(t *testing.T) {
	s := startTmux(t)
	s.newDetachedSession("dock")
	s.newDetachedSession("other")
	s.mustCmd("set-option", "-t", "=dock:", SessionIDOption, "id-1")
	first := s.firstWindowID("dock")
	win := s.mustCmd("new-window", "-d", "-t", "=dock:", "-P", "-F", "#{window_id}")
	root := s.listPaneIDs(win)[0]
	second := s.split(root, "v", false)
	foreign := s.firstWindowID("other")
	foreignPane := s.listPaneIDs(foreign)[0]
	r := s.realImplementation(t)

	m := NewMock()
	_ = m.NewSession("dock")
	_ = m.NewSession("other")
	_ = m.SetSessionOption("dock", SessionIDOption, "id-1")
	mFirst, _ := m.FindWindowByName("dock", "")
	mWin, _ := m.NewWindow("dock", "w", "/tmp")
	mPanes, _ := m.ListPanes(mWin)
	mRoot := mPanes[0].ID
	mSecond, _ := m.SplitWindow(mRoot, "v", "/tmp", false)
	mForeign, _ := m.FindWindowByName("other", "")
	mForeignPanes, _ := m.ListPanes(mForeign)
	mForeignPane := mForeignPanes[0].ID

	owner := Owner{Session: "dock", ID: "id-1"}
	panes := func() string { return s.mustCmd("list-panes", "-a", "-F", "#{pane_id}") }
	before := panes()
	unchanged := func(what string) {
		t.Helper()
		if now := panes(); now != before {
			t.Errorf("%s: panes = %q, want %q", what, now, before)
		}
	}

	type ids struct{ first, win, root, second, foreign, foreignPane string }
	real, mock := ids{first, win, root, second, foreign, foreignPane}, ids{mFirst, mWin, mRoot, mSecond, mForeign, mForeignPane}
	refused := []struct {
		name string
		o    Owner
		run  func(Interface, Owner, ids) (bool, error)
		want error
	}{
		{"another ID", Owner{Session: "dock", ID: "id-2"}, func(i Interface, o Owner, x ids) (bool, error) { return i.KillPaneOf(o, x.win, x.second) }, ErrNotOwner},
		{"no ID", Owner{Session: "dock", ID: ""}, func(i Interface, o Owner, x ids) (bool, error) { return i.KillPaneOf(o, x.win, x.second) }, ErrNotOwner},
		{"an ID that is not plain text", Owner{Session: "dock", ID: "id-1}"}, func(i Interface, o Owner, x ids) (bool, error) { return i.KillPaneOf(o, x.win, x.second) }, ErrNotOwner},
		{"a session with no ID", Owner{Session: "other", ID: ""}, func(i Interface, o Owner, x ids) (bool, error) { return i.KillWindowOf(o, x.foreign) }, ErrNotOwner},
		{"no such session", Owner{Session: "gone", ID: "id-1"}, func(i Interface, o Owner, x ids) (bool, error) { return i.KillWindowOf(o, x.win) }, ErrNotOwner},
		{"a window of another session", owner, func(i Interface, o Owner, x ids) (bool, error) { return i.KillWindowOf(o, x.foreign) }, nil},
		{"a pane of another session", owner, func(i Interface, o Owner, x ids) (bool, error) { return i.KillPaneOf(o, x.foreign, x.foreignPane) }, nil},
		{"a pane of another session, with a window of this one", owner, func(i Interface, o Owner, x ids) (bool, error) { return i.KillPaneOf(o, x.win, x.foreignPane) }, nil},
		{"a pane of another window of the session", owner, func(i Interface, o Owner, x ids) (bool, error) { return i.KillPaneOf(o, x.first, x.second) }, nil},
		{"no window ID", owner, func(i Interface, o Owner, x ids) (bool, error) { return i.KillPaneOf(o, "", x.second) }, nil},
		{"no pane ID", owner, func(i Interface, o Owner, x ids) (bool, error) { return i.KillPaneOf(o, x.win, "") }, nil},
		{"a window that is gone", owner, func(i Interface, o Owner, x ids) (bool, error) { return i.KillWindowOf(o, "@9999") }, nil},
		{"renaming a window of another session", owner, func(i Interface, o Owner, x ids) (bool, error) { return i.RenameWindowOf(o, x.foreign, "taken") }, nil},
		{"renaming with another ID", Owner{Session: "dock", ID: "id-2"}, func(i Interface, o Owner, x ids) (bool, error) { return i.RenameWindowOf(o, x.win, "taken") }, ErrNotOwner},
	}
	for _, c := range refused {
		for name, impl := range map[string]struct {
			i Interface
			x ids
		}{"tmux": {r, real}, "mock": {m, mock}} {
			did, err := c.run(impl.i, c.o, impl.x)
			if did || err != c.want {
				t.Errorf("%s, %s: %v, %v; want false, %v", c.name, name, did, err, c.want)
			}
		}
		unchanged(c.name)
	}
	if name := s.mustCmd("display-message", "-t", foreign, "-p", "#{window_name}"); name == "taken" {
		t.Errorf("the other session's window was renamed")
	}

	// A split of another session's pane, and one with another ID, make no pane.
	for name, impl := range map[string]struct {
		i Interface
		x ids
	}{"tmux": {r, real}, "mock": {m, mock}} {
		if id, err := impl.i.SplitWindowOf(owner, impl.x.win, impl.x.foreignPane, "v", "/tmp", false, false); err == nil || err == ErrNotOwner {
			t.Errorf("split of another session's pane, %s: %q, %v", name, id, err)
		}
		if id, err := impl.i.SplitWindowOf(Owner{Session: "dock", ID: "id-2"}, impl.x.win, impl.x.root, "v", "/tmp", false, false); err != ErrNotOwner {
			t.Errorf("split with another ID, %s: %q, %v", name, id, err)
		}
	}
	unchanged("refused splits")

	// The same commands with the owner's ID act.
	// rename-window expands formats in a name however it is run, so the
	// name has none.
	odd := `it's; %1 %% "q" {x}`
	for name, impl := range map[string]struct {
		i Interface
		x ids
	}{"tmux": {r, real}, "mock": {m, mock}} {
		if did, err := impl.i.RenameWindowOf(owner, impl.x.win, odd); !did || err != nil {
			t.Errorf("rename, %s: %v, %v", name, did, err)
		}
		if id, err := impl.i.FindWindowByName("dock", odd); id != impl.x.win {
			t.Errorf("rename, %s: the window named %q is %q, %v; want %s", name, odd, id, err, impl.x.win)
		}
		made, err := impl.i.SplitWindowOf(owner, impl.x.win, impl.x.root, "v", "/tmp", false, false)
		if err != nil || !strings.HasPrefix(made, "%") {
			t.Fatalf("split, %s: %q, %v", name, made, err)
		}
		list, _ := impl.i.ListPanes(impl.x.win)
		if len(list) != 3 || list[1].ID != made {
			t.Errorf("split, %s: panes %v, want %s second of 3", name, list, made)
		}
		if did, err := impl.i.KillPaneOf(owner, impl.x.win, impl.x.second); !did || err != nil {
			t.Errorf("kill pane, %s: %v, %v", name, did, err)
		}
		if ok, _ := impl.i.PaneExists(impl.x.second); ok {
			t.Errorf("kill pane, %s: the pane is still there", name)
		}
		if did, err := impl.i.KillWindowOf(owner, impl.x.win); !did || err != nil {
			t.Errorf("kill window, %s: %v, %v", name, did, err)
		}
		if ok, _ := impl.i.WindowExists(impl.x.win); ok {
			t.Errorf("kill window, %s: the window is still there", name)
		}
	}
	if name := s.mustCmd("display-message", "-t", first, "-p", "#{window_name}"); name == odd {
		t.Errorf("the wrong window was renamed")
	}

	// A window option of the current window is read before the session's.
	s.mustCmd("set-option", "-w", "-t", "=dock:"+first, SessionIDOption, "id-9")
	if did, err := r.KillWindowOf(owner, first); did || err != ErrNotOwner {
		t.Errorf("with a window option: %v, %v", did, err)
	}
}

// KillSessionOf kills a session that has the owner's ID, with every window,
// and no other.
func TestIntegration_KillSessionOf(t *testing.T) {
	s := startTmux(t)
	s.newDetachedSession("dock")
	s.mustCmd("new-window", "-d", "-t", "=dock:")
	s.mustCmd("new-window", "-d", "-t", "=dock:")
	s.newDetachedSession("other")
	s.mustCmd("set-option", "-t", "=dock:", SessionIDOption, "id-1")
	r := s.realImplementation(t)

	for _, o := range []Owner{{Session: "dock", ID: "id-2"}, {Session: "dock"}, {Session: "other", ID: "id-1"}, {Session: "gone", ID: "id-1"}} {
		if err := r.KillSessionOf(o); err != ErrNotOwner {
			t.Errorf("%v: %v, want ErrNotOwner", o, err)
		}
	}
	if got := s.mustCmd("list-windows", "-a", "-F", "#{session_name}"); got != "dock\ndock\ndock\nother" {
		t.Fatalf("windows after refused kills: %q", got)
	}
	if err := r.KillSessionOf(Owner{Session: "dock", ID: "id-1"}); err != nil {
		t.Fatalf("KillSessionOf: %v", err)
	}
	if got := s.mustCmd("list-windows", "-a", "-F", "#{session_name}"); got != "other" {
		t.Errorf("windows after the kill: %q", got)
	}
}

// A pane that has its surface's stamp shows itself, and its window, to be the
// owner's when the session does not have the owner's ID. Real tmux and the
// mock give the same answers.
func TestIntegration_OwnerByStamp(t *testing.T) {
	s := startTmux(t)
	s.newDetachedSession("dock")
	s.newDetachedSession("other")
	// tmux renames a window for the program that runs in it, which would
	// show as a change in the state compared below.
	s.mustCmd("set-option", "-g", "automatic-rename", "off")
	s.mustCmd("set-option", "-t", "=dock:", SessionIDOption, "id-1")
	first := s.firstWindowID("dock")
	win := s.mustCmd("new-window", "-d", "-t", "=dock:", "-P", "-F", "#{window_id}")
	root := s.listPaneIDs(win)[0]
	second := s.split(root, "v", false)
	foreign := s.firstWindowID("other")
	foreignPane := s.listPaneIDs(foreign)[0]
	s.mustCmd("set-option", "-p", "-t", root, PaneSurfaceOption, "b1/5")
	s.mustCmd("set-option", "-p", "-t", foreignPane, PaneSurfaceOption, "b1/5")
	r := s.realImplementation(t)

	m := NewMock()
	_ = m.NewSession("dock")
	_ = m.NewSession("other")
	_ = m.SetSessionOption("dock", SessionIDOption, "id-1")
	mFirst, _ := m.FindWindowByName("dock", "")
	mWin, _ := m.NewWindow("dock", "w", "/tmp")
	mPanes, _ := m.ListPanes(mWin)
	mRoot := mPanes[0].ID
	mSecond, _ := m.SplitWindow(mRoot, "v", "/tmp", false)
	mForeign, _ := m.FindWindowByName("other", "")
	mForeignPanes, _ := m.ListPanes(mForeign)
	mForeignPane := mForeignPanes[0].ID
	_ = m.SetPaneOption(mRoot, PaneSurfaceOption, "b1/5")
	_ = m.SetPaneOption(mForeignPane, PaneSurfaceOption, "b1/5")

	state := func() string {
		return s.mustCmd("list-panes", "-a", "-F", "#{session_name} #{window_id} #{pane_id} #{window_name} #{@mark}")
	}
	before := state()
	type ids struct{ first, win, root, second, foreign, foreignPane string }
	real, mock := ids{first, win, root, second, foreign, foreignPane}, ids{mFirst, mWin, mRoot, mSecond, mForeign, mForeignPane}
	owner := func(session, id string, panes ...RecordedPane) Owner {
		return Owner{Session: session, ID: id, Panes: panes}
	}
	refused := []struct {
		name string
		run  func(Interface, ids) (bool, error)
	}{
		{"a pane without a stamp", func(i Interface, x ids) (bool, error) {
			return i.KillPaneOf(owner("dock", "id-2", RecordedPane{x.win, x.second, "b1/7"}), x.win, x.second)
		}},
		{"a pane with another stamp", func(i Interface, x ids) (bool, error) {
			return i.KillPaneOf(owner("dock", "", RecordedPane{x.win, x.root, "b1/6"}), x.win, x.root)
		}},
		{"a pane recorded in another window", func(i Interface, x ids) (bool, error) {
			return i.KillPaneOf(owner("dock", "id-2", RecordedPane{x.first, x.root, "b1/5"}), x.first, x.root)
		}},
		{"a pane of another session", func(i Interface, x ids) (bool, error) {
			return i.KillPaneOf(owner("dock", "id-2", RecordedPane{x.foreign, x.foreignPane, "b1/5"}), x.foreign, x.foreignPane)
		}},
		{"a stamped pane, asked for another pane", func(i Interface, x ids) (bool, error) {
			return i.KillPaneOf(owner("dock", "id-2", RecordedPane{x.win, x.root, "b1/5"}), x.win, x.second)
		}},
		{"a window whose recorded pane has no stamp", func(i Interface, x ids) (bool, error) {
			return i.KillWindowOf(owner("dock", "id-2", RecordedPane{x.win, x.second, "b1/5"}), x.win)
		}},
		{"a window whose recorded pane is gone", func(i Interface, x ids) (bool, error) {
			return i.KillWindowOf(owner("dock", "id-2", RecordedPane{x.win, "%99", "b1/5"}), x.win)
		}},
		{"a window with no recorded pane", func(i Interface, x ids) (bool, error) {
			return i.RenameWindowOf(owner("dock", "id-2", RecordedPane{x.win, x.root, "b1/5"}), x.first, "renamed")
		}},
		{"an option on such a window", func(i Interface, x ids) (bool, error) {
			return i.SetWindowOptionOf(owner("dock", "id-2", RecordedPane{x.win, x.root, "b1/5"}), x.first, "@mark", "1")
		}},
		{"a stamp that is not plain", func(i Interface, x ids) (bool, error) {
			return i.KillPaneOf(owner("dock", "id-2", RecordedPane{x.win, x.root, "b1/5}"}), x.win, x.root)
		}},
		{"no stamp", func(i Interface, x ids) (bool, error) {
			return i.KillPaneOf(owner("dock", "id-2", RecordedPane{x.win, x.second, ""}), x.win, x.second)
		}},
		{"a session that is gone", func(i Interface, x ids) (bool, error) {
			return i.KillPaneOf(owner("gone", "id-2", RecordedPane{x.win, x.root, "b1/5"}), x.win, x.root)
		}},
		{"another session with the pane's window ID", func(i Interface, x ids) (bool, error) {
			return i.KillWindowOf(owner("other", "id-2", RecordedPane{x.win, x.root, "b1/5"}), x.win)
		}},
	}
	for _, c := range refused {
		for name, impl := range map[string]struct {
			i Interface
			x ids
		}{"real": {r, real}, "mock": {m, mock}} {
			if ran, err := c.run(impl.i, impl.x); ran || err != ErrNotOwner {
				t.Errorf("%s, %s: ran = %v, err = %v, want ErrNotOwner", c.name, name, ran, err)
			}
		}
		if now := state(); now != before {
			t.Fatalf("%s: tmux has %q, had %q", c.name, now, before)
		}
	}

	for name, impl := range map[string]struct {
		i Interface
		x ids
	}{"real": {r, real}, "mock": {m, mock}} {
		x := impl.x
		// The session has another ID for the first owner and the record
		// has none for the second.
		o := owner("dock", "id-2", RecordedPane{x.win, x.root, "b1/5"})
		none := owner("dock", "", RecordedPane{x.win, x.root, "b1/5"})
		if ran, err := impl.i.RenameWindowOf(o, x.win, "it's; %1 \"q\""); !ran || err != nil {
			t.Errorf("%s: rename: %v, %v", name, ran, err)
		}
		if ran, err := impl.i.SetWindowOptionOf(none, x.win, "@mark", "1"); !ran || err != nil {
			t.Errorf("%s: set option: %v, %v", name, ran, err)
		}
		if got, _ := impl.i.GetWindowOption(x.win, "@mark"); got != "1" {
			t.Errorf("%s: @mark = %q", name, got)
		}
		if ran, err := impl.i.UnsetWindowOptionOf(o, x.win, "@mark"); !ran || err != nil {
			t.Errorf("%s: unset option: %v, %v", name, ran, err)
		}
		if got, _ := impl.i.GetWindowOption(x.win, "@mark"); got != "" {
			t.Errorf("%s: @mark after unset = %q", name, got)
		}
		made, err := impl.i.SplitWindowOf(none, x.win, x.root, "h", "/tmp", false, false)
		if err != nil || made == "" {
			t.Fatalf("%s: split: %q, %v", name, made, err)
		}
		if ran, err := impl.i.KillPaneOf(o, x.win, made); ran || err != ErrNotOwner {
			t.Errorf("%s: kill of the new pane before it has a stamp: %v, %v", name, ran, err)
		}
		_ = impl.i.SetPaneOption(made, PaneSurfaceOption, "b1/8")
		o.Panes = append(o.Panes, RecordedPane{x.win, made, "b1/8"})
		if ran, err := impl.i.KillPaneOf(o, x.win, made); !ran || err != nil {
			t.Errorf("%s: kill of the new pane: %v, %v", name, ran, err)
		}
		if ok, _ := impl.i.PaneExists(made); ok {
			t.Errorf("%s: the new pane still runs", name)
		}
		if ran, err := impl.i.KillWindowOf(none, x.win); !ran || err != nil {
			t.Errorf("%s: kill window: %v, %v", name, ran, err)
		}
		if ok, _ := impl.i.WindowExists(x.win); ok {
			t.Errorf("%s: the window is still there", name)
		}
		if ok, _ := impl.i.PaneExists(x.foreignPane); !ok {
			t.Errorf("%s: the other session's pane with the same stamp is gone", name)
		}
	}
	if got := s.mustCmd("list-windows", "-t", "=dock:", "-F", "#{window_id}"); got != first {
		t.Errorf("the session's windows after the kill: %q, want %q", got, first)
	}

	// A session is killed on the word of one stamped pane.
	s.mustCmd("new-window", "-d", "-t", "=dock:")
	last := s.mustCmd("new-window", "-d", "-t", "=dock:", "-P", "-F", "#{window_id} #{pane_id}")
	w, p, _ := strings.Cut(last, " ")
	if err := r.KillSessionOf(owner("dock", "id-2", RecordedPane{w, p, "b1/9"})); err != ErrNotOwner {
		t.Errorf("KillSessionOf before the pane has a stamp: %v", err)
	}
	s.mustCmd("set-option", "-p", "-t", p, PaneSurfaceOption, "b1/9")
	if err := r.KillSessionOf(owner("dock", "id-2", RecordedPane{w, p, "b1/9"})); err != nil {
		t.Errorf("KillSessionOf: %v", err)
	}
	if got := s.mustCmd("list-windows", "-a", "-F", "#{session_name}"); got != "other" {
		t.Errorf("windows after the kill: %q", got)
	}
}

// A session option reads as empty, with no error, when the server has gone.
func TestIntegration_SessionOptionWithNoServer(t *testing.T) {
	s := startTmux(t)
	s.newDetachedSession("gone")
	r := s.realImplementation(t)
	s.killServer()
	if got, err := r.GetSessionOption("gone", "@bay-test-marker"); err != nil || got != "" {
		t.Fatalf("GetSessionOption = %q, err=%v; want empty and no error", got, err)
	}
}

// drawnScreen is what a person sees on a client of a tmux server: a
// second tmux server runs the client in a pane, and that pane is read.
type drawnScreen struct {
	inner, outer *integrationServer
	client       string
}

func attachClient(t *testing.T, inner *integrationServer) *drawnScreen {
	t.Helper()
	outer := startTmux(t)
	for _, opt := range [][]string{{"status", "on"}, {"status-position", "bottom"}, {"display-time", "10000"}} {
		inner.mustCmd("set-option", "-g", opt[0], opt[1])
	}
	outer.mustCmd("new-session", "-d", "-s", "outer", "-x", "200", "-y", "20",
		"tmux -S "+inner.socketPath+" attach -t test")
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if c := inner.mustCmd("list-clients", "-F", "#{client_name}"); c != "" {
			return &drawnScreen{inner: inner, outer: outer, client: strings.Split(c, "\n")[0]}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("no client attached")
	return nil
}

// find waits until a row of the screen holds QQ…ZZ and returns what is
// between them.
func (d *drawnScreen) find(t *testing.T) string {
	t.Helper()
	var screen string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		screen = d.outer.mustCmd("capture-pane", "-p", "-t", "outer")
		if i := strings.Index(screen, "QQ"); i >= 0 {
			if j := strings.Index(screen[i:], "ZZ"); j >= 0 {
				return screen[i+2 : i+j]
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("QQ…ZZ is not on the screen:\n%s", screen)
	return ""
}

// textForTmux holds what FormatText and MessageText write: runs of # before
// other characters, formats, styles, commands, times and control and
// format characters.
const textForTmux = "a#b a##b a###b a####b #[fg=red]x ##[y #{session_name} ##{x} #(true) #T 100% %H:%M 50%% esc\x1b[31m rlo\u202e end#"

// drawnForTmux is how tmux draws textForTmux, written.
const drawnForTmux = "a#b a##b a###b a####b #[fg=red]x ##[y #{session_name} ##{x} #(true) #T 100% %H:%M 50%% esc\\u{1b}[31m rlo\\u{202e} end#"

// TestIntegration_MessageTextIsDrawnAsItIs shows a message written by
// MessageText on a client and reads it from the client's screen.
func TestIntegration_MessageTextIsDrawnAsItIs(t *testing.T) {
	s, _, _ := setupSession(t)
	d := attachClient(t, s)
	s.mustCmd("display-message", "-c", d.client, "-d", "10000", MessageText("QQ"+textForTmux+"ZZ"))
	if got := d.find(t); got != drawnForTmux {
		t.Errorf("drawn %q\n want %q", got, drawnForTmux)
	}
}

// TestIntegration_FormatTextIsDrawnAsItIs opens a popup whose title
// FormatText writes, and reads the title from the client's screen.
func TestIntegration_FormatTextIsDrawnAsItIs(t *testing.T) {
	s, _, _ := setupSession(t)
	d := attachClient(t, s)
	popup := exec.Command("tmux", "-S", s.socketPath, "display-popup", "-c", d.client,
		"-T", FormatText("QQ"+textForTmux+"ZZ"), "-w", "190", "-h", "5", "sleep 10")
	if err := popup.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = popup.Process.Kill(); _ = popup.Wait() })
	if got := d.find(t); got != drawnForTmux {
		t.Errorf("drawn %q\n want %q", got, drawnForTmux)
	}
}

// TestIntegration_StatusCommandTextIsDrawnAsItIs has a #() command in the
// status line print what FormatText writes, and reads the status line from
// the client's screen.
func TestIntegration_StatusCommandTextIsDrawnAsItIs(t *testing.T) {
	s, _, _ := setupSession(t)
	path := filepath.Join(t.TempDir(), "text")
	if err := os.WriteFile(path, []byte(FormatText("QQ"+textForTmux+"ZZ")), 0o600); err != nil {
		t.Fatal(err)
	}
	s.mustCmd("set-option", "-g", "status-interval", "1")
	s.mustCmd("set-option", "-g", "status-right-length", "190")
	s.mustCmd("set-option", "-g", "status-right", "#(cat '"+path+"')")
	d := attachClient(t, s)
	if got := d.find(t); got != drawnForTmux {
		t.Errorf("drawn %q\n want %q", got, drawnForTmux)
	}
}

// TestIntegration_WindowNameIsDrawnAsItIs gives windows names written by
// FormatText, in each way bay names a window, and reads the status line from
// the client's screen. The name read back and the mock's name agree with it.
func TestIntegration_WindowNameIsDrawnAsItIs(t *testing.T) {
	const text = "a#b a##b a###b #[fg=red]x ##[y #{session_name} #(true) #S 100% %H:%M end#"
	name := FormatText("QQ" + text + "ZZ")
	for _, way := range []string{"new", "background", "rename", "rename owned"} {
		t.Run(way, func(t *testing.T) {
			s, winID, _ := setupSession(t)
			s.mustCmd("set-option", "-g", "status-right", "")
			r := s.realImplementation(t)
			var err error
			switch way {
			case "new":
				winID, err = r.NewWindow("test", name, "")
			case "background":
				winID, err = r.NewWindowInBackground("test", name, "")
			case "rename":
				err = r.RenameWindow(winID, name)
			case "rename owned":
				s.mustCmd("set-option", "-t", "test", SessionIDOption, "id-1")
				_, err = r.RenameWindowOf(Owner{Session: "test", ID: "id-1"}, winID, name)
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := attachClient(t, s).find(t); got != text {
				t.Errorf("drawn %q\n want %q", got, text)
			}
			windows, err := r.ListWindows("test")
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range windows {
				if w.ID != winID {
					continue
				}
				if got := DrawnText(w.Name); got != "QQ"+text+"ZZ" {
					t.Errorf("read back as %q", got)
				}
				if got := storedWindowName(name); got != w.Name {
					t.Errorf("the mock stores %q, tmux %q", got, w.Name)
				}
			}
		})
	}
}

// TestIntegration_RespawnPaneSetsEnv pins the -e flag against real tmux:
// the variable must reach the respawned process, and a value containing
// a space must survive intact. That second half is the reason the launch
// path uses -e rather than prefixing the command string — with -e there
// is no shell quoting to get wrong. See docs/design/agent-accounts.md.
func TestIntegration_RespawnPaneSetsEnv(t *testing.T) {
	s, _, rootPaneID := setupSession(t)
	realTmux := s.realImplementation(t)

	dir, err := os.MkdirTemp("/tmp", "bayenv-")
	if err != nil {
		t.Fatalf("mkdir tmp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	outPath := filepath.Join(dir, "out")

	const want = "two words"
	cmd := fmt.Sprintf("printf '%%s' \"$BAY_TEST_VAR\" > %s", outPath)
	if err := realTmux.RespawnPane(rootPaneID, "/tmp", cmd, []string{"BAY_TEST_VAR=" + want}); err != nil {
		t.Fatalf("RespawnPane: %v", err)
	}

	// The respawned process writes and exits; poll briefly for the file.
	var got []byte
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got, err = os.ReadFile(outPath); err == nil && len(got) > 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if string(got) != want {
		t.Errorf("BAY_TEST_VAR in respawned pane = %q, want %q", string(got), want)
	}
}

// TestIntegration_ServerRunning pins ServerRunning to a real server: true
// while it has a session, and false, with no error, once it has gone or
// before it has started.
func TestIntegration_ServerRunning(t *testing.T) {
	s := startTmux(t)
	r := s.realImplementation(t)
	if running, err := r.ServerRunning(); err != nil || running {
		t.Fatalf("ServerRunning before start = %v, %v; want false, nil", running, err)
	}
	s.newDetachedSession("test")
	if running, err := r.ServerRunning(); err != nil || !running {
		t.Fatalf("ServerRunning with a session = %v, %v; want true, nil", running, err)
	}
	s.killServer()
	if running, err := r.ServerRunning(); err != nil || running {
		t.Fatalf("ServerRunning after kill-server = %v, %v; want false, nil", running, err)
	}
}

// TestIntegration_ServerVariable pins that a variable is read from the
// environment the server was started with, and not from the caller's.
func TestIntegration_ServerVariable(t *testing.T) {
	s := startTmux(t)
	r := s.realImplementation(t)
	if _, err := r.ServerVariable("BAY_TEST_VAR"); err == nil {
		t.Error("no error before the server started")
	}
	t.Setenv("BAY_TEST_VAR", "/a folder=1")
	s.newDetachedSession("test")
	t.Setenv("BAY_TEST_VAR", "/another")
	t.Setenv("BAY_TEST_LATER", "x")
	s.mustCmd("set-environment", "-g", "-r", "BAY_TEST_REMOVED")
	for name, want := range map[string]string{
		"BAY_TEST_VAR": "/a folder=1", "BAY_TEST_LATER": "", "BAY_TEST_REMOVED": "",
	} {
		if got, err := r.ServerVariable(name); err != nil || got != want {
			t.Errorf("ServerVariable(%s) = %q, %v; want %q", name, got, err, want)
		}
	}
}

// TestIntegration_PaneCommand pins that a pane's foreground program is
// read by its name, and that a missing pane is an error.
func TestIntegration_PaneCommand(t *testing.T) {
	s, _, pane := setupSession(t)
	r := s.realImplementation(t)
	if err := r.RespawnPane(pane, t.TempDir(), "exec sleep 60", nil); err != nil {
		t.Fatal(err)
	}
	// The pane's shell runs until it starts sleep in its place.
	var got string
	var err error
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if got, err = r.PaneCommand(pane); err == nil && got == "sleep" {
			break
		}
	}
	if err != nil || got != "sleep" {
		t.Errorf("PaneCommand = %q, %v; want sleep", got, err)
	}
	if got, err := r.PaneCommand("%9999"); err == nil {
		t.Errorf("missing pane: %q, no error", got)
	}
}

// A pane that does not exist ends the tmux command that reads the panes. The
// panes after it are read all the same.
func TestIntegration_CapturePanes(t *testing.T) {
	s, _, root := setupSession(t)
	r := s.realImplementation(t)
	show := func(pane, text string) {
		s.mustCmd("respawn-pane", "-k", "-t", pane, "printf '\\n\\n"+text+"\\n'; sleep 60")
	}
	second, third := s.split(root, "h", false), s.split(root, "v", false)
	show(root, "one")
	show(second, "two")
	show(third, "three")
	want := map[string]string{root: "one", second: "two", third: "three"}
	ids := []string{"%997", root, "%998", second, third, "%999"}
	var got map[string]string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		var err error
		if got, err = r.CapturePanes(ids, 20); err != nil {
			t.Fatal(err)
		}
		// The shell that the pane had first may have left its prompt.
		for id, text := range got {
			got[id] = text[strings.LastIndexByte(text, '\n')+1:]
		}
		if maps.Equal(got, want) {
			break
		}
	}
	if !maps.Equal(got, want) {
		t.Errorf("last lines = %q, want %q", got, want)
	}

	// More panes than one command reads.
	many := slices.Repeat([]string{root, second}, capturesPerCommand)
	if got, err := r.CapturePanes(many, 20); err != nil || !strings.HasSuffix(got[root], "one") || !strings.HasSuffix(got[second], "two") {
		t.Errorf("captures of %d panes = %q, %v", len(many), got, err)
	}
	s.killServer()
	if got, err := r.CapturePanes(ids, 20); err == nil || len(got) != 0 {
		t.Errorf("with no server: captures = %q, %v; want an error", got, err)
	}
}

// A tab's name reads as it was given, in a locale that is not UTF-8 too.
func TestIntegration_ListPaneRowsKeepsNames(t *testing.T) {
	s, winID, _ := setupSession(t)
	r := s.realImplementation(t)
	t.Setenv("LC_ALL", "C")
	for _, name := range []string{"w1.…home-…", ":agent #2", "a  b"} {
		if err := r.RenameWindow(winID, name); err != nil {
			t.Fatal(err)
		}
		rows, err := r.ListPaneRows()
		if err != nil || len(rows) != 1 {
			t.Fatalf("rows = %+v, %v", rows, err)
		}
		if rows[0].WindowName != name {
			t.Errorf("name = %q, want %q", rows[0].WindowName, name)
		}
	}
}
