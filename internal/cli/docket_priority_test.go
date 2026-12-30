package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestDocketPriorityPrintsAnItemReadFromDocketsFolder(t *testing.T) {
	state := t.TempDir()
	t.Setenv("DOCKET_STATE", state)
	for id, text := range map[string]string{
		"aaaa": `{"id":"aaaa","name":"tooling","kind":"area","status":"open","level":"front","place":"a","parent":null,"share":20}`,
		"bbbb": `{"id":"bbbb","name":"restart","kind":"goal","status":"open","level":"front","place":"a","parent":"aaaa"}`,
	} {
		dir := filepath.Join(state, "items", id)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "item.json"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) string {
		var out bytes.Buffer
		cmd := newDocketPriorityCmd()
		cmd.SetOut(&out)
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(run("restart", "--json")), &got); err != nil {
		t.Fatal(err)
	}
	if got["item"] != "restart" || got["share"] != 20.0 || got["share_from"] != "tooling" || got["place"] != 1.0 {
		t.Errorf("%v", got)
	}
	if want, text := "restart: front\nplace: 1 of 1\nshare: 20, from tooling\nunder: tooling\n", run("restart"); text != want {
		t.Errorf("got %q, want %q", text, want)
	}
}
