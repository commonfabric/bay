package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const bothTables = `
[docket]
attend = false
[docks.loom]
agent = "codex"
[docks.labs]
agent = "codex"
[repositories.labs]
agent = "opus"
bayignore = ["target/"]
[repositories.bay]
agent = "nobody"
`

// written returns the config as Save writes it, without the empty lines.
func written(t *testing.T, c *Config) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := Save(path, c); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRepositoriesAreReadBesideDocks(t *testing.T) {
	c, err := Parse(bothTables)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"loom": "codex", "labs": "opus", "bay": "nobody"} {
		if got := c.ResolvedDockAgent(name, ""); got != want {
			t.Errorf("%s: agent %q, want %q", name, got, want)
		}
	}
	said := strings.Join(c.Validate(), "\n")
	for _, want := range []string{`"labs" is in both`, `repository "bay" references unknown agent "nobody"`} {
		if !strings.Contains(said, want) {
			t.Errorf("no %q in %q", want, said)
		}
	}
}

func TestSaveKeepsEachEntryInItsTable(t *testing.T) {
	c, err := Parse(bothTables)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Parse(written(t, c))
	if err != nil {
		t.Fatal(err)
	}
	if again.Docket.EffectiveAttend() {
		t.Error("a save lost [docket] attend")
	}
	if again.hidden["labs"].Agent != "codex" || again.Repositories["labs"].Agent != "opus" || len(again.Repositories) != 2 || len(again.Docks) != 3 {
		t.Errorf("after a save: %+v", again)
	}

	if !again.RenameDock("labs", "work") || again.hidden["work"].Agent != "codex" || again.Repositories["work"].Agent != "opus" || len(again.hidden) != 1 {
		t.Errorf("after a rename of a name in both tables: %+v", again)
	}

	c.RemoveDock("labs")
	if !c.RenameDock("bay", "tool") || c.RenameDock("bay", "x") {
		t.Error("RenameDock")
	}
	c.Docks["new"] = DockConfig{Terminal: "ghostty"}
	text := written(t, c)
	for _, want := range []string{"[repositories.tool]", "[docks.loom]", "[docks.new]"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %s in:\n%s", want, text)
		}
	}
	for _, not := range []string{"labs", ".bay]"} {
		if strings.Contains(text, not) {
			t.Errorf("%s is still in:\n%s", not, text)
		}
	}
}
