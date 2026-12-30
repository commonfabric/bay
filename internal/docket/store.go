// Package docket shows the items of a docket work list beside the tmux
// windows where the work on them happens.
//
// Docket keeps one directory per item under its state directory, each
// holding an item.json. A directory is named by the item's fixed id, or,
// in a store that keys items by name, by the item's name. This package
// reads those files and never writes them.
package docket

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// Item is the part of a docket item that the sidebar shows.
type Item struct {
	ID        string     `json:"id"` // the item's fixed id, or "" in a store that keys items by name
	Name      string     `json:"name"`
	Title     string     `json:"title"`
	Kind      string     `json:"kind"` // "area" or "goal"
	Parent    *string    `json:"parent"`
	Order     []string   `json:"order"`
	Place     string     `json:"place"`  // the item's place among its siblings, sorted in byte order
	Status    string     `json:"status"` // "open" or "closed"
	Level     string     `json:"level"`  // "front", "paused", "idea", "back" or "shelved"
	Work      string     `json:"work"`   // "running", "ready" or "held"
	Created   string     `json:"created"`
	Questions []Question `json:"questions"`
	Sites     []Site     `json:"sites"`
	Holds     []Hold     `json:"holds"`
	Remaining *string    `json:"remaining"` // what is left, in a line
	Share     *float64   `json:"share"`     // the part of the machine its work gets, as a weight, or nil when it has none of its own
	Outcome   *string    `json:"outcome"`   // of a closed item: "finished" or "dropped"
	Note      string     `json:"outcome_note"`
	Updated   string     `json:"updated"`
	Cleanup   string     `json:"cleanup"`   // of a closed item: "wanted" when bay is to close its bays, "kept" when not, "" when it was closed before either
	ClosedAt  string     `json:"closed_at"` // when it was closed
	ClosedBy  *ClosedBy  `json:"closed_by"` // who closed it, when docket recorded it
	Links     []string   `json:"links"`
	Repo      string     `json:"repo"`      // of an area: the repository of new worktrees on it and beneath it, or ""
	Agent     string     `json:"agent"`     // of an area: the agent of new sessions on it and beneath it, or ""
	Aliases   []string   `json:"aliases"`   // the item's old names; each still names it
	PointsTo  []Pointer  `json:"points_to"` // the entries its Purpose, State, Handoff and open entries point to

	// StartOnReport says whether a report starts the area's session; nil when
	// that was never set.
	StartOnReport *bool `json:"start_on_report"`
	// KeepRunning says that the area's session is not stopped when it has
	// nothing to do.
	KeepRunning bool `json:"keep_running"`

	// An idea or paused item is reviewed in turn. Parked is when it took
	// that level; Reviewed is its last review, or nil; Kept counts the
	// reviews that kept it; Advice is the recommendation for its next
	// review, or nil.
	Parked   string  `json:"parked"`
	Reviewed *string `json:"reviewed"`
	Kept     int     `json:"kept"`
	Advice   *Advice `json:"recommendation"`

	// Roles gives the role bay records for each of the item's bays, by
	// dock/bay. The primary bay is in it with an empty role. It is nil when
	// the bays were not read from bay's manifest.
	Roles map[string]string `json:"-"`

	// Folder is the name of the item's directory under items: its id, or
	// its name in a store that keys items by name. It is "" for an item
	// that was not read from a file.
	Folder string `json:"-"`
}

// ItemDir returns the directory of item under stateDir: its folder, or
// its name when it has no folder.
func ItemDir(stateDir string, item Item) string {
	folder := item.Folder
	if folder == "" {
		folder = item.Name
	}
	return filepath.Join(stateDir, "items", folder)
}

// Advice is the recommendation for an idea's or paused item's next
// review: the action, promote, keep or drop, and why. By is "docket" when
// docket wrote it, as it does for an idea kept twice.
type Advice struct {
	Action string `json:"action"`
	Text   string `json:"text"`
	By     string `json:"by"`
}

// ClosedBy says who closed an item.
type ClosedBy struct {
	By  string `json:"by"`  // "owner" or "agent"
	Via string `json:"via"` // "list" when the owner closed it in the list
}

// Renames maps each old name of an item to the item's name now. Docket
// keeps an item's old names when it renames the item, and refuses an old
// name to any other item.
func Renames(items map[string]Item) map[string]string {
	renames := map[string]string{}
	for name, item := range items {
		for _, old := range item.Aliases {
			if _, ok := items[old]; !ok {
				renames[old] = name
			}
		}
	}
	return renames
}

