package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// BayignoreFilename is the file in a dock's checkout whose patterns name
// what git ignores and may be deleted with a bay.
const BayignoreFilename = ".bayignore"

// builtinBayignore are the folders that an install or a build makes.
var builtinBayignore = []string{".venv/", "node_modules/", "__pycache__/", ".pytest_cache/", ".mypy_cache/", ".ruff_cache/"}

// Bayignore lists the patterns, in gitignore's syntax, of the ignored
// files that cleanup may remove with a bay: the built-in ones, the dock's,
// and, when the dock trusts its checkout's files, the lines of the
// checkout's .bayignore. The file is read from the dock's checkout and not
// from the bay, whose branch may have changed it.
func Bayignore(cfg *Config, dockName, checkout string) ([]string, error) {
	patterns := append([]string{}, builtinBayignore...)
	if cfg == nil {
		return patterns, nil
	}
	dock := cfg.Docks[dockName]
	if len(dock.Rebuildable) > 0 {
		return nil, replaced("rebuildable in bay's config", "bayignore")
	}
	patterns = append(patterns, dock.Bayignore...)
	if checkout != "" && ResolveTrust(cfg, dockName) {
		repo, err := LoadRepoLocal(checkout)
		if err != nil {
			return nil, err
		}
		if repo != nil && len(repo.Rebuildable) > 0 {
			return nil, replaced("rebuildable in "+RepoLocalFilename, BayignoreFilename)
		}
		data, err := os.ReadFile(filepath.Join(checkout, BayignoreFilename))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("reading %s: %w", BayignoreFilename, err)
		}
		patterns = append(patterns, strings.Split(string(data), "\n")...)
	}
	return patterns, nil
}

// replaced is the error for a list of folder names in a key that patterns
// replaced.
func replaced(key, by string) error {
	return fmt.Errorf("%s is replaced by patterns in %s: write each folder name as name/", key, by)
}
