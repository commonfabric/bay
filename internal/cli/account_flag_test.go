package cli

import (
	"strings"
	"testing"
)

// Each command that starts an agent takes --account; the shell pane
// command does not.
func TestAccountFlag(t *testing.T) {
	root := NewRootCmd("test")
	for _, path := range [][]string{{"new"}, {"start"}, {"spinoff"}, {"agent"}, {"surface", "new", "agent"}} {
		cmd, _, err := root.Find(path)
		if err != nil {
			t.Fatalf("bay %v: %v", path, err)
		}
		if cmd.Flags().Lookup("account") == nil {
			t.Errorf("bay %s has no --account", strings.Join(path, " "))
		}
	}
	cmd, _, err := root.Find([]string{"surface", "new", "shell"})
	if err != nil {
		t.Fatal(err)
	}
	if cmd.Flags().Lookup("account") != nil {
		t.Error("bay surface new shell has --account")
	}
}

// A headless round runs outside any pane, so it takes no account.
func TestAccountFlag_NotWithHeadless(t *testing.T) {
	root := NewRootCmd("test")
	root.SetArgs([]string{"agent", "codex", "--headless", "--account", "second", "--brief", "-"})
	root.SetIn(strings.NewReader("review this"))
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "--account cannot be used with --headless") {
		t.Errorf("err = %v", err)
	}
}