// Renamed returns a row's name with an old item name replaced by the
// item's name now. A row's name is an item's name, or an item's name, a
// space and a bay.
func Renamed(name string, renames map[string]string) string {
	item, rest, isBay := strings.Cut(name, " ")
	now, ok := renames[item]
	if !ok {
		return name
	}
	if isBay {
		return now + " " + rest
	}
	return now
}

// Hold is one thing an item's work waits on.
type Hold struct {
	On    string `json:"on"`
	Item  string `json:"item"`  // the item it waits on, or ""
	Until string `json:"until"` // the date it waits for, as 2026-12-31, or ""
	Added string `json:"added"` // when the hold was made
}

// Question is one entry an agent opened on an item for the item's owner.
// Kind says which: "" or "question", "trial", "decision" or "alert".
type Question struct {
	ID        string  `json:"id"`
	Kind      string  `json:"kind"`
	Text      string  `json:"text"`
	Because   string  `json:"because"` // on a decision, why it was made
	Item      string  `json:"item"`    // on an alert, the item that owns the fix
	Bay       string  `json:"bay"`     // the bay it came from, as dock/bay
	Added     string  `json:"added"`
	Answered  *string `json:"answered"` // when it was closed
	Answer    string  `json:"answer"`
	BlocksAll bool    `json:"blocks_all"`
	Withdrawn bool    `json:"withdrawn"`
	Dismissed bool    `json:"dismissed"`
	Reversed  bool    `json:"reversed"`
	Cleared   bool    `json:"cleared"`
	// Weight says, on a question or a decision, how much the person
	// needs to see it: "major", "minor", or "" or "normal".
	Weight string `json:"weight"`
	// Options are, on a question, the options it was asked with, and
	// OptionsChanged the date a restate changed them, or "".
	Options        []Option `json:"options"`
	OptionsChanged string   `json:"options_changed"`
	// Chosen is, on an answered question, the option the answer chose.
	Chosen *Option `json:"option"`
}

// majorPrefix begins the text of a decision that a session marked as an
// exception to a stated rule before decisions had weights.
const majorPrefix = "EXCEPTION TO A STATED RULE"

// Major reports whether the entry is a decision the person should read:
// an exception to a stated rule, a change to a design the person
// approved, or something hard to reverse.
func (q Question) Major() bool {
	return q.KindOf() == KindDecision && (q.Weight == "major" || strings.HasPrefix(strings.TrimSpace(q.Text), majorPrefix))
}

// Minor reports whether the entry is a decision that is recorded and not
// shown.
func (q Question) Minor() bool { return q.KindOf() == KindDecision && q.Weight == "minor" }

// WeightOf says how much an open question or decision needs the person:
// "major", "normal" or "minor". A weight docket does not know is normal,
// and so is the weight of any other kind of entry.
func (q Question) WeightOf() string {
	switch {
	case q.Major():
		return "major"
	case q.KindOf() != KindQuestion && q.KindOf() != KindDecision:
		return "normal"
	case q.Weight == "major" || q.Weight == "minor":
		return q.Weight
	}
	return "normal"
}

// CanWait reports whether the entry is a minor question that does not
// stop all work: one whose answer would only override a recommendation
// the work already goes on with.
func (q Question) CanWait() bool {
	return q.KindOf() == KindQuestion && q.Weight == "minor" && !q.BlocksAll
}

// The kinds of entry.
const (
	KindQuestion = "question"
	KindTrial    = "trial"
	KindDecision = "decision"
	KindAlert    = "alert"
)

// KindOf returns the entry's kind. An entry with none is a question.
func (q Question) KindOf() string {
	if q.Kind == "" {
		return KindQuestion
	}
	return q.Kind
}

// Open reports whether the entry has not been closed.
func (q Question) Open() bool { return q.Answered == nil || *q.Answered == "" }

// ClosedAs says in a word how a closed entry was closed.
func (q Question) ClosedAs() string {
	switch {
	case q.Withdrawn:
		return "withdrawn"
	case q.Dismissed:
		return "dismissed"
	case q.Reversed:
		return "reversed"
	case q.Cleared:
		return "cleared"
	case q.KindOf() == KindTrial && q.Answer == "accepted":
		return "accepted"
	}
	return "answered"
}

// FullText is the entry's text, with the reason of a decision.
func (q Question) FullText() string {
	if q.Because != "" {
		return q.Text + ", because " + q.Because
	}
	return q.Text
}

// Site is a place where work on an item happens. A site of kind "bay" has
// a ref of the form "dock/bay", such as "loom/b19".
type Site struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
}

// OpenEntries lists the item's open entries of the given kinds, in the
// order they were added.
func (i Item) OpenEntries(kinds ...string) []Question {
	var out []Question
	for _, q := range i.Questions {
		if q.Open() && slices.Contains(kinds, q.KindOf()) {
			out = append(out, q)
		}
	}
	return out
}

