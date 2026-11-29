package docket

import (
	"encoding/json"
	"fmt"
)

// DoctorCommand is the command the view runs to check docket's files. It
// leaves out the check that each bay exists, which is slow; the list marks
// a bay that is gone itself.
var DoctorCommand = []string{"docket", "doctor", "--files", "--json"}

// DoctorFinding is one problem docket doctor finds in docket's files.
type DoctorFinding struct {
	Subject string `json:"subject"` // the item or file the problem is in, or ""
	Problem string `json:"problem"`
	Repair  string `json:"repair"` // what would repair it, or ""
}

// Text is the finding on one line.
func (f DoctorFinding) Text() string {
	text := f.Problem
	if f.Subject != "" {
		text = f.Subject + ": " + text
	}
	if f.Repair != "" {
		text += " (repair: " + f.Repair + ")"
	}
	return text
}

// DoctorFindings returns the problems in the output of
// docket doctor --json.
func DoctorFindings(out []byte) ([]DoctorFinding, error) {
	var report struct {
		Problems []DoctorFinding `json:"problems"`
	}
	if err := json.Unmarshal(out, &report); err != nil {
		return nil, fmt.Errorf("reading docket doctor's output: %w", err)
	}
	return report.Problems, nil
}
