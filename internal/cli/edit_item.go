package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/commonfabric/bay/internal/config"
	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/manifest"
)

// itemFolders returns the folders of the open bays of the docket item that
// the bay works on, the item's own bay first. A bay without an item gives its
// own folder.
func itemFolders(eng *engine.Engine, dockName, bayID string) ([]string, error) {
	m, err := eng.LoadManifest()
	if err != nil {
		return nil, err
	}
	bay := bayOfRef(m, dockName+"/"+bayID)
	if bay == nil || bay.Item == "" {
		path, err := eng.Edit(dockName, bayID)
		return []string{path}, err
	}
	items, err := loadItems()
	if err != nil {
		return nil, err
	}
	renames := docket.Renames(items)
	item := docket.Renamed(bay.Item, renames)
	var own, others []string
	for d := range m.Docks {
		for b := range m.Docks[d].Bays {
			bay := &m.Docks[d].Bays[b]
			if bay.Item == "" || bay.Path == "" || docket.Renamed(bay.Item, renames) != item {
				continue
			}
			path := config.ExpandPath(bay.Path)
			if info, err := os.Stat(path); err != nil || !info.IsDir() {
				continue
			}
			if bay.Role == "" {
				own = append(own, path)
			} else {
				others = append(others, path)
			}
		}
	}
	if len(own)+len(others) == 0 {
		return nil, fmt.Errorf("docket item %s has no worktree to edit", item)
	}
	return append(own, others...), nil
}

// runEditItem opens one editor on all the worktrees of the docket item that
// the target bay works on. A terminal editor runs in a pane of that bay.
func runEditItem(eng *engine.Engine, target, editorOverride, splitDir string) error {
	dockName, bayID, err := resolveTarget(eng, target)
	if err != nil {
		return err
	}
	folders, err := itemFolders(eng, dockName, bayID)
	if err != nil {
		return err
	}
	editorCmd, isGUI := resolveEditorWithOverride(eng.Config, editorOverride)
	if editorCmd == "" {
		return fmt.Errorf("no editor found; set [editor].command in config, or $VISUAL/$EDITOR")
	}
	if isGUI {
		if _, err := launchEditor(editorCmd, isGUI, folders); err != nil {
			return fmt.Errorf("launching editor: %w", err)
		}
		return nil
	}
	quoted := make([]string, len(folders))
	for i, folder := range folders {
		quoted[i] = shellQuote(folder)
	}
	return eng.SurfaceAdd(engine.SurfaceAddOptions{
		DockName: dockName,
		BayName:  bayID,
		Type:     manifest.SurfaceTypeEditor,
		Name:     "editor",
		Command:  editorCmd + " " + strings.Join(quoted, " "),
		SplitDir: splitDir,
	})
}
