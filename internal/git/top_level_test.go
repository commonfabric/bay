package git

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestTopLevelNames(t *testing.T) {
	repo := t.TempDir()
	if _, err := (&Real{}).TopLevelNames(repo); err == nil {
		t.Error("a folder that is no repository gives no error")
	}
	gitOut(t, repo, "init", "-q")
	if _, err := (&Real{}).TopLevelNames(repo); err == nil {
		t.Error("a repository with no commit gives no error")
	}
	if err := os.MkdirAll(filepath.Join(repo, "src", "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"src/lib/x", "é file"} {
		if err := os.WriteFile(filepath.Join(repo, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitOut(t, repo, "add", "-A")
	gitOut(t, repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "one")
	names, err := (&Real{}).TopLevelNames(filepath.Join(repo, "src"))
	if err != nil || !slices.Equal(names, []string{"src", "é file"}) {
		t.Errorf("got %q, %v", names, err)
	}
}
