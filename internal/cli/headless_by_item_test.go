package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/commonfabric/bay/internal/headless"
	"github.com/commonfabric/bay/internal/manifest"
)

func TestListRoundsByItem(t *testing.T) {
	t.Parallel()
	f := newImplementFixture(t, "implement-two")
	f.initRepository()
	agent, pane := "claude", "%fixture"
	if err := manifest.LockedUpdate(f.manifestPath(), func(m *manifest.Manifest) error {
		bay := &m.FindDock("labs").Bays[0]
		bay.Item = "old-name"
		bay.Surfaces = []manifest.Surface{{Name: "agent", Agent: &agent, Tmux: &manifest.TmuxAttrs{PaneID: pane}}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	item := filepath.Join(f.dir, "docket", "items", "new-name")
	if err := os.MkdirAll(item, 0o700); err != nil {
		t.Fatal(err)
	}
	f.write("docket/items/new-name/item.json", `{"name":"new-name","aliases":["old-name"],"status":"open","links":["example/repo#12","https://example.test/topic"]}`)

	f.finishImplement(true, "--model", "model-test")
	r := f.continueRound("r1", "r2")
	if r.Item != "old-name" || r.Lead != "claude" {
		t.Errorf("round recorded item %q and lead %q", r.Item, r.Lead)
	}

	var rows []itemRounds
	if err := json.Unmarshal([]byte(f.run(f.command("agent", "ls", "--by-item", "--json"), "", true)), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
	rows[0].Seconds = 0
	want := itemRounds{headless.Summary{
		Item: "new-name", Lead: "claude", Helpers: []headless.Helper{{Agent: "model-test", Role: "implement"}},
		Rounds: 2, Corrections: 1, Tokens: headless.Tokens{Input: 2500, CachedInput: 1800, Output: 80},
	}, []string{"example/repo#12"}}
	if !reflect.DeepEqual(rows[0], want) {
		t.Errorf("row = %+v, want %+v", rows[0], want)
	}
	f.run(f.command("agent", "ls", "--by-item"), "2.5k", true)
	f.run(f.command("agent", "ls", "--by-item", "--clones"), "none of the others can be", false)
}
