package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/commonfabric/bay/internal/config"
)

func TestConfigShowIsTheTextThatBaySaves(t *testing.T) {
	cfg, err := config.Parse("[docks.labs]\nagent = \"codex\"\n[docks.loom]\nagent = \"codex\"\n[repositories.labs]\nagent = \"opus\"\n")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if shown, err := configShowString(cfg); err != nil || shown != string(saved) {
		t.Errorf("shown:\n%s\nsaved:\n%s\n%v", shown, saved, err)
	}
}
