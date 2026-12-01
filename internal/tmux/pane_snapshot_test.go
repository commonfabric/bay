package tmux

import (
	"os"
	"path/filepath"
	"testing"
)

// An answer that is not whole is an error, and no pane list.
func TestPaneSnapshot_MalformedOutput(t *testing.T) {
	const good = "%1\t0\tid\tlabs"
	for name, tc := range map[string]struct {
		out string
		ok  bool
	}{
		"whole":           {good, true},
		"no marker":       {"%1\t0\t\tlabs", true},
		"two markers":     {good + "\n%2\t0\tother\tlabs", false},
		"an option above": {"id\n" + good, false},
		"empty":           {"", false},
		"cut short":       {good + "\n%2\t0\tid", false},
		"no session name": {good + "\n%2\t0\tid\t", false},
		"not a pane":      {"warning\n" + good, false},
		"no pane ID":      {"\t0\tid\tlabs\n" + good, false},
	} {
		t.Run(name, func(t *testing.T) {
			snap, err := fakeTmux(t, tc.out+"\n"+snapshotEnd+"\n").PaneSnapshot()
			if (err == nil) != tc.ok || (snap != nil) != tc.ok {
				t.Errorf("snapshot = %+v, err = %v, want ok = %v", snap, err, tc.ok)
			}
		})
	}
}

func fakeTmux(t *testing.T, out string) *Real {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "out"), []byte(out), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte("#!/bin/sh\nexec cat '"+dir+"/out'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return NewReal()
}

// Output that stops early is an error, whatever the exit status.
func TestPaneSnapshot_OutputStopsEarly(t *testing.T) {
	for _, out := range []string{"", "%1\t0\tid\tlabs\n", "%1\t0\tid\tlabs\n%2\t0\tid\tlabs\n"} {
		if snap, err := fakeTmux(t, out).PaneSnapshot(); err == nil || snap != nil {
			t.Errorf("%q: snapshot = %+v, %v; want an error", out, snap, err)
		}
	}
}

func TestPaneExists_Answers(t *testing.T) {
	for out, want := range map[string]struct{ exists, ok bool }{
		"pane %1:0": {true, true},
		"pane %1:1": {false, true},
		"pane :":    {false, true},
		"":          {false, false},
		"pane %2:0": {false, false},
	} {
		got, err := fakeTmux(t, out+"\n").PaneExists("%1")
		if got != want.exists || (err == nil) != want.ok {
			t.Errorf("%q: exists = %v, err = %v", out, got, err)
		}
	}
}
