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
