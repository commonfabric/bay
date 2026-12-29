package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var wantBuiltinBayignore = []string{
	".venv/", "node_modules/", "__pycache__/", ".pytest_cache/", ".mypy_cache/", ".ruff_cache/",
}

func checkBayignoreBuiltins(t *testing.T) []string {
	t.Helper()
	got, err := Bayignore(nil, "dock", "")
	if err != nil {
		t.Fatalf("Bayignore: %v", err)
	}
	if !slices.Equal(got, wantBuiltinBayignore) {
		t.Fatalf("Bayignore = %q, want %q", got, wantBuiltinBayignore)
	}
	return got
}

func TestBayignore_BuiltinsAreIndependent(t *testing.T) {
	first := checkBayignoreBuiltins(t)
	for i := range first {
		first[i] = "changed/"
	}
	checkBayignoreBuiltins(t)
}

func TestBayignore_SourceOrder(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Docks["dock"] = DockConfig{Bayignore: []string{"dist/", "build/"}}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, BayignoreFilename), []byte("tmp/\n*.log"), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := Bayignore(cfg, "dock", dir)
	if err != nil {
		t.Fatalf("Bayignore: %v", err)
	}
	want := append(wantBuiltinBayignore, "dist/", "build/", "tmp/", "*.log")
	if !slices.Equal(got, want) {
		t.Fatalf("Bayignore = %q, want %q", got, want)
	}
	checkBayignoreBuiltins(t)
}

func TestBayignore_MissingFile(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Docks["dock"] = DockConfig{Bayignore: []string{"build/"}}
	got, err := Bayignore(cfg, "dock", t.TempDir())
	if err != nil {
		t.Fatalf("Bayignore: %v", err)
	}
	want := append(wantBuiltinBayignore, "build/", "")
	if !slices.Equal(got, want) {
		t.Fatalf("Bayignore = %q, want %q", got, want)
	}
}

func TestBayignore_RebuildableInDock(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Docks["dock"] = DockConfig{Rebuildable: []string{"build"}}
	_, err := Bayignore(cfg, "dock", "")
	if err == nil || !strings.Contains(err.Error(), " bayignore") {
		t.Fatalf("Bayignore error = %v, want error naming bayignore", err)
	}
}

func TestBayignore_RebuildableInRepo(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, RepoLocalFilename), []byte(`rebuildable = ["build"]`), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("trusted", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Docks["dock"] = DockConfig{TrustRepoBayToml: new(true)}
		_, err := Bayignore(cfg, "dock", dir)
		if err == nil || !strings.Contains(err.Error(), BayignoreFilename) {
			t.Fatalf("Bayignore error = %v, want error naming %s", err, BayignoreFilename)
		}
	})

	t.Run("untrusted", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.Docks["dock"] = DockConfig{TrustRepoBayToml: new(false)}
		if _, err := Bayignore(cfg, "dock", dir); err != nil {
			t.Fatalf("Bayignore: %v", err)
		}
	})
}
