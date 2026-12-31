package cli

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBuildOfNamesAProgramByItsFile(t *testing.T) {
	dir := t.TempDir()
	one, same, two := filepath.Join(dir, "1"), filepath.Join(dir, "same"), filepath.Join(dir, "2")
	for file, text := range map[string]string{one: "a", same: "a", two: "b"} {
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if a := buildOf(one); a == "" || a != buildOf(same) || a == buildOf(two) || buildOf(filepath.Join(dir, "none")) != "" {
		t.Errorf("builds %q, %q, %q", a, buildOf(same), buildOf(two))
	}
}
