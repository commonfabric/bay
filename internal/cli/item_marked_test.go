package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestItemOpenInDocketAndStillClosed(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DOCKET_STATE", filepath.Join(dir, "none"))
	if err := itemOpenInDocket("a", ""); err != nil {
		t.Error("with no docket:", err)
	}
	t.Setenv("DOCKET_STATE", dir)
	for name, text := range map[string]string{
		"a": `{"name":"a","status":"closed","aliases":["was-a"]}`,
		"b": `{"name":"b","status":"open","aliases":["was-b"]}`,
	} {
		p := filepath.Join(dir, "items", name, "item.json")
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		item, current string
		ok            bool
	}{{"a", "", false}, {"was-a", "", false}, {"a", "b", false}, {"a", "was-a", true}, {"was-a", "a", true},
		{"b", "", true}, {"was-b", "a", true}, {"none", "", true}} {
		err := itemOpenInDocket(c.item, c.current)
		if (err == nil) != c.ok || err != nil && !strings.Contains(err.Error(), "docket reopen a") {
			t.Errorf("%+v: %v", c, err)
		}
	}
	for _, c := range []struct {
		row, named string
		ok         bool
	}{{"a", "a", true}, {"a", "was-a", true}, {"was-a", "a", true}, {"a", "b", false}, {"a", "was-b", false}, {"a", "", false}, {"b", "b", false}} {
		if err := stillClosed(c.row, c.named); (err == nil) != c.ok {
			t.Errorf("%+v: %v", c, err)
		}
	}
}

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
	for item, want := range map[string]bool{"a": true, "was-a": true, "b": true, "c": false, "d": false, "none": true} {
		if got, err := itemMarkedInDocket(item); err != nil || got != want {
			t.Errorf("%s: %v %v", item, got, err)
		}
	}
	put("e", "{")
	if _, err := itemMarkedInDocket("a"); err == nil {
		t.Error("a damaged docket was read")
	}
}
