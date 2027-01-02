package docket

import (
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// UnattendedAfter is how long an item goes unattended before the lead of
// the item above is told.
const UnattendedAfter = 4 * time.Hour

// HoldDays is how many days a hold that names no item and no date counts.
const HoldDays = 7

// Mover says who moves an item next.
type Mover string

const (
	MoverNone    Mover = ""        // nobody: the item is unattended
	MoverAgent   Mover = "agent"   // an agent that is working
	MoverPerson  Mover = "person"  // the person, through an open question or trial
	MoverLead    Mover = "lead"    // the lead above, through a report that is not handled
	MoverOutside Mover = "outside" // something outside, through a hold
)

// SentReports is what is known of the reports an item sent.
type SentReports struct {
	Waiting    bool      // one that went to an open item is not handled
	Handled    time.Time // when one was last handled
	Unattended time.Time // when docket last sent one because nobody was moving the item
	Unplaced   time.Time // when docket last sent one because nobody had chosen the item's place; the fields above leave it out
}

// MoveFacts is what says who moves each item, besides the items.
type MoveFacts struct {
	Busy    map[string]bool        // the bays, as dock/bay, in which an agent or a headless round works now
	Touches map[string]Touch       // when each bay was last worked in
	Reports map[string]SentReports // by the name of the item that sent them
}

// Unattended is an open item in front that nobody moves.
type Unattended struct {
	Item  string    `json:"item"`
	Area  string    `json:"area"`  // the area that hears its reports, or RootItem
	Since time.Time `json:"since"` // when the last thing happened on it
	// Told is set when docket has already reported it and nothing has
	// happened on the item since.
	Told bool `json:"told"`
}

// Due reports whether the lead above is to be told of the item now.
func (u Unattended) Due(now time.Time) bool {
	return !u.Told && now.Sub(u.Since) >= UnattendedAfter
}

// MoverOf says who moves the item next. A bay's lifecycle state does not
// count: a session that ended can have left it.
func MoverOf(item Item, items map[string]Item, f MoveFacts, now time.Time) Mover {
	for _, ref := range item.BayRefs() {
		if f.Busy[ref] {
			return MoverAgent
		}
	}
	if len(item.OpenEntries(KindQuestion, KindTrial)) > 0 {
		return MoverPerson
	}
	if f.Reports[item.Name].Waiting {
		return MoverLead
	}
	for _, h := range item.Holds {
		if end, open := holdEnd(h, items); open || now.Before(end) {
			return MoverOutside
		}
	}
	return MoverNone
}

// holdEnd says when a hold stops counting: when the item it names closes
// or its date comes, whichever is first. A hold that names neither, or an
// item that cannot be found, counts for HoldDays. open is true while the
// hold waits for an open item and names no date.
func holdEnd(h Hold, items map[string]Item) (end time.Time, open bool) {
	waited, ok := items[Renamed(h.Item, Renames(items))]
	ok = ok && h.Item != ""
	if ok && waited.Status != "open" {
		return stamp(waited.ClosedAt), false
	}
	if day, err := time.ParseInLocation(time.DateOnly, h.Until, time.Local); err == nil {
		return day, false
	}
	if ok {
		return time.Time{}, true
	}
	return stamp(h.Added).AddDate(0, 0, HoldDays), false
}

// UnattendedItems returns the open goals in front that nobody moves,
// ordered by name. An area is left out: its lead stops when it has nothing
// to do. An item is unattended since the last of: a change to its record,
// a prompt or an agent's work in one of its bays, the end of a hold, and
// the handling of a report it sent.
func UnattendedItems(items map[string]Item, f MoveFacts, now time.Time) []Unattended {
	var out []Unattended
	for name, item := range items {
		if name == RootItem || item.Status != "open" || item.Kind == "area" || item.Level != "front" ||
			MoverOf(item, items, f, now) != MoverNone {
			continue
		}
		reports := f.Reports[name]
		changed := later(stamp(item.Created), stamp(item.Updated))
		for _, ref := range item.BayRefs() {
			changed = later(changed, later(f.Touches[ref].Person, f.Touches[ref].Agent))
		}
		for _, h := range item.Holds {
			end, _ := holdEnd(h, items)
			changed = later(changed, end)
		}
		// Handling a report starts the time again, but is not itself a
		// change of the item.
		told := !reports.Unattended.IsZero() && !changed.After(reports.Unattended)
		out = append(out, Unattended{Item: name, Area: ReportArea(items, name), Since: later(changed, reports.Handled), Told: told})
	}
	slices.SortFunc(out, func(a, b Unattended) int { return strings.Compare(a.Item, b.Item) })
	return out
}

// UnplacedAfter is how long an item is new before the lead of the item above
// is told.
const UnplacedAfter = 24 * time.Hour

// UnplacedDue returns the names, in order, of the items that have been new
// for UnplacedAfter and were not reported for it since they became new.
func UnplacedDue(items map[string]Item, reports map[string]SentReports, now time.Time) []string {
	var out []string
	for name, item := range items {
		since := stamp(item.Unplaced)
		if item.New() && !since.IsZero() && now.Sub(since) >= UnplacedAfter && reports[name].Unplaced.Before(since) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// LoadSentReports reads what became of the reports each item sent.
func LoadSentReports(stateDir string, items map[string]Item) (map[string]SentReports, error) {
	byID := map[string]Item{}
	for _, item := range items {
		if item.ID != "" {
			byID[item.ID] = item
		}
	}
	type handledKey struct{ area, item, id string }
	handled := map[handledKey]time.Time{}
	for _, area := range byID {
		lines, err := readReportLines(filepath.Join(ItemDir(stateDir, area), "reports.jsonl"))
		if err != nil {
			return nil, err
		}
		for _, e := range lines {
			if e.Event == "handled" && e.Item != "" {
				handled[handledKey{area.ID, e.Item, e.ID}] = time.Unix(e.At, 0)
			}
		}
	}
	out := map[string]SentReports{}
	for id, item := range byID {
		lines, err := readReportLines(filepath.Join(ItemDir(stateDir, item), "sent-reports.jsonl"))
		if err != nil {
			return nil, err
		}
		var r SentReports
		for _, e := range lines {
			if e.Event != "report" || e.To == "" {
				continue
			}
			if e.Unplaced {
				r.Unplaced = later(r.Unplaced, time.Unix(e.At, 0))
				continue
			}
			if e.Unattended {
				r.Unattended = later(r.Unattended, time.Unix(e.At, 0))
			}
			if at, ok := handled[handledKey{e.To, id, e.ID}]; ok {
				r.Handled = later(r.Handled, at)
			} else if byID[e.To].Status == "open" {
				r.Waiting = true
			}
		}
		out[item.Name] = r
	}
	return out, nil
}

// ReportArea is the area that hears the reports of the item name: the
// nearest open area above it, or RootItem, whose reports the desk reads.
func ReportArea(items map[string]Item, name string) string {
	seen := map[string]bool{name: true}
	for at := items[name]; at.Parent != nil && !seen[*at.Parent]; {
		at = items[*at.Parent]
		seen[at.Name] = true
		if at.Kind == "area" && at.Status == "open" && at.Name != RootItem {
			return at.Name
		}
	}
	return RootItem
}
