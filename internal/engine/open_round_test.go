package engine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/headless"
	"github.com/commonfabric/bay/internal/manifest"
)

func TestOpenRound(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	eng, _ := testEngine(t)
	other := t.TempDir()
	eng.Config.Agents["astra"] = config.AgentConfig{Extends: "codex", LaunchArgs: []string{"-m", "from-config"}}
	eng.Config.Accounts = map[string]config.AccountConfig{"second": {Program: "codex", ConfigDir: other}}
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	r := headless.Record{Number: 3, Program: "codex", Agent: "astra", Model: "gpt-x", Effort: "high", Login: other,
		Dock: "labs", BayID: bay.ID, State: headless.Done, ConversationID: "conv-3"}
	mock := mockOf(eng)
	from := len(mock.Calls)
	pane, opened, err := eng.OpenRound(r)
	if err != nil || !opened || pane != "codex-r3" {
		t.Fatalf("OpenRound = %q, %v, %v", pane, opened, err)
	}
	started := func() (commands []string) {
		for _, c := range mock.Calls[from:] {
			if c.Method == "RespawnPane" {
				commands = append(commands, strings.Join(c.Args, " "))
			}
		}
		return commands
	}
	_, now := eng.mustBay(t, bay.ID)
	want := "codex resume conv-3 -C " + now.Path + " -m gpt-x -c model_reasoning_effort=high"
	if got := started(); len(got) != 1 || !strings.Contains(got[0], want) || !strings.Contains(got[0], "CODEX_HOME="+other) {
		t.Fatalf("started %q, want %q", got, want)
	}
	s := now.FindSurface(pane)
	if s == nil || *s.Agent != "astra" || s.Account != "second" || s.Conversation == nil || s.Conversation.ID != "conv-3" {
		t.Fatalf("pane = %+v", s)
	}

	// A round of the same conversation goes to the pane that has it.
	r.Number = 5
	if pane, opened, err := eng.OpenRound(r); err != nil || opened || pane != "codex-r3" || len(started()) != 1 {
		t.Fatalf("again: %q, %v, %v, started %q", pane, opened, err, started())
	}

	// Recovery resumes it when no list names what ran in the pane.
	if target := eng.targetOf("labs", now, s, func(string) {}); target == nil || target.id != "conv-3" || target.login != other || target.from != FromRecord {
		t.Errorf("recovery resumes %+v", target)
	}
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	start, err := eng.startOf("labs", now, s, "%9", now.Path, m, func(string) {})
	if err != nil || !strings.Contains(start.Command, "codex resume conv-3 ") || !strings.Contains(start.Command, " -m gpt-x -c model_reasoning_effort=high") || !strings.Contains(start.Command, now.Path) {
		t.Errorf("recovery starts %+v, %v", start, err)
	}

	// Once the pane is gone the conversation is opened again.
	if err := mock.KillPane(s.Tmux.PaneID); err != nil {
		t.Fatal(err)
	}
	eng.SyncAll()
	if _, opened, err := eng.OpenRound(r); err != nil || !opened {
		t.Errorf("after the pane closed: opened %v, %v", opened, err)
	}

	// A record from before rounds had a login is under the program's own.
	r.ConversationID, r.Login = "conv-6", ""
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, opened, err := eng.OpenRound(r); err != nil || !opened {
		t.Errorf("with no login recorded: opened %v, %v", opened, err)
	}
	r.ConversationID, r.Login = "conv-7", t.TempDir()
	if _, _, err := eng.OpenRound(r); err == nil || !strings.Contains(err.Error(), "does not have") {
		t.Errorf("under a login that is not configured: %v", err)
	}
}

func TestOpenRoundWhenItsAgentEndsAtOnce(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o700); err != nil {
		t.Fatal(err)
	}
	eng, _ := testEngine(t)
	bay, err := eng.BayNew(BayNewOptions{Dock: "labs", Agent: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	mock := mockOf(eng)
	mock.OnRespawnPane = func(paneID string) {
		if err := mock.KillPane(paneID); err != nil {
			t.Error(err)
		}
	}
	r := headless.Record{Number: 3, Program: "codex", Dock: "labs", BayID: bay.ID, State: headless.Done, ConversationID: "conv-3"}
	if pane, opened, err := eng.OpenRound(r); err == nil || opened || !strings.Contains(err.Error(), "ended as soon as its pane") {
		t.Errorf("OpenRound = %q, %v, %v", pane, opened, err)
	}
}

func (e *Engine) mustBay(t *testing.T, id string) (*manifest.Dock, *manifest.Bay) {
	t.Helper()
	m, err := e.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	bay, dock, err := m.ResolveBay("labs:" + id)
	if err != nil {
		t.Fatal(err)
	}
	return dock, bay
}
