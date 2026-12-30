package cli

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"runtime/debug"
	"sync/atomic"
	"testing"
)

// TestMain fails the run when a test asks for this program to start it. It
// also ends at once when it was started with a command's arguments, so that
// the test binary never runs the suite in place of a bay command, except as
// the program that a headless test starts.
func TestMain(m *testing.M) {
	runHeadlessFixture()
	runWaitingBay()
	flag.Parse()
	if flag.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "the test binary was started as a command: %q\n", flag.Args())
		os.Exit(2)
	}
	if err := os.Setenv(noMonitorAutostartEnv, "1"); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	// No test reaches the tmux server of the person who runs it. Without TMUX
	// a tmux command goes to the default socket, which is in TMUX_TMPDIR.
	sockets, err := os.MkdirTemp("", "bay-tmux-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	for name, value := range map[string]string{"TMUX": "", "TMUX_PANE": "", "TMUX_TMPDIR": sockets} {
		if err := os.Setenv(name, value); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
	}
	tellViewClosing = func(string, bool) {}
	forceCloseReading = 0
	accountFolder = func() string { return "" }
	recordMoves = false
	var asked atomic.Int32
	selfProgram = func() (string, error) {
		asked.Add(1)
		fmt.Fprintf(os.Stderr, "a test would start this program:\n%s", debug.Stack())
		return "", errors.New("a test does not start this program")
	}
	code := m.Run()
	_ = os.RemoveAll(sockets)
	if headlessHelper.dir != "" {
		_ = os.RemoveAll(headlessHelper.dir)
	}
	if asked.Load() > 0 && code == 0 {
		fmt.Fprintln(os.Stderr, "FAIL: a test would start this program")
		code = 1
	}
	os.Exit(code)
}
