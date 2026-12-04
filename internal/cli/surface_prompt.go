package cli

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"
)

// agentClosePrompt asks the user whether to close an agent surface.
//
// Returns true if the user typed "y" or "yes" (case-insensitive). Any other
// input — empty line, "n", "no", EOF — returns false. Reads from in, writes
// the prompt to out.
func agentClosePrompt(in io.Reader, out io.Writer, surfaceName string) bool {
	fmt.Fprintf(out, "Close agent surface %q? (y/N): ", surfaceName)
	reader := bufio.NewReader(in)
	line, err := reader.ReadString('\n')
	if err != nil && err != io.EOF {
		return false
	}
	line = strings.ToLower(strings.TrimSpace(line))
	return line == "y" || line == "yes"
}

// stdinIsTTY reports whether stdin is connected to a terminal. Used to
// suppress interactive prompts when bay is invoked from a script or pipe.
func stdinIsTTY() bool {
	return term.IsTerminal(int(os.Stdin.Fd()))
}

// confirmAgentClose decides whether to proceed with closing an agent surface.
// Returns true automatically when stdin is not a TTY (script / pipe / CI).
// Otherwise prompts the user via agentClosePrompt.
//
// Package-level var so tests can substitute a deterministic implementation
// and exercise the decline path of runSurfaceClose without depending on the
// real stdin/TTY state.
var confirmAgentClose = func(surfaceName string) bool {
	if !stdinIsTTY() {
		return true
	}
	return agentClosePrompt(os.Stdin, os.Stderr, surfaceName)
}
