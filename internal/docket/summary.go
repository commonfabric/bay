package docket

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// SummaryEvery is the least time between two starts of an area's session
// for its summary.
const SummaryEvery = 4 * time.Hour

// SummaryQuietAfter is how old a summary is before a change that only makes
// an item's State newer starts the area's session.
const SummaryQuietAfter = 24 * time.Hour

// SummaryWaitsBelow is how long an area waits for the summary that was asked
// of an area beneath it.
const SummaryWaitsBelow = time.Hour

// Summary is what docket keeps of an area's summary beside its text, which
// is a section of the area's record.
type Summary struct {
	Written   string       `json:"written"`   // when its words last changed
	Confirmed string       `json:"confirmed"` // when its writer last said that it holds
	Saw       SummaryFacts `json:"saw"`       // what its writer had read then
}

// SummaryFacts are the facts that a summary is written from. Each is kept
// under the item's id, or its name in a store that keys items by name.
type SummaryFacts struct {
	Items map[string]SeenItem `json:"items"`
}

// SeenItem is what an area's summary depends on of one open item: of the
// area, its open entries; of one of its own items, also its level and State;
// of an area directly beneath, also its summary.
type SeenItem struct {
	Name    string   `json:"name"`
	Level   string   `json:"level"`
	Entries []string `json:"entries,omitempty"` // the ids of its open questions, trials and major decisions
	State   string   `json:"state,omitempty"`   // a digest of its State, what is left and its holds
	Summary string   `json:"summary,omitempty"` // a digest of its summary
}

// The names of the parts of a summary.
const (
	partNow       = "Now"
	partDecisions = "Decisions"
)

var summaryPartRe = regexp.MustCompile(`(?m)^(For|Now|Next|Decisions):[ \t]*`)

// summaryPart returns the words of the named part of a summary.
func summaryPart(text, name string) string {
	found := summaryPartRe.FindAllStringSubmatchIndex(text, -1)
	for k, m := range found {
		if text[m[2]:m[3]] != name {
			continue
		}
		end := len(text)
		if k+1 < len(found) {
			end = found[k+1][0]
		}
		return strings.TrimSpace(text[m[1]:end])
	}
	return ""
}

// recordParts are the sections of a record that summaries use, with the
// file's time and size when they were read.
type recordParts struct {
	at             time.Time
	size           int64
	state, summary string
}

var recordCache = struct {
	sync.Mutex
	parts map[string]recordParts
}{parts: map[string]recordParts{}}

// recordPartsOf reads the State and Summary of an item's record. It reads
// the file again only when that changed.
func recordPartsOf(stateDir string, item Item) (recordParts, error) {
	path := filepath.Join(ItemDir(stateDir, item), "record.md")
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return recordParts{}, nil
	}
	if err != nil {
		return recordParts{}, err
	}
	recordCache.Lock()
	defer recordCache.Unlock()
	if p, ok := recordCache.parts[path]; ok && p.at.Equal(info.ModTime()) && p.size == info.Size() {
		return p, nil
	}
	p := recordParts{at: info.ModTime(), size: info.Size()}
	if p.state, err = recordSection(path, "State"); err != nil {
		return recordParts{}, err
	}
	if p.summary, err = recordSection(path, "Summary"); err != nil {
		return recordParts{}, err
	}
	recordCache.parts[path] = p
	return p, nil
}

func digest(texts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(texts, "\x00")))
	return hex.EncodeToString(sum[:8])
}

func itemKey(item Item) string {
	if item.ID != "" {
		return item.ID
	}
	return item.Name
}

// childrenKey is the name under which Children finds the items beneath area.
func childrenKey(area string) string {
	if area == RootItem {
		return ""
	}
	return area
}

// belowArea lists, in the tree's order, the open items of an area with no
// other area between, and the open areas directly beneath it.
func belowArea(items map[string]Item, rootOrder []string, area string) (own, areas []Item) {
	var walk func(parent string)
	walk = func(parent string) {
		for _, item := range Children(items, rootOrder, parent) {
			switch {
			case item.Status == "closed":
			case item.Kind == "area":
				areas = append(areas, item)
			default:
				own = append(own, item)
				walk(item.Name)
			}
		}
	}
	walk(childrenKey(area))
	return own, areas
}

