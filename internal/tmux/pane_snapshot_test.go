package tmux

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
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
		"half a line":     {"1\t0\tid\tlabs\n" + good, false},
		"too many values": {"a\nb\nc\nd\n" + good, false},
		"only values":     {"a", false},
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

// A session whose own marker cannot be told is unclear, and no other one is.
func TestPaneSnapshot_Unclear(t *testing.T) {
	const panes = "%1\t0\tid\tlabs\n%2\t0\tid\tlabs\n%3\t0\tx\tother\n%4\t0\t\tnone"
	for name, tc := range map[string]struct {
		out     string
		unclear []string
	}{
		"nothing above":             {panes, nil},
		"a value nobody shows":      {"y\n" + panes, nil},
		"for a session with none":   {"g\n" + strings.Replace(panes, "\t\tnone", "\tg\tnone", 1), []string{"none"}},
		"the same as a session's":   {"id\n" + panes, []string{"labs"}},
		"three values":              {"id\nx\ny\n" + panes, []string{"labs", "other"}},
		"a pane of another session": {panes + "\n%5\t0\ty\tother", []string{"other"}},
		"the first pane of one":     {"%9\t0\ty\tlabs\n" + panes, []string{"labs"}},
	} {
		t.Run(name, func(t *testing.T) {
			snap, err := fakeTmux(t, tc.out+"\n"+snapshotEnd+"\n").PaneSnapshot()
			if err != nil {
				t.Fatal(err)
			}
			if len(snap.Unclear) != len(tc.unclear) {
				t.Errorf("unclear = %v, want %v", snap.Unclear, tc.unclear)
			}
			want := map[string]string{"labs": "id", "other": "x", "none": ""}
			for _, session := range tc.unclear {
				want[session] = ""
				if snap.Unclear[session] == "" {
					t.Errorf("%s is not unclear", session)
				}
			}
			if !maps.Equal(snap.Markers, want) {
				t.Errorf("markers = %v, want %v", snap.Markers, want)
			}
			if !snap.Live["%1"] || !snap.Live["%4"] {
				t.Errorf("live = %v", snap.Live)
			}
		})
	}
}
