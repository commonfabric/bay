package cli

import (
	"strings"
	"testing"

	"github.com/commonfabric/bay/internal/manifest"
)

// Doctor says when cleanup cannot tell a dock's session, and only then.
func TestCheckCleanup(t *testing.T) {
	eng, mockTmux, _ := whoFixtureTmux(t)
	m, err := eng.LoadManifest()
	if err != nil {
		t.Fatal(err)
	}
	check := func(m *manifest.Manifest) (bool, string) {
		var out strings.Builder
		ok := checkCleanup(eng, m, &out)
		return ok, out.String()
	}
	if ok, out := check(m); !ok || out != "" {
		t.Errorf("nothing unclear: %v, %q", ok, out)
	}
	mockTmux.PaneSnapshotUnclear = map[string]string{"labs": "why"}
	if ok, out := check(m); ok || !strings.HasPrefix(out, "[WARN]") || !strings.Contains(out, "labs") || !strings.Contains(out, "why") {
		t.Errorf("labs unclear: %v, %q", ok, out)
	}
}

// Doctor runs the check.
func TestRunDoctor_Cleanup(t *testing.T) {
	eng, mockTmux, _ := whoFixtureTmux(t)
	dir := t.TempDir()
	for _, name := range []string{"HOME", "XDG_DATA_HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(name, dir)
	}
	mockTmux.PaneSnapshotUnclear = map[string]string{"labs": "why"}
	var out strings.Builder
	runDoctor(eng, &out)
	if !strings.Contains(out.String(), "[WARN] bay does not clean up after closed panes: dock labs") {
		t.Errorf("doctor said:\n%s", out.String())
	}
}
