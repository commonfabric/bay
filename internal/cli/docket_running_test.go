package cli

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/headless"
	"github.com/commonfabric/bay/internal/running"
)

func TestDocketRunning(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	started := now.Add(-5 * time.Minute)
	list := &running.List{Host: "mac", Panes: []running.Pane{
		{PaneID: "%1", WindowName: "desk", Agent: &running.Agent{Program: "claude", Login: filepath.Join(home, ".claude"), Status: "idle", StatusAt: now.Add(-3 * time.Hour)}},
		{PaneID: "%2", WindowName: "fix-names", Dock: "labs", Bay: "b2", Item: "names", Agent: &running.Agent{Program: "claude", Login: "/elsewhere", Status: "busy", StatusAt: started}},
		{PaneID: "%3", WindowName: "fix-names", Dock: "labs", Bay: "b2", Item: "names"},
		{PaneID: "%4", WindowName: "docs", Dock: "labs", Bay: "b1", Item: "guide", Agent: &running.Agent{Program: "codex"}},
	}}
	round := func(n int, bay, item, state string) headless.Record {
		return headless.Record{Number: n, Dock: "labs", BayID: bay, Item: item, Program: "codex", State: state, Created: now.Add(-2 * time.Hour), Started: &started}
	}
	entries := runningEntries(list, []headless.Record{
		round(7, "b2", "names", headless.Running), round(8, "b2", "names", headless.Waiting),
		round(9, "b2", "names", "done"), round(10, "b9", "gone", headless.Running),
	})
	var out bytes.Buffer
	if err := printRunningEntries(&out, entries, now); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"ITEM TAB PROGRAM LOGIN COMPUTER STATE FOR",
		"gone labs/b9 r10 codex - mac running 5m",
		"guide docs codex - mac running -",
		"names fix-names claude /elsewhere mac busy 5m",
		"names fix-names r7 codex - mac running 5m",
		"names fix-names r8 codex - mac waiting 2h",
		"- desk claude ~/.claude mac idle 3h",
	}
	var got []string
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		got = append(got, strings.Join(strings.Fields(line), " "))
	}
	if g, w := strings.Join(got, "\n"), strings.Join(want, "\n"); g != w {
		t.Errorf("got:\n%s\nwant:\n%s", g, w)
	}
	data, err := json.Marshal(entries[1])
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"item":"guide","bay":"labs/b1","tab":"docs","pane":"%4","program":"codex","computer":"mac","state":"running"}`; string(data) != want {
		t.Errorf("JSON %s, want %s", data, want)
	}
	out.Reset()
	if err := printRunningEntries(&out, runningEntries(&running.List{}, nil), now); err != nil || !strings.HasPrefix(out.String(), "No agent session") {
		t.Errorf("with nothing: %q, %v", out.String(), err)
	}
}
