package backup

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/running"
	"github.com/commonfabric/bay/internal/transcript"
)

// TestStageCopiesListedConversations copies the Codex and agy conversation
// files that the newest list of what runs names, and an agy conversation's
// write-ahead file.
func TestStageCopiesListedConversations(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	codex := filepath.Join(root, ".codex", "sessions", "2026", "12", "16", "rollout-2026-12-16T10-00-00-01a2668a-87e1-70c1-a9f6-c86060800838.jsonl")
	agy := filepath.Join(root, ".gemini", "antigravity-cli", "conversations", "1fab985b-a3d9-4df5-a791-8582a97cc804.db")
	for _, p := range []string{codex, agy, agy + "-wal"} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	list := &running.List{Version: running.Version, Made: time.Now().UTC().Format(time.RFC3339), Panes: []running.Pane{
		{PaneID: "%1", Agent: &running.Agent{Program: running.Codex, File: codex}},
		{PaneID: "%2", Agent: &running.Agent{Program: running.Antigravity, File: agy}},
		{PaneID: "%3", Agent: &running.Agent{Program: running.Claude, File: filepath.Join(root, ".claude", "projects", "x", "a.jsonl")}},
	}}
	if _, err := running.Save(dataDir, list, running.Keep); err != nil {
		t.Fatal(err)
	}
	res, err := Stage(context.Background(), Source{DataDir: dataDir, Home: root})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{codex, agy, agy + "-wal"} {
		if !slices.Contains(res.Paths, want) {
			t.Errorf("the copy does not hold %s: %v", want, res.Paths)
		}
	}
	if slices.Contains(res.Paths, filepath.Join(root, ".claude", "projects", "x", "a.jsonl")) {
		t.Errorf("a Claude conversation the list names is copied through the list: %v", res.Paths)
	}
}

// A bay's conversations are the Claude folders of the logins under home and
// of each login the list names for its panes, the files the list names for
// its panes, and, for a Codex whose file is not known, the newest Codex
// conversation in its folder.
func TestConversations(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".claude2", "projects"), 0o755); err != nil {
		t.Fatal(err)
	}
	bay := manifest.Bay{ID: "b1", Path: "/w/b1"}
	dir := transcript.ClaudeDir(bay.Path)
	list := &running.List{Panes: []running.Pane{
		{Dock: "d", Bay: "b1", Surface: "a", Agent: &running.Agent{Program: running.Claude, Login: "/other/.claude", File: "/other/.claude/projects/x/c.jsonl"}},
		{Dock: "d", Bay: "b1", Surface: "s", Agent: &running.Agent{Program: running.Codex}},
		{Dock: "d", Bay: "b2", Surface: "a", Agent: &running.Agent{Program: running.Claude, Login: "/third", File: "/third/f.jsonl"}},
		{Dock: "e", Bay: "b1", Surface: "a", Agent: &running.Agent{Program: running.Antigravity, File: "/g.db"}},
		{Dock: "d", Bay: "b1", Surface: "plain"},
	}}
	got := Conversations(home, "d", bay, list)
	want := []string{
		"/other/.claude/projects/x/c.jsonl",
		filepath.Join("/other/.claude", "projects", dir),
		"",
		filepath.Join(home, ".claude2", "projects", dir),
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
	if got := Conversations(home, "d", bay, nil); !slices.Equal(got, want[3:]) {
		t.Errorf("with no list: %q", got)
	}
}
