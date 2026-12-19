package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/quota"
)

func TestBuildLiveQuotaPlan_FindsLiveAgentPanes(t *testing.T) {
	eng, _, _, dir := testNavEngine(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	claudeMain := filepath.Join(home, ".claude")
	claudeSecond := filepath.Join(home, ".claude2")
	for _, d := range []string{claudeMain, claudeSecond} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	eng.Config.Accounts = map[string]config.AccountConfig{
		"claude2": {Program: "claude", ConfigDir: "~/.claude2"},
	}

	docketDir := filepath.Join(dir, "docket")
	t.Setenv("DOCKET_STATE", docketDir)
	for name, body := range map[string]string{
		"tooling": `{"name":"tooling","kind":"area","status":"open","level":"front"}`,
		"front-1": `{"name":"front-1","kind":"goal","status":"open","level":"front","parent":"tooling"}`,
		"back-1":  `{"name":"back-1","kind":"goal","status":"open","level":"back","parent":"tooling"}`,
	} {
		itemDir := filepath.Join(docketDir, "items", name)
		if err := os.MkdirAll(itemDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(itemDir, "item.json"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := eng.BayNew(engine.BayNewOptions{Dock: "labs", Agent: "claude", Item: "front-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.BayNew(engine.BayNewOptions{Dock: "labs", Agent: "claude", Item: "back-1"}); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	store := quota.Store{Path: filepath.Join(dir, "quota.json")}
	if err := store.Save(quota.Reading{
		Program: "claude", Login: claudeMain, UsedPercent: 95,
		ResetsAt: now.Add(24 * time.Hour), ReadAt: now, Source: "request",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(quota.Reading{
		Program: "claude", Login: claudeSecond, UsedPercent: 20,
		ResetsAt: now.Add(48 * time.Hour), ReadAt: now, Source: "request",
	}); err != nil {
		t.Fatal(err)
	}

	plan, _, err := buildLiveQuotaPlan(eng, store, filepath.Join(dir, "missing-shares.json"), nil, 90, now)
	if err != nil {
		t.Fatalf("buildLiveQuotaPlan: %v", err)
	}
	if len(plan.Actions) != 2 {
		t.Fatalf("got %d actions, want 2: %+v", len(plan.Actions), plan.Actions)
	}
	if plan.Actions[0].Pane.Item != "front-1" || plan.Actions[0].Action != "migrate" || !strings.Contains(plan.Actions[0].Command, "--account claude2 --fresh") {
		t.Errorf("action[0] = %+v, want migrate front-1 to claude2 with --fresh", plan.Actions[0])
	}
	if plan.Actions[1].Pane.Item != "back-1" || plan.Actions[1].Action != "pause" {
		t.Errorf("action[1] = %+v, want pause back-1", plan.Actions[1])
	}
}
