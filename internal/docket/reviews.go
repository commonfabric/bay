package docket

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/commonfabric/bay/internal/headless"
)

const maxReviewRows = 5

type reviewLine struct {
	number int
	label  Span
	age    string
}

// RefreshReviews reads the reviews beside the bay manifest and reports
// whether the list's review lines changed. A read error clears the lines.
func (s *Sidebar) RefreshReviews(manifestPath string) bool {
	records, err := headless.NewStore(manifestPath).List("", "")
	if err != nil {
		records = nil
	}
	return s.setReviews(records, time.Now())
}

func (s *Sidebar) setReviews(records []headless.Record, now time.Time) bool {
	byBay := make(map[string][]reviewLine)
	for _, record := range records {
		if record.Dock == "" || record.BayID == "" {
			continue
		}
		if line, ok := formatReview(record, now); ok {
			ref := record.Dock + "/" + record.BayID
			byBay[ref] = append(byBay[ref], line)
		}
	}
	if maps.EqualFunc(s.reviews, byBay, slices.Equal) {
		return false
	}
	s.reviews = byBay
	s.rebuild()
	return true
}

func formatReview(record headless.Record, now time.Time) (reviewLine, bool) {
	state, style := record.State, ""
	stamp, prefix, suffix := record.Created, "", ""
	switch state {
	case headless.Waiting:
	case headless.Running:
		if record.Started != nil {
			stamp = *record.Started
		}
	default:
		style, suffix = "dim", " ago"
		if record.Ended != nil {
			stamp = *record.Ended
		} else if state == headless.BrokenOff {
			prefix = "created "
			if record.Started != nil {
				stamp, prefix = *record.Started, "started "
			}
		} else {
			return reviewLine{}, false
		}
		if stamp.IsZero() || now.Sub(stamp) >= time.Hour {
			return reviewLine{}, false
		}
		if state == headless.BrokenOff {
			state = "broken off"
		}
		if record.State == headless.Failed || record.State == headless.BrokenOff {
			style = "blocking"
		}
	}
	id := record.ID()
	if record.Name != "" {
		id += " " + record.Name
	}
	role := record.RoundRole()
	if model := record.ModelLabel(); model != "" {
		role += " " + model
	}
	line := reviewLine{number: record.Number, label: Span{id + " " + role + " " + state, style}}
	if !stamp.IsZero() {
		line.age = " " + prefix + reviewDuration(max(0, now.Sub(stamp))) + suffix
	}
	return line, true
}

func reviewDuration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", d/time.Second)
	case d < time.Hour:
		return fmt.Sprintf("%dm", d/time.Minute)
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", d/time.Hour)
	default:
		return fmt.Sprintf("%dd", d/(24*time.Hour))
	}
}

// reviewRows lists the newest reviews across the item's bays.
func (s *Sidebar) reviewRows(bays []string, depth int) []Row {
	if len(s.reviews) == 0 {
		return nil
	}
	var lines []reviewLine
	for _, ref := range bays {
		lines = append(lines, s.reviews[ref]...)
	}
	slices.SortFunc(lines, func(a, b reviewLine) int { return cmp.Compare(b.number, a.number) })
	var rows []Row
	for _, line := range lines[:min(len(lines), maxReviewRows)] {
		rows = append(rows, Row{Depth: depth + 1, review: line})
	}
	if more := len(lines) - maxReviewRows; more > 0 {
		rows = append(rows, Row{Depth: depth + 1, review: reviewLine{label: Span{fmt.Sprintf("and %d more", more), "dim"}}})
	}
	return rows
}