// areasBelow lists the open areas beneath an area, at every level.
func areasBelow(items map[string]Item, rootOrder []string, area string) []Item {
	_, areas := belowArea(items, rootOrder, area)
	for _, a := range slices.Clone(areas) {
		areas = append(areas, areasBelow(items, rootOrder, a.Name)...)
	}
	return areas
}

// needsSight reports whether an entry is one that a summary can raise: a
// question, a trial or a major decision.
func needsSight(q Question) bool {
	return q.KindOf() == KindQuestion || q.KindOf() == KindTrial || q.Major()
}

// sightEntries lists the item's open entries that a summary can raise.
func sightEntries(item Item) []Question {
	var out []Question
	for _, q := range item.OpenEntries(KindQuestion, KindTrial, KindDecision) {
		if needsSight(q) {
			out = append(out, q)
		}
	}
	return out
}

// SummaryFactsOf returns the facts that the summary of an area is written
// from, as they are now.
func SummaryFactsOf(stateDir string, items map[string]Item, rootOrder []string, area string) (SummaryFacts, error) {
	facts := SummaryFacts{Items: map[string]SeenItem{}}
	add := func(item Item) *SeenItem {
		seen := SeenItem{Name: item.Name, Level: item.Level}
		for _, q := range sightEntries(item) {
			seen.Entries = append(seen.Entries, q.ID)
		}
		return &seen
	}
	facts.Items[itemKey(items[area])] = *add(items[area])
	own, areas := belowArea(items, rootOrder, area)
	for _, item := range append(own, areas...) {
		seen := add(item)
		parts, err := recordPartsOf(stateDir, item)
		if err != nil {
			return SummaryFacts{}, err
		}
		if item.Kind == "area" && item.Summary != nil {
			// The area's summary stands for the rest of what is known of it.
			seen.Entries, seen.Summary = nil, digest(parts.summary)
		} else {
			left := ""
			if item.Remaining != nil {
				left = *item.Remaining
			}
			texts := []string{parts.state, left}
			for _, h := range item.Holds {
				texts = append(texts, h.On)
			}
			seen.State = digest(texts...)
		}
		facts.Items[itemKey(item)] = *seen
	}
	return facts, nil
}

// SummaryChanges says what differs between what the writer of the area's
// summary had read and now. changes are the differences that can start the
// area's session soon; newer are the items of which only the State, what is
// left or the holds differ.
func SummaryChanges(stateDir string, items map[string]Item, rootOrder []string, area string) (changes, newer []string, err error) {
	item := items[area]
	if item.Summary == nil {
		return nil, nil, nil
	}
	now, err := SummaryFactsOf(stateDir, items, rootOrder, area)
	if err != nil {
		return nil, nil, err
	}
	byKey := map[string]Item{}
	for _, it := range items {
		byKey[itemKey(it)] = it
	}
	saw := item.Summary.Saw.Items
	for _, key := range sortedByName(now.Items) {
		is, it := now.Items[key], byKey[key]
		was, ok := saw[key]
		if !ok {
			changes = append(changes, is.Name+" is new here")
			continue
		}
		if was.Level != is.Level {
			changes = append(changes, is.Name+" is now at "+is.Level)
		}
		if is.Summary != "" && was.Summary != is.Summary {
			changes = append(changes, is.Name+" has a new summary")
			continue
		}
		for _, id := range is.Entries {
			if slices.Contains(was.Entries, id) {
				continue
			}
			q, _ := it.entry(id)
			what := "asks"
			switch {
			case q.Major():
				what = "made the major decision"
			case q.KindOf() == KindTrial:
				what = "asks for the trial"
			}
			changes = append(changes, is.Name+" "+what+" "+id)
		}
		for _, id := range was.Entries {
			if slices.Contains(is.Entries, id) {
				continue
			}
			how := "changed its weight"
			if q, ok := it.entry(id); ok && !q.Open() {
				how = "was " + q.ClosedAs()
			}
			changes = append(changes, is.Name+" "+id+" "+how)
		}
		if was.State != is.State {
			newer = append(newer, is.Name)
		}
	}
	for _, key := range sortedByName(saw) {
		if _, ok := now.Items[key]; ok {
			continue
		}
		switch it, ok := byKey[key]; {
		case !ok:
			changes = append(changes, saw[key].Name+" is gone")
		case it.Status == "closed":
			changes = append(changes, it.Name+" closed")
		default:
			changes = append(changes, it.Name+" moved away")
		}
	}
	return changes, newer, nil
}

