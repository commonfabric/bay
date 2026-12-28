package docket

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// reportEvent is one line of an area's reports.jsonl: a report, or the
// handling of one.
type reportEvent struct {
	Event string `json:"event"` // "report" or "handled"
	ID    string `json:"id"`
}

// UnhandledReports returns how many of the area's reports have not been
// handled. An area with no reports file has none. A line that cannot be
// read, or whose event this program does not know, is left out.
func UnhandledReports(stateDir string, area Item) (int, error) {
	data, err := os.ReadFile(filepath.Join(ItemDir(stateDir, area), "reports.jsonl"))
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	reported := map[string]bool{} // each report's id, and whether it is handled
	for _, line := range bytes.Split(data, []byte("\n")) {
		var e reportEvent
		if len(bytes.TrimSpace(line)) == 0 || json.Unmarshal(line, &e) != nil || e.ID == "" {
			continue
		}
		switch handled, seen := reported[e.ID]; {
		case e.Event == "report" && !seen:
			reported[e.ID] = false
		case e.Event == "handled" && seen && !handled:
			reported[e.ID] = true
		}
	}
	n := 0
	for _, handled := range reported {
		if !handled {
			n++
		}
	}
	return n, nil
}
