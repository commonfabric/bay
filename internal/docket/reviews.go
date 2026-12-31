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
	about  string // what the list's title line says of the round
	bay    string // the round's bay, as dock/bay
	label  Span
	age    string
	active bool // the round runs or waits for its turn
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

// formatReview returns the round's line in the list. ok is false for a round
// that ended an hour ago or more, which the list leaves out.
func formatReview(record headless.Record, now time.Time) (line reviewLine, ok bool) {
	if stamp, _ := roundTime(record); !record.Active() && (stamp.IsZero() || now.Sub(stamp) >= time.Hour) {
		return reviewLine{}, false
	}
	label, age := roundLabel(record, now)
	bay := record.Dock + "/" + record.BayID
	about := record.ID() + ", a headless round of " + bay
	return reviewLine{number: record.Number, about: about, bay: bay, label: label, age: age, active: record.Active()}, true
}

// roundTime returns the time that a round's age counts from, and the word
// that says which time it is when that is not the start or the end. The
// time is zero for a round that ended and did not record when.
func roundTime(record headless.Record) (stamp time.Time, prefix string) {
	switch {
	case record.State == headless.Waiting:
		return record.Created, ""
	case record.State == headless.Running && record.Started != nil:
		return *record.Started, ""
	case record.State == headless.Running:
		return record.Created, ""
	case record.Ended != nil:
		return *record.Ended, ""
	case record.State == headless.BrokenOff && record.Started != nil:
		return *record.Started, "started "
	case record.State == headless.BrokenOff:
		return record.Created, "created "
	}
	return time.Time{}, ""
}

// roundLabel names a round with its role, model and state, and gives its age.
func roundLabel(record headless.Record, now time.Time) (label Span, age string) {
	state, style, suffix := record.State, "", ""
	stamp, prefix := roundTime(record)
	if !record.Active() {
		style, suffix = "dim", " ago"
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
	if !stamp.IsZero() {
		age = " " + prefix + reviewDuration(max(0, now.Sub(stamp))) + suffix
	}
	return Span{id + " " + role + " " + state, style}, age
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

// reviewRows lists the newest reviews across the bays of the item or area.
func (s *Sidebar) reviewRows(item Item, bays []string, depth int) []Row {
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
		id := fmt.Sprintf("r%d", line.number)
		rows = append(rows, Row{Name: item.Name + " " + id, Title: line.about, Depth: depth + 1, Round: id,
			BayRow: bayRowOf(item, line.bay), review: line})
	}
	if more := len(lines) - maxReviewRows; more > 0 {
		rows = append(rows, Row{Depth: depth + 1, review: reviewLine{label: Span{fmt.Sprintf("and %d more", more), "dim"}}})
	}
	return rows
}

// bayRowOf names the row that shows the window of the bay, which is one of
// the item's, or is empty when none does. The desk's row shows the desk's
// own session, and an area's row its first bay.
func bayRowOf(item Item, bay string) string {
	switch {
	case item.Name == RootItem:
		return ""
	case item.Kind == "area":
		if refs := item.BayRefs(); len(refs) == 0 || refs[0] != bay {
			return ""
		}
		return item.Name
	}
	return item.Name + " " + bay
}
