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
	patterns = append(patterns, cfg.Docks[dockName].Bayignore...)
	if checkout != "" && ResolveTrust(cfg, dockName) {
		data, err := os.ReadFile(filepath.Join(checkout, BayignoreFilename))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("reading %s: %w", BayignoreFilename, err)
		}
		patterns = append(patterns, strings.Split(string(data), "\n")...)
	}
	return patterns, nil
}
