package docket

import (
	"sort"
	"time"
)

// The levels of an idea and of paused work. Their items are kept out of
// the list's front level and reviewed in turn, a few at a time, on their
// area's status page.
const (
	LevelIdea   = "idea"
	LevelPaused = "paused"
)

// KindReview is the kind of a status page's entry that offers an idea or
// paused item for review.
const KindReview = "review"

// FrontLimit is how many open front goals an area holds before its row is
// marked as over its limit.
const FrontLimit = 7

// ReviewDays is how long after a review an idea or paused item is due for
// review again.
const ReviewDays = 28

// MaxReviewed is how many due items an area's status page offers for
// review at a time.
const MaxReviewed = 3

// InReview reports whether the item is an open idea or paused item, which
// is reviewed in turn.
func (it Item) InReview() bool {
	return it.Status == "open" && (it.Level == LevelIdea || it.Level == LevelPaused)
}

// Due reports whether a parked item is due for review: it was never
// reviewed, or its last review is ReviewDays old.
func (it Item) Due(now time.Time) bool {
	if it.Reviewed == nil {
		return true
	}
	at, err := time.Parse(time.RFC3339, *it.Reviewed)
	return err != nil || now.Sub(at) >= ReviewDays*24*time.Hour
}

// reviewedSince is when the item was last reviewed, or else when it became
// an idea or paused, or else when it was made.
func (it Item) reviewedSince() string {
	switch {
	case it.Reviewed != nil:
		return *it.Reviewed
	case it.Parked != "":
		return it.Parked
	}
	return it.Created
}

// NearestArea returns the nearest area above the item, or "" when there
// is none.
func NearestArea(items map[string]Item, name string) string {
	seen := map[string]bool{name: true}
	for p := items[name].Parent; p != nil && *p != "" && !seen[*p]; p = items[*p].Parent {
		seen[*p] = true
		parent, ok := items[*p]
		if !ok {
			return ""
		}
		if parent.Kind == "area" {
			return parent.Name
		}
	}
	return ""
}

// AreaLoad counts an area's open goals: the front goals directly beneath
// it, and, of the goals whose nearest area it is, the ideas, the paused
// items, how many of those are due for review, and how many are built and
// wait for the area to review and merge them.
type AreaLoad struct {
	Front, Ideas, Paused, Due, Review int
}

// Over reports whether the area holds more front goals than FrontLimit.
func (l AreaLoad) Over() bool { return l.Front > FrontLimit }

// ReviewState is the lifecycle state of a bay whose work is built and
// waits for its area to review and merge it.
const ReviewState = "review"

// AreaLoads counts each area's open goals, by area name.
func AreaLoads(items map[string]Item, f Facts, now time.Time) map[string]AreaLoad {
	loads := map[string]AreaLoad{}
	for name, it := range items {
		if it.Status != "open" || it.Kind == "area" || name == RootItem {
			continue
		}
		area := NearestArea(items, name)
		if area == "" {
			continue
		}
		l := loads[area]
		switch it.Level {
		case "front", "":
			if it.Parent != nil && *it.Parent == area {
				l.Front++
			}
		case LevelIdea:
			l.Ideas++
		case LevelPaused:
			l.Paused++
		}
		if it.InReview() && it.Due(now) {
			l.Due++
		}
		if waitsToLand(it, f) {
			l.Review++
		}
		loads[area] = l
	}
	return loads
}

// waitsToLand reports whether the item's work is built and waits for its
// area: its primary bay, the first of its bays that exists, is in
// ReviewState.
func waitsToLand(it Item, f Facts) bool {
	for _, ref := range it.BayRefs() {
		if !f.Missing[ref] {
			return f.States[ref] == ReviewState
		}
	}
	return false
}

// WaitingToLand returns the names of the open goals whose nearest area is
// area and whose work is built and waits for it, sorted.
func WaitingToLand(items map[string]Item, f Facts, area string) []string {
	var names []string
	for name, it := range items {
		if it.Status == "open" && it.Kind != "area" && waitsToLand(it, f) && NearestArea(items, name) == area {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

// DueForReview returns the area's ideas and paused items that are due for
// review, the one reviewed longest ago first.
func DueForReview(items map[string]Item, area string, now time.Time) []Item {
	var due []Item
	for name, it := range items {
		if it.InReview() && it.Due(now) && NearestArea(items, name) == area {
			due = append(due, it)
		}
	}
	sort.Slice(due, func(i, j int) bool {
		a, b := due[i].reviewedSince(), due[j].reviewedSince()
		if a != b {
			return a < b
		}
		return due[i].Name < due[j].Name
	})
	return due
}
