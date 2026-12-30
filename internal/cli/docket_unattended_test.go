package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
	"github.com/commonfabric/bay/internal/manifest/manifesttest"
)

func TestDocketUnattendedLeavesOutAnItemWhoseBayHasABusyAgent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("DOCKET_STATE", filepath.Join(home, "docket"))
	write := func(path, text string) {
		file := filepath.Join(home, path)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := func() (string, error) {
		var out bytes.Buffer
		cmd := newDocketUnattendedCmd()
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		cmd.SetArgs(nil)
		err := cmd.Execute()
		return out.String(), err
	}
	then := time.Now().Add(-5*time.Hour - time.Minute).Format(time.RFC3339)
	for _, name := range []string{"worked", "quiet"} {
		write("docket/items/"+name+"id/item.json", fmt.Sprintf(
			`{"id":%q,"name":%q,"kind":"goal","status":"open","level":"front","created":%q,"updated":%q}`, name+"id", name, then, then))
	}
	m := manifest.New()
	m.Docks = []manifest.Dock{{Name: "labs", Bays: []manifest.Bay{
		{ID: "b1001", Item: "worked", Type: manifest.BayTypeExternal, Path: filepath.Join(home, "one"),
			Surfaces: []manifest.Surface{{ID: 1, Name: "agent", Type: manifest.SurfaceTypeAgent, Tmux: &manifest.TmuxAttrs{WindowID: "@7", PaneID: "%9"}}}},
		{ID: "b1002", Item: "quiet", Type: manifest.BayTypeExternal, Path: filepath.Join(home, "two"),
			Surfaces: []manifest.Surface{{ID: 2, Name: "agent", Type: manifest.SurfaceTypeAgent, Tmux: &manifest.TmuxAttrs{WindowID: "@8", PaneID: "%10"}}}},
	}}}
	if err := os.MkdirAll(filepath.Dir(bayPaths().ManifestFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := manifesttest.Save(bayPaths().ManifestFile, m); err != nil {
		t.Fatal(err)
	}
	session := fmt.Sprintf(".claude/sessions/%d.json", os.Getpid())
	write(session, fmt.Sprintf(`{"pid":%d,"status":"busy","sessionId":"c1","tmux":"labs:@7.%%9"}`, os.Getpid()))
	if out, err := run(); err != nil || out != "quiet: 5h\n" {
		t.Errorf("got %q, %v", out, err)
	}
	write(session, fmt.Sprintf(`{"pid":%d,"status":"shell","sessionId":"c1","tmux":"labs:@7.%%9"}`, os.Getpid()))
	if out, err := run(); err != nil || out != "quiet: 5h\nworked: 5h\n" {
		t.Errorf("with no turn under way: %q, %v", out, err)
	}
	// Facts that cannot be read are an error, not items nobody moves.
	write("docket/items/quietid/item.json", "{")
	if out, err := run(); err == nil || strings.Contains(out, "worked: 5h") {
		t.Errorf("an item that cannot be read: %q, %v", out, err)
	}
}
