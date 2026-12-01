package cli

import (
	"errors"
	"os"
	"testing"

	"github.com/commonfabric/bay/internal/docket"
)

func TestEditOpening(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	write := func(text string) func(string) error {
		return func(file string) error { return os.WriteFile(file, []byte(text), 0o600) }
	}
	keep := func(string) error { return nil }
	for name, c := range map[string]struct {
		edit       func(string) error
		ok, edited bool
	}{
		"unchanged": {keep, true, false},
		"changed":   {write("one\n\ntwo\n"), true, true},
		"empty":     {write("\n"), false, false},
		"dash":      {write("-x"), false, false},
		"failed":    {func(string) error { return errors.New("exit 1") }, false, false},
	} {
		r := editOpening(docket.StartRequest{Item: "a", Role: "review"}, "default", c.edit)
		if r.ok != c.ok || (r.file != "") != c.edited || (r.note == "") != c.ok {
			t.Errorf("%s: %+v", name, r)
		}
		if r.file != "" {
			again := editOpening(docket.StartRequest{Item: "a", Opening: r.file}, "default", keep)
			if data, _ := os.ReadFile(again.file); string(data) != "one\n\ntwo\n" {
				t.Errorf("edited again: %q", data)
			}
			os.Remove(again.file)
		}
	}
	if left, _ := os.ReadDir(os.Getenv("TMPDIR")); len(left) != 0 {
		t.Errorf("files left: %v", left)
	}
}
