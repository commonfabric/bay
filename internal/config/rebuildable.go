package config

import (
	"fmt"
	"strings"
)

// builtinRebuildable are the folders that an install or a build makes.
var builtinRebuildable = []string{".venv", "node_modules", "__pycache__", ".pytest_cache", ".mypy_cache", ".ruff_cache"}

// Rebuildable lists the names of ignored folders that cleanup may remove
// with a bay: the built-in ones, the dock's, and, when the dock trusts its
// checkout's .bay.toml, those it names. The file is read from the dock's
// checkout and not from the bay, whose branch may have changed it.
func Rebuildable(cfg *Config, dockName, checkout string) ([]string, error) {
	names := append([]string{}, builtinRebuildable...)
	if cfg == nil {
		return names, nil
	}
	names = append(names, cfg.Docks[dockName].Rebuildable...)
	if checkout != "" && ResolveTrust(cfg, dockName) {
		repo, err := LoadRepoLocal(checkout)
		if err != nil {
			return nil, err
		}
		if repo != nil {
			names = append(names, repo.Rebuildable...)
		}
	}
	for _, name := range names {
		if name == "" || name == "." || name == ".." || name == ".git" || strings.ContainsAny(name, `/\*?[`) {
			return nil, fmt.Errorf("rebuildable: %q is not the name of a folder", name)
		}
	}
	return names, nil
}