func sortedByName(seen map[string]SeenItem) []string {
	keys := make([]string, 0, len(seen))
	for key := range seen {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if a, b := seen[keys[i]].Name, seen[keys[j]].Name; a != b {
			return a < b
		}
		return keys[i] < keys[j]
	})
	return keys
}

// changesShown is how many changes a line about a summary names.
const changesShown = 5

// ChangesText says in one line what changed since a summary was written, or
// "" when nothing did.
func ChangesText(changes, newer []string) string {
	parts := slices.Clone(changes)
	if more := len(parts) - changesShown; more > 0 {
		parts = append(parts[:changesShown], fmt.Sprintf("%d more changes", more))
	}
	if n := len(newer); n > 0 {
		names := newer
		if n > 3 {
			names = append(slices.Clone(newer[:3]), fmt.Sprintf("%d more", n-3))
		}
		parts = append(parts, "a newer State in "+list(names))
	}
	return strings.Join(parts, "; ")
}

// startsForSummary reports whether bay starts the session of an area to
// write its summary: an open area in front, beneath areas and items in front
// only, that has an open item beneath it and was not set to start none.
func startsForSummary(items map[string]Item, rootOrder []string, area Item) bool {
	if area.Kind != "area" || area.Status != "open" || area.SummaryOff {
		return false
	}
	at := area
	for range len(items) {
		if at.Level != "front" {
			return false
		}
		if at.Parent == nil {
			own, areas := belowArea(items, rootOrder, area.Name)
			return len(own)+len(areas) > 0
		}
		at = items[*at.Parent]
	}
	return false
}

// SummaryDue is an area whose session is to write its summary now.
type SummaryDue struct {
	Area string
	Why  string // what changed, or "" when it has no summary
}

// SummariesDue lists the areas whose session is to be asked for a summary
// now, the lowest in the tree first, and among those the one whose summary
// is oldest. asked is when each area's session was last asked. An area whose
// facts cannot be read is left out, and the error names it.
func SummariesDue(stateDir string, items map[string]Item, rootOrder []string, asked map[string]time.Time, now time.Time) ([]SummaryDue, error) {
	type candidate struct {
		SummaryDue
		depth     int
		confirmed time.Time
	}
	// waiting reports whether the area was asked for a summary lately that
	// it has not given.
	waiting := func(area Item) bool {
		at, ok := asked[area.Name]
		return ok && now.Sub(at) < SummaryWaitsBelow && (area.Summary == nil || stamp(area.Summary.Confirmed).Before(at))
	}
	var found []candidate
	var failed []string
	for name, area := range items {
		if !startsForSummary(items, rootOrder, area) {
			continue
		}
		if at, ok := asked[name]; ok && now.Sub(at) < SummaryEvery {
			continue
		}
		c := candidate{SummaryDue: SummaryDue{Area: name}}
		if area.Summary != nil {
			c.confirmed = stamp(area.Summary.Confirmed)
			age := now.Sub(c.confirmed)
			if age < SummaryEvery {
				continue
			}
			changes, newer, err := SummaryChanges(stateDir, items, rootOrder, name)
			if err != nil {
				failed = append(failed, name+": "+err.Error())
				continue
			}
			if len(changes) == 0 && (len(newer) == 0 || age < SummaryQuietAfter) {
				continue
			}
			c.Why = ChangesText(changes, newer)
		}
		if slices.ContainsFunc(areasBelow(items, rootOrder, name), waiting) {
			continue
		}
		if name != RootItem {
			c.depth = 1
			for at := area; at.Parent != nil; at = items[*at.Parent] {
				c.depth++
			}
		}
		found = append(found, c)
	}
	sort.Slice(found, func(i, j int) bool {
		a, b := found[i], found[j]
		switch {
		case a.depth != b.depth:
			return a.depth > b.depth
		case !a.confirmed.Equal(b.confirmed):
			return a.confirmed.Before(b.confirmed)
		}
		return a.Area < b.Area
	})
	var out []SummaryDue
	for _, c := range found {
		out = append(out, c.SummaryDue)
	}
	if len(failed) > 0 {
		sort.Strings(failed)
		return out, fmt.Errorf("whether a summary is out of date is not known: %s", strings.Join(failed, "; "))
	}
	return out, nil
}

