// Package docketwrite writes new items into docket's store: the folder that
// holds one folder per work item. It keeps the rules of the docket program,
// which writes the same files: its lock, its item fields, and its order of
// siblings.
//
// These functions of docket's bin/docket have a counterpart here, and a
// change to one needs the same change in the other: create, new_item, new_id,
// slug, free_name, capture_parent, Store.save, Store.write_record,
// write_atomic, spread_places and warn_over_limit.
package docketwrite

import (
	"cmp"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/commonfabric/bay/internal/docket"
)

// Inbox is the area for items that have no other place. Create makes it when
// it is missing.
const Inbox = "inbox"

// NewItem is an item to make.
type NewItem struct {
	Text string // what the work is; its first line becomes the title, and all of it the Purpose
	// Untitled makes an item with no Purpose, named untitled-1 or the first
	// such name that no item has or had. Text is empty.
	Untitled bool
	Name     string // the item's name, or "" for one made from the text
	Parent   string // the name, old name or id of the item above, or "" for the top of the tree
	Area     bool   // an ongoing item, which holds others
	Idea     bool   // an idea and not front work
	Bay      string // the bay the item was made in, as dock/bay, or ""
}

// Created is what Create made.
type Created struct {
	Name   string
	Parent string // the parent's name now, or "" at the top of the tree
	// Front is the number of open front items directly beneath the parent
	// when that is over docket.FrontLimit, and otherwise 0. Oldest names the ones
	// changed longest ago.
	Front  int
	Oldest []string
}

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// Create writes the item and returns its name. When it returns an error, the
// item was not made. The root item and the inbox may have been, when they were
// missing.
func Create(stateDir string, n NewItem) (Created, error) {
	n.Text = strings.TrimSpace(n.Text)
	switch {
	case n.Text == "" && !n.Untitled:
		return Created{}, errors.New("say what the work is")
	case n.Name != "" && !nameRe.MatchString(n.Name):
		return Created{}, fmt.Errorf("the name %q must be lowercase letters, digits and hyphens", n.Name)
	case n.Area && n.Idea:
		return Created{}, errors.New("an area is not an idea")
	}
	var made Created
	err := withLock(stateDir, func() (err error) {
		made, err = store{dir: stateDir, now: time.Now()}.create(n)
		return err
	})
	return made, err
}

// FindParent returns the open item that ref names by its name, an old name
// or its id.
func FindParent(items map[string]docket.Item, ref string) (docket.Item, error) {
	item, ok := items[docket.Renamed(ref, docket.Renames(items))]
	if !ok {
		for _, it := range items {
			if it.ID != "" && it.ID == ref {
				item, ok = it, true
			}
		}
	}
	switch {
	case !ok:
		return docket.Item{}, fmt.Errorf("docket has no item %q", ref)
	case item.Status == "closed":
		return docket.Item{}, fmt.Errorf("docket item %s is closed; reopen it first: docket reopen %s", item.Name, item.Name)
	}
	return item, nil
}

// store is docket's store while its lock is held.
type store struct {
	dir string
	now time.Time
}

func (s store) create(n NewItem) (Created, error) {
	items, err := s.load()
	if err != nil {
		return Created{}, err
	}
	if n.Name != "" {
		if err := checkFree(items, n.Name); err != nil {
			return Created{}, err
		}
	}
	makeInbox := false
	var parent docket.Item
	if n.Parent != "" && n.Parent != docket.RootItem {
		parent, err = FindParent(items, n.Parent)
		_, renamed := docket.Renames(items)[Inbox]
		makeInbox = err != nil && n.Parent == Inbox && items[Inbox].Name == "" && !renamed
		if err != nil && !makeInbox {
			return Created{}, err
		}
	}
	if n.Idea && !makeInbox && parent.Kind != "area" && docket.NearestArea(items, parent.Name) == "" {
		return Created{}, errors.New("an idea is reviewed on its area's page, so it needs a place under an area")
	}

	if _, ok := items[docket.RootItem]; !ok {
		root := s.fields(docket.RootItem, docket.RootItem, "The whole tree", "area", nil)
		if err := s.writeItem(root); err != nil {
			return Created{}, err
		}
	}
	if makeInbox {
		inbox := NewItem{Text: "Captured, not yet filed", Name: Inbox, Area: true, Bay: n.Bay}
		if err := s.add(items, inbox, docket.Item{}, ""); err != nil {
			return Created{}, err
		}
		if items, err = s.load(); err != nil {
			return Created{}, err
		}
		parent = items[Inbox]
	}
	purpose := n.Text
	if n.Untitled {
		n.Text, purpose = "Untitled", ""
		for k := 1; n.Name == ""; k++ {
			if name := fmt.Sprintf("untitled-%d", k); checkFree(items, name) == nil {
				n.Name = name
			}
		}
	}
	if n.Name == "" {
		n.Name = freeName(items, titleOf(n.Text))
	}
	if err := s.add(items, n, parent, purpose); err != nil {
		return Created{}, err
	}
	made := Created{Name: n.Name, Parent: parent.Name}
	if parent.Kind == "area" && !n.Area && !n.Idea {
		made.Front, made.Oldest = overLimit(items, parent.Name)
	}
	return made, nil
}

