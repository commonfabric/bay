package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestItemMarkedInDocket(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DOCKET_STATE", dir)
	if _, err := itemMarkedInDocket("a"); err == nil {
		t.Error("a docket that is not there was read")
	}
	put := func(name, text string) {
		p := filepath.Join(dir, "items", name, "item.json")
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put("a", `{"name":"a","status":"closed","cleanup":"wanted","aliases":["was-a"]}`)
	put("b", `{"name":"b","status":"closed","cleanup":"kept"}`)
	put("c", `{"name":"c","status":"closed"}`)
	put("d", `{"name":"d","status":"open"}`)
	for item, want := range map[string]bool{"a": true, "was-a": true, "b": true, "c": false, "d": false, "none": false} {
		if got, err := itemMarkedInDocket(item); err != nil || got != want {
			t.Errorf("%s: %v %v", item, got, err)
		}
	}
	put("e", "{")
	if _, err := itemMarkedInDocket("a"); err == nil {
		t.Error("a damaged docket was read")
	}
}