// The most lines of a State, and the most columns of a question, that the
// text a summary is written from gives.
const (
	readStateLines = 8
	readEntryWidth = 400
)

// SummaryReading returns the text that the summary of an area is written
// from: its summary now and what changed since, the summaries of the areas
// directly beneath it, and where each of its own items stands.
func SummaryReading(stateDir string, items map[string]Item, rootOrder []string, area string) (string, error) {
	item, ok := items[area]
	if !ok {
		return "", fmt.Errorf("docket has no item named %q", area)
	}
	names := itemNames(items)
	var b strings.Builder
	say := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	say("# %s: %s", item.Name, item.Title)
	purpose, err := recordSection(filepath.Join(ItemDir(stateDir, item), "record.md"), "Purpose")
	if err != nil {
		return "", err
	}
	if purpose != "" {
		say("\nPurpose: %s", purpose)
	}
	parts, err := recordPartsOf(stateDir, item)
	if err != nil {
		return "", err
	}
	entries := func(of Item) {
		for _, q := range sightEntries(of) {
			kind := kindLabel(q.KindOf())
			if w := q.WeightOf(); w != "normal" {
				kind += ", " + w
			}
			if q.BlocksAll {
				kind += ", stops all work on its item"
			}
			say("- %s %s (%s): %s", of.Name, q.ID, kind, short(MarkPointers(q.FullText(), of, names), readEntryWidth))
		}
	}
	state := func(of Item, text string) {
		lines := strings.Split(MarkPointers(text, of, names), "\n")
		if len(lines) > readStateLines {
			lines = append(lines[:readStateLines], "...")
		}
		for k, line := range lines {
			lines[k] = short(line, 2*readEntryWidth)
		}
		say("State: %s", strings.Join(lines, "\n"))
	}

	say("\n## Its summary now")
	if item.Summary == nil {
		say("\nIt has none yet.")
	} else {
		say("\n%s", MarkPointers(parts.summary, item, names))
		changes, newer, err := SummaryChanges(stateDir, items, rootOrder, area)
		if err != nil {
			return "", err
		}
		said := "Nothing changed since it was last confirmed."
		if all := slices.Clone(changes); len(all)+len(newer) > 0 {
			if len(newer) > 0 {
				all = append(all, "a newer State in "+list(newer))
			}
			said = "Changed since: " + strings.Join(all, "; ") + "."
		}
		say("\nLast confirmed %s. %s", item.Summary.Confirmed, said)
	}
	if len(sightEntries(item)) > 0 {
		say("\n## Open on the area")
		say("")
		entries(item)
	}

	own, areas := belowArea(items, rootOrder, area)
	if len(areas) > 0 {
		say("\n## The areas directly beneath it")
	}
	for _, a := range areas {
		say("\n### %s%s: %s", a.Name, levelNote(a), a.Title)
		p, err := recordPartsOf(stateDir, a)
		if err != nil {
			return "", err
		}
		if a.Summary != nil {
			say("%s", MarkPointers(p.summary, a, names))
			continue
		}
		say("It has no summary yet.")
		if p.state != "" {
			state(a, p.state)
		}
		entries(a)
	}
	if len(own) > 0 {
		say("\n## Its own items")
	}
	for _, it := range own {
		say("\n### %s%s: %s", it.Name, levelNote(it), it.Title)
		if it.Level != "front" {
			entries(it)
			continue
		}
		p, err := recordPartsOf(stateDir, it)
		if err != nil {
			return "", err
		}
		for _, h := range it.Holds {
			say("Waits on: %s", h.On)
		}
		if it.Remaining != nil && *it.Remaining != "" {
			say("Left: %s", *it.Remaining)
		}
		if p.state != "" {
			state(it, p.state)
		}
		entries(it)
	}
	return b.String(), nil
}
