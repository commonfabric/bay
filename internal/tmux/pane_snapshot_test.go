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
		"empty":           {"", false},
		"cut short":       {good + "\n%2\t0\tid", false},
		"no session name": {good + "\n%2\t0\tid\t", false},
		"not a pane":      {"warning\n" + good, false},
		"no pane ID":      {"\t0\tid\tlabs\n" + good, false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "out"), []byte(tc.out+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte("#!/bin/sh\nexec cat '"+dir+"/out'\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			snap, err := NewReal().PaneSnapshot()
			if (err == nil) != tc.ok || (snap != nil) != tc.ok {
				t.Errorf("snapshot = %+v, err = %v, want ok = %v", snap, err, tc.ok)
			}
		})
	}
}
