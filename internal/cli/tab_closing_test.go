package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The tmux commands of a test, with or without TMUX, go to a server in a
// folder of the test run. tmux takes the default folder when TMUX_TMPDIR
// names one that does not exist.
func TestNoTestReachesTheTmuxServerOfThePerson(t *testing.T) {
	folder := os.Getenv("TMUX_TMPDIR")
	if info, err := os.Stat(folder); folder == "" || err != nil || !info.IsDir() || os.Getenv("TMUX") != "" {
		t.Fatalf("TMUX_TMPDIR is %q (%v), TMUX is %q", folder, err, os.Getenv("TMUX"))
	}
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("no tmux")
	}
	real, err := filepath.EvalSymlinks(folder)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := realTmux("display-message", "-p", "#{socket_path}"); err == nil || !strings.Contains(err.Error(), real) {
		t.Errorf("tmux answers %v, not from %s", err, real)
	}
}

// A list that does not say that it takes the sign of a close is told
// nothing.
func TestOnlyAListThatTakesClosesIsTold(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	program := t.TempDir()
	script := "#!/bin/sh\necho \"$*\" >> " + log + "\n[ \"$1\" = display-message ] && echo \"$TAKES\"\nexit 0\n"
	if err := os.WriteFile(filepath.Join(program, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", program+":"+os.Getenv("PATH"))
	for _, takes := range []string{"", "10", "10 x x", "10 10 x", "10 10 999999999", "10 11 " + strconv.Itoa(os.Getpid())} {
		t.Setenv("TAKES", takes)
		tellListClosing("labs/b1", true)
	}
	out, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "send-keys") || strings.Contains(string(out), "set-option") || strings.Count(string(out), "display-message -p") != 6 {
		t.Errorf("tmux ran:\n%s", out)
	}
}