// load reads every item. An item that cannot be read is an error, since its
// name and its place among its siblings are not known.
func (s store) load() (map[string]docket.Item, error) {
	if _, err := os.Lstat(filepath.Join(s.dir, docket.MovePlanFile)); err == nil {
		return nil, errors.New("docket is moving its items to folders named by id; try again when it has ended")
	}
	items, unreadable, err := docket.LoadReadableItems(s.dir)
	if err != nil {
		return nil, err
	}
	for folder, err := range unreadable {
		return nil, fmt.Errorf("the item in the folder %s cannot be read: %w; docket doctor --files lists it", folder, err)
	}
	for _, it := range items {
		if it.ID == "" {
			return nil, fmt.Errorf("the item %s has no id; run docket names, which gives each item one, and try again", it.Name)
		}
	}
	return items, nil
}

// add writes the item n beneath parent, as its last child, with purpose as
// its Purpose.
func (s store) add(items map[string]docket.Item, n NewItem, parent docket.Item, purpose string) (err error) {
	id, err := newID(items)
	if err != nil {
		return err
	}
	kind := "goal"
	if n.Area {
		kind = "area"
	}
	title := titleOf(n.Text)
	var parentID any
	if parent.Name != "" {
		parentID = parent.ID
	}
	item := s.fields(id, n.Name, title, kind, parentID)
	if n.Idea {
		item["level"], item["parked"], item["reviewed"], item["kept"] = "idea", s.stamp(), nil, 0
	}
	if points := docket.PointersIn(purpose, items); len(points) > 0 {
		rows := make([]map[string]any, len(points))
		for k, p := range points {
			rows[k] = map[string]any{"item": items[p.Item].ID, "id": p.ID}
		}
		item["points_to"] = rows
	}
	if item["place"], err = s.lastPlace(docket.Children(items, nil, parent.Name)); err != nil {
		return err
	}

	if err := writeFile(filepath.Join(s.dir, "layout.json"), []byte(`{"items": "id"}`+"\n")); err != nil {
		return err
	}
	// A folder is an item from the moment it holds item.json, so the record
	// is written first.
	folder := filepath.Join(s.dir, "items", id)
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(folder))
		}
	}()
	if err := writeFile(filepath.Join(folder, "record.md"), []byte(record(title, purpose))); err != nil {
		return err
	}
	if err := s.writeItem(item); err != nil {
		return err
	}
	event := map[string]any{"at": s.stamp(), "event": "created", "name": n.Name, "parent": nil}
	if parent.Name != "" {
		event["parent"] = parent.Name
	}
	if n.Bay != "" {
		event["bay"] = n.Bay
	}
	return appendLine(filepath.Join(s.dir, "log.jsonl"), event)
}

// stamp is the time as docket writes it.
func (s store) stamp() string { return s.now.Format("2006-01-02T15:04:05-07:00") }

// fields are the fields of a new item of front work.
func (s store) fields(id, name, title, kind string, parentID any) map[string]any {
	return map[string]any{
		"id": id, "name": name, "title": title, "kind": kind, "parent": parentID,
		"status": "open", "outcome": nil, "outcome_note": "",
		"level": "front", "work": "ready", "holds": []any{}, "questions": []any{},
		"links": []any{}, "sites": []any{}, "remaining": nil,
		"created": s.stamp(), "updated": s.stamp(), "seen": nil,
	}
}