// OpenQuestions counts the item's unanswered questions and reports whether
// any of them holds up all work on the item.
func (i Item) OpenQuestions() (count int, blocking bool) {
	for _, q := range i.OpenEntries(KindQuestion) {
		count++
		blocking = blocking || q.BlocksAll
	}
	return count, blocking
}

// BayRefs lists the refs of the item's bay sites.
// PrimaryRole names the bay that has no role in its item.
const PrimaryRole = "primary"

// BayLabel is the name a bay's row shows: the bay's role in the item, or
// PrimaryRole for the item's primary bay. The dock and bay follow the role
// when another bay of the item has the same one. A bay whose role is not
// known is named by its dock and bay.
func (i Item) BayLabel(ref string) string {
	role, ok := i.Roles[ref]
	if !ok {
		return ref
	}
	for other, r := range i.Roles {
		if other != ref && r == role {
			return roleName(role) + " " + ref
		}
	}
	return roleName(role)
}

func roleName(role string) string {
	if role == "" {
		return PrimaryRole
	}
	return role
}

func (i Item) BayRefs() []string {
	var refs []string
	for _, s := range i.Sites {
		if s.Kind == "bay" {
			refs = append(refs, s.Ref)
		}
	}
	return refs
}

// StateDir is docket's state directory: $DOCKET_STATE, or
// ~/.local/share/docket.
func StateDir() (string, error) {
	if dir := os.Getenv("DOCKET_STATE"); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share", "docket"), nil
}

// LoadItems reads every item under stateDir. A state directory with no
// items directory holds no items. An item file that cannot be read or
// parsed is an error.
func LoadItems(stateDir string) (map[string]Item, error) {
	return (&ItemCache{}).Load(stateDir)
}

// RootItem is the name of the root of the tree. Docket stores the root as
// an item: its order is the order of the items at the top of the tree, and
// its questions are about the whole tree. It is not a row of the tree.
const RootItem = "_root"

// LoadRootOrder reads root.json, where docket keeps the order of the items
// at the top of the tree in a state directory that has no root item. A
// missing file gives no order, and so does a state directory that docket
// is moving to folders named by id, whose plan gives the places instead.
func LoadRootOrder(stateDir string) ([]string, error) {
	if _, err := os.Stat(filepath.Join(stateDir, MovePlanFile)); err == nil {
		return nil, nil
	}
	data, err := os.ReadFile(filepath.Join(stateDir, "root.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var root struct {
		Order []string `json:"order"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, fmt.Errorf("root.json: %w", err)
	}
	return root.Order, nil
}

// Children returns the items directly under parent in docket's order.
// When the parent has an order list, its items come first in that order,
// then the others by creation time and name. Otherwise the items sort by
// place in byte order, then by id; the items with no place come last, by
// creation time and name. An empty parent names the top of the tree, whose
// order list is the root item's, or rootOrder when there is no root item.
// The root item is no one's child.
func Children(items map[string]Item, rootOrder []string, parent string) []Item {
	var kids []Item
	for _, item := range items {
		if item.Name == RootItem {
			continue
		}
		if (item.Parent == nil && parent == "") || (item.Parent != nil && *item.Parent == parent) {
			kids = append(kids, item)
		}
	}
	order := items[parent].Order
	if root, ok := items[RootItem]; parent == "" && ok {
		order = root.Order
	} else if parent == "" {
		order = rootOrder
	}
	byCreation := func(a, b Item) bool {
		if a.Created != b.Created {
			return a.Created < b.Created
		}
		return a.Name < b.Name
	}
	if len(order) == 0 {
		sort.Slice(kids, func(a, b int) bool {
			ka, kb := kids[a], kids[b]
			switch {
			case (ka.Place == "") != (kb.Place == ""):
				return ka.Place != ""
			case ka.Place == "":
				return byCreation(ka, kb)
			case ka.Place != kb.Place:
				return ka.Place < kb.Place
			case ka.ID != kb.ID:
				return ka.ID < kb.ID
			}
			return byCreation(ka, kb)
		})
		return kids
	}
	rank := map[string]int{}
	for k, name := range order {
		rank[name] = k
	}
	pos := func(i Item) int {
		if r, ok := rank[i.Name]; ok {
			return r
		}
		return len(rank)
	}
	sort.Slice(kids, func(a, b int) bool {
		if pa, pb := pos(kids[a]), pos(kids[b]); pa != pb {
			return pa < pb
		}
		return byCreation(kids[a], kids[b])
	})
	return kids
}
