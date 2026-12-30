package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/commontoolsinc/bay/internal/manifest"
)

func TestFirstMatchingPattern(t *testing.T) {
	patterns := []*regexp.Regexp{
		regexp.MustCompile(`Allow.*Deny`),
		regexp.MustCompile(`Do you want to proceed`),
	}

	if got := firstMatchingPattern("...\nDo you want to proceed?\n", patterns); got != "Do you want to proceed" {
		t.Errorf("expected the proceed pattern, got %q", got)
	}
	if got := firstMatchingPattern("just some build output\n$ ", patterns); got != "" {
		t.Errorf("expected no match, got %q", got)
	}
	if got := firstMatchingPattern("anything", nil); got != "" {
		t.Errorf("expected no match with no patterns, got %q", got)
	}
}

func TestSampleFilenameSafe(t *testing.T) {
	cases := map[string]string{
		"b2":                "b2",
		"b1.auth-fix":       "b1.auth-fix",
		"weird/bay:name #1": "weird-bay-name-1",
		"":                  "unknown",
		"///":               "unknown",
		"--x--":             "x",
	}
	for in, want := range cases {
		if got := sampleFilenameSafe(in); got != want {
			t.Errorf("sampleFilenameSafe(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWriteWaitingSample(t *testing.T) {
	dir := t.TempDir()
	agent := manifest.SurfaceTypeAgent
	content := "Some agent output\nApprove this plan? (yes/no)" // no trailing newline

	path, err := writeWaitingSample(dir, content, sampleMeta{
		pane:     "%7",
		dockName: "labs",
		bay:      &manifest.Bay{ID: "b2", Name: "auth"},
		surface:  &manifest.Surface{Name: "claude", Type: agent},
	})
	if err != nil {
		t.Fatalf("writeWaitingSample: %v", err)
	}

	if got := filepath.Dir(path); got != filepath.Join(dir, "waiting-samples") {
		t.Errorf("sample written to %q, want under waiting-samples", got)
	}
	if !strings.HasSuffix(path, "-b2.auth.txt") {
		t.Errorf("filename %q should end with the sanitized bay label", filepath.Base(path))
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading sample: %v", err)
	}
	s := string(data)
	for _, want := range []string{
		"# bay:      b2.auth (dock: labs)",
		"# surface:  claude (type: agent, monitored: true)",
		"# pane:     %7",
		"Approve this plan? (yes/no)",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("sample missing %q\n---\n%s", want, s)
		}
	}
	// The raw capture must end with a newline even though content didn't.
	if !strings.HasSuffix(s, "\n") {
		t.Error("sample should end with a newline")
	}
}

func TestWriteWaitingSample_UnknownSurface(t *testing.T) {
	dir := t.TempDir()
	path, err := writeWaitingSample(dir, "prompt text", sampleMeta{pane: "%1"})
	if err != nil {
		t.Fatalf("writeWaitingSample: %v", err)
	}
	data, _ := os.ReadFile(path)
	s := string(data)
	if !strings.Contains(s, "# surface:  unknown") {
		t.Errorf("expected unknown-surface header, got\n%s", s)
	}
	if !strings.HasSuffix(path, "-unknown.txt") {
		t.Errorf("unlabeled bay should fall back to 'unknown' filename, got %q", filepath.Base(path))
	}
}