// writeItem writes an item's fields to its folder, and then the file that
// a program that shows the items watches for changes.
func (s store) writeItem(item map[string]any) error {
	data, err := encode(item, " ")
	if err != nil {
		return err
	}
	id, _ := item["id"].(string)
	if err := writeFile(filepath.Join(s.dir, "items", id, "item.json"), data); err != nil {
		return err
	}
	return writeFile(filepath.Join(s.dir, "changed"), []byte(s.stamp()+"\n"))
}

// lineEnds are the characters at which docket ends a line of a record.
const lineEnds = "\n\r\v\f\x1c\x1d\x1e\u0085\u2028\u2029"

var lineRe = regexp.MustCompile("[^" + lineEnds + "]+")

// titleOf is the title of an item made from text: its first line.
func titleOf(text string) string {
	if end := strings.IndexAny(text, lineEnds); end >= 0 {
		text = text[:end]
	}
	return strings.TrimSpace(text)
}

// record is the text of a new item's record. A line of the purpose that
// would begin a section gets a backslash before it, and docket and bay show
// the line with that backslash.
func record(title, purpose string) string {
	parts := []string{"# " + title, ""}
	for _, section := range []string{"Purpose", "State", "History", "Handoff"} {
		text := ""
		if section == "Purpose" {
			text = lineRe.ReplaceAllStringFunc(purpose, func(line string) string {
				if docket.SectionOf(line) != "" {
					return `\` + line
				}
				return line
			})
		}
		parts = append(parts, "## "+section, "", text, "")
	}
	return strings.Join(parts, "\n")
}

// checkFree returns an error when an item has the name, or had it before it
// was renamed.
func checkFree(items map[string]docket.Item, name string) error {
	if _, ok := items[name]; ok {
		return fmt.Errorf("docket already has an item %q", name)
	}
	if owner, ok := docket.Renames(items)[name]; ok {
		return fmt.Errorf("%q is an old name of %s and still names it", name, owner)
	}
	return nil
}

var (
	apostrophe = regexp.MustCompile(`([a-z0-9])['’]([a-z0-9])`)
	word       = regexp.MustCompile(`[a-z0-9]+`)
)

// slug is a name made from the first five words of the text. An apostrophe
// inside a word joins its two parts.
func slug(text string) string {
	text = strings.ToLower(text)
	// A match takes the letter on each side, so one letter between two
	// apostrophes needs a second pass.
	for range 2 {
		text = apostrophe.ReplaceAllString(text, "$1$2")
	}
	words := word.FindAllString(text, 5)
	return cmp.Or(strings.Join(words, "-"), "item")
}

// freeName is a name made from the text that no item has or had.
func freeName(items map[string]docket.Item, text string) string {
	base := slug(text)
	name := base
	for n := 2; checkFree(items, name) != nil; n++ {
		name = fmt.Sprintf("%s-%d", base, n)
	}
	return name
}

const idChars = "0123456789abcdefghijklmnopqrstuvwxyz"

// newID is a random id that no item has as its id or name.
func newID(items map[string]docket.Item) (string, error) {
	for {
		id := make([]byte, 16)
		for k := range id {
			n, err := rand.Int(rand.Reader, big.NewInt(int64(len(idChars))))
			if err != nil {
				return "", err
			}
			id[k] = idChars[n.Int64()]
		}
		taken := checkFree(items, string(id)) != nil
		for _, it := range items {
			taken = taken || it.ID == string(id)
		}
		if !taken {
			return string(id), nil
		}
	}
}

// overLimit counts the open front items directly beneath the area, which
// items lists without the one just made. When they are over docket.FrontLimit with
// that one, it returns their number and the names of the three changed
// longest ago.
func overLimit(items map[string]docket.Item, area string) (count int, oldest []string) {
	var front []docket.Item
	for _, it := range items {
		if it.Parent != nil && *it.Parent == area && it.Status == "open" && it.Kind != "area" && it.Level == "front" {
			front = append(front, it)
		}
	}
	if len(front) < docket.FrontLimit {
		return 0, nil
	}
	slices.SortFunc(front, func(a, b docket.Item) int {
		return cmp.Or(cmp.Compare(a.Updated, b.Updated), cmp.Compare(a.Name, b.Name))
	})
	for _, it := range front[:3] {
		oldest = append(oldest, it.Name)
	}
	return len(front) + 1, oldest
}
