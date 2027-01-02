package docket

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
)

// reportIDRe matches a report's number, as docket writes it.
var reportIDRe = regexp.MustCompile(`^r[1-9][0-9]*$`)

// reportEvent is one line of an area's reports.jsonl, a report or the
// handling of one, or of an item's sent-reports.jsonl, a report it sent.
type reportEvent struct {
	Event string `json:"event"` // "report" or "handled"
	ID    string `json:"id"`
	Item  string `json:"item"` // on a handled line, the id of the item that sent the report
	To    string `json:"to"`   // on a sent report, the id of the area it went to
	At    int64  `json:"at"`   // when, in seconds
	// Unattended is set on a report that docket sent because nobody was
	// moving the item.
	Unattended bool `json:"unattended"`
	// Unplaced is set on a report that docket sent because nobody had
	// chosen the item's place.
	Unplaced bool `json:"unplaced"`
}

// reportKey names a report: the id of the item that sent it, or "" for a
// report in the area's own list, and its number.
type reportKey struct{ item, id string }

// readReportLines returns the lines of a reports file that can be read. A
// missing file has none.
func readReportLines(path string) ([]reportEvent, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var events []reportEvent
	for _, line := range bytes.Split(data, []byte("\n")) {
		var e reportEvent
		if len(bytes.TrimSpace(line)) == 0 || json.Unmarshal(line, &e) != nil || !reportIDRe.MatchString(e.ID) {
			continue
		}
		events = append(events, e)
	}
	return events, nil
}

// UnhandledReports returns how many of the area's reports have not been
// handled: the reports in the area's own list, and the reports that items
// sent to it, which each item keeps in its own folder; every folder under
// items is read, including one whose item cannot be read. A missing file
// holds no reports. A line that cannot be read, or whose event this
// program does not know, is left out; so are the sent reports of a folder
// whose file cannot be read.
func UnhandledReports(stateDir string, area Item) (int, error) {
	own, err := readReportLines(filepath.Join(ItemDir(stateDir, area), "reports.jsonl"))
	if err != nil {
		return 0, err
	}
	handled := map[reportKey]bool{} // each report, and whether it is handled
	if area.ID != "" {
		folders, _ := os.ReadDir(filepath.Join(stateDir, "items"))
		for _, f := range folders {
			if !f.IsDir() {
				continue
			}
			sent, err := readReportLines(filepath.Join(stateDir, "items", f.Name(), "sent-reports.jsonl"))
			if err != nil {
				continue
			}
			for _, e := range sent {
				if e.Event == "report" && e.To == area.ID && e.Item == "" {
					handled[reportKey{f.Name(), e.ID}] = false
				}
			}
		}
	}
	// A handled line counts for a report of the area's own list only after
	// the report.
	for _, e := range own {
		k := reportKey{e.Item, e.ID}
		done, seen := handled[k]
		switch {
		case e.Event == "report" && e.Item == "" && !seen:
			handled[k] = false
		case e.Event == "handled" && seen && !done:
			handled[k] = true
		}
	}
	n := 0
	for _, done := range handled {
		if !done {
			n++
		}
	}
	return n, nil
}
