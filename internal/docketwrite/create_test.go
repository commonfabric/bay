package docketwrite

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/docket"
)

func mustCreate(t *testing.T, dir string, n NewItem) Created {
	t.Helper()
	made, err := Create(dir, n)
	if err != nil {
		t.Fatalf("Create(%+v): %v", n, err)
	}
	return made
}

func load(t *testing.T, dir string) map[string]docket.Item {
	t.Helper()
	items, unreadable, err := docket.LoadReadableItems(dir)
	if err != nil || len(unreadable) > 0 {
		t.Fatalf("items: %v, %v", err, unreadable)
	}
	return items
}

func readItem(t *testing.T, dir, id string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "items", id, "item.json"))
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	return raw
}

func writeRaw(t *testing.T, dir, id string, raw map[string]any) {
	t.Helper()
	data, err := json.Marshal(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "items", id, "item.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func names(items []docket.Item) (out []string) {
	for _, it := range items {
		out = append(out, it.Name)
	}
	return out
}

func TestCreateInAnEmptyStoreMakesTheRootAndTheInbox(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "docket")
	made := mustCreate(t, dir, NewItem{Text: "Mike's list <b> & search: find an item\nwith more words", Parent: Inbox, Bay: "labs/b1001"})
	if made.Name != "mikes-list-b-search-find" || made.Parent != Inbox || made.Front != 0 {
		t.Errorf("made %+v", made)
	}
	items := load(t, dir)
	if len(items) != 3 || items[docket.RootItem].Kind != "area" || items[Inbox].Kind != "area" || items[Inbox].Parent != nil {
		t.Errorf("items = %+v", items)
	}
	item := items[made.Name]
	raw := readItem(t, dir, item.ID)
	// These are the fields docket itself gives a new item.
	want := []string{"created", "holds", "id", "kind", "level", "links", "name", "outcome", "outcome_note", "parent",
		"place", "questions", "remaining", "seen", "sites", "status", "title", "updated", "work"}
	var got []string
	for k := range raw {
		got = append(got, k)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("fields = %v, want %v", got, want)
	}
	if raw["title"] != "Mike's list <b> & search: find an item" || raw["parent"] != items[Inbox].ID || raw["level"] != "front" || raw["kind"] != "goal" {
		t.Errorf("item = %v", raw)
	}
	record, _ := os.ReadFile(filepath.Join(dir, "items", item.ID, "record.md"))
	if string(record) != "# Mike's list <b> & search: find an item\n\n## Purpose\n\nMike's list <b> & search: find an item\nwith more words\n\n## State\n\n\n\n## History\n\n\n\n## Handoff\n\n\n" {
		t.Errorf("record = %q", record)
	}
	log, _ := os.ReadFile(filepath.Join(dir, "log.jsonl"))
	lines := strings.Split(strings.TrimSpace(string(log)), "\n")
	var event map[string]any
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &event); err != nil {
		t.Fatal(err)
	}
	delete(event, "at")
	if !reflect.DeepEqual(event, map[string]any{"event": "created", "name": made.Name, "parent": Inbox, "bay": "labs/b1001"}) || len(lines) != 2 {
		t.Errorf("log = %s", log)
	}
	for _, name := range []string{"changed", "layout.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Error(err)
		}
	}
}

func TestCreatePutsItemsInOrderAndGivesEachAFreeName(t *testing.T) {
	dir := t.TempDir()
	mustCreate(t, dir, NewItem{Text: "Tools", Name: "tools", Area: true})
	var want []string
	for k := range 60 {
		name := mustCreate(t, dir, NewItem{Text: "same words", Parent: "tools"}).Name
		if k == 0 && name != "same-words" || k == 1 && name != "same-words-2" {
			t.Errorf("name %d = %s", k, name)
		}
		want = append(want, name)
	}
	if got := names(docket.Children(load(t, dir), nil, "tools")); !slices.Equal(got, want) {
		t.Errorf("order = %v", got)
	}
}

func TestCreateSpacesSiblingsAgainAndKeepsTheirOtherFields(t *testing.T) {
	for _, place := range []any{nil, "zzzzzzzz"} {
		dir := t.TempDir()
		mustCreate(t, dir, NewItem{Text: "first"})
		mustCreate(t, dir, NewItem{Text: "second"})
		id := load(t, dir)["second"].ID
		raw := readItem(t, dir, id)
		raw["place"], raw["unknown"] = place, map[string]any{"n": 12345678901234567}
		writeRaw(t, dir, id, raw)

		mustCreate(t, dir, NewItem{Text: "third"})
		items := load(t, dir)
		if got := names(docket.Children(items, nil, "")); !slices.Equal(got, []string{"first", "second", "third"}) {
			t.Errorf("place %v: order = %v", place, got)
		}
		if items["second"].Place == "" || len(items["second"].Place) > placeLimit {
			t.Errorf("place = %q", items["second"].Place)
		}
		data, _ := os.ReadFile(filepath.Join(dir, "items", id, "item.json"))
		if !strings.Contains(string(data), "12345678901234567") {
			t.Errorf("the field unknown was not kept: %s", data)
		}
		if readItem(t, dir, id)["updated"] != raw["updated"] {
			t.Error("a sibling's time of change was changed")
		}
	}
}

// The values are those of docket's place_between and spread_places.
func TestPlacesAreDockets(t *testing.T) {
	for last, want := range map[string]string{"": "i", "k": "l", "zz": "zz1", "zy5": "zz"} {
		if got := placeAfter(last); got != want {
			t.Errorf("placeAfter(%q) = %q, want %q", last, got, want)
		}
	}
	if got := spreadPlaces(3); !slices.Equal(got, []string{"9", "i", "r"}) {
		t.Errorf("spreadPlaces(3) = %v", got)
	}
	if got := spreadPlaces(40)[:5]; !slices.Equal(got, []string{"0v", "1r", "2m", "3i", "4e"}) {
		t.Errorf("spreadPlaces(40) = %v", got)
	}
}

func TestCreateFindsTheParentByNameOldNameAndID(t *testing.T) {
	dir := t.TempDir()
	mustCreate(t, dir, NewItem{Text: "Tools", Name: "tools", Area: true})
	id := load(t, dir)["tools"].ID
	raw := readItem(t, dir, id)
	raw["aliases"] = []string{"tooling"}
	writeRaw(t, dir, id, raw)
	for _, ref := range []string{"tools", "tooling", id} {
		if made := mustCreate(t, dir, NewItem{Text: "one", Parent: ref}); made.Parent != "tools" {
			t.Errorf("under %s: %+v", ref, made)
		}
	}
	if _, err := Create(dir, NewItem{Text: "x", Name: "tooling"}); err == nil || !strings.Contains(err.Error(), "old name of tools") {
		t.Errorf("an old name was given again: %v", err)
	}
	if made := mustCreate(t, dir, NewItem{Text: "tooling"}); made.Name != "tooling-2" {
		t.Errorf("name = %s", made.Name)
	}
}

func TestCreateRefuses(t *testing.T) {
	dir := t.TempDir()
	mustCreate(t, dir, NewItem{Text: "Tools", Name: "tools", Area: true})
	mustCreate(t, dir, NewItem{Text: "over", Parent: "tools"})
	mustCreate(t, dir, NewItem{Text: "alone"})
	id := load(t, dir)["over"].ID
	raw := readItem(t, dir, id)
	raw["status"] = "closed"
	writeRaw(t, dir, id, raw)
	before := len(load(t, dir))
	for want, n := range map[string]NewItem{
		"say what the work is":            {Text: " \n"},
		"lowercase letters":               {Text: "x", Name: "No"},
		"already has an item":             {Text: "x", Name: "tools"},
		"no item \"nothing\"":             {Text: "x", Parent: "nothing"},
		"docket reopen over":              {Text: "x", Parent: "over"},
		"an area is not an idea":          {Text: "x", Area: true, Idea: true},
		"it needs a place under an area":  {Text: "x", Idea: true},
		"so it needs a place under an ar": {Text: "x", Idea: true, Parent: "alone"},
	} {
		if _, err := Create(dir, n); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Create(%+v) = %v, want %q", n, err, want)
		}
	}
	if after := len(load(t, dir)); after != before {
		t.Errorf("%d items became %d", before, after)
	}
}

func TestCreateRefusesAStoreItCannotRead(t *testing.T) {
	for name, damage := range map[string]func(dir, item string) error{
		"cannot be read": func(_, item string) error { return os.WriteFile(item, []byte("{"), 0o644) },
		"has no id": func(dir, item string) error {
			if err := os.WriteFile(item, []byte(`{"name":"tools"}`), 0o644); err != nil {
				return err
			}
			return os.Rename(filepath.Dir(item), filepath.Join(dir, "items", "tools"))
		},
		"is moving": func(dir, _ string) error {
			return os.WriteFile(filepath.Join(dir, docket.MovePlanFile), []byte("{}"), 0o644)
		},
	} {
		dir := t.TempDir()
		mustCreate(t, dir, NewItem{Text: "Tools", Name: "tools"})
		if err := damage(dir, filepath.Join(dir, "items", load(t, dir)["tools"].ID, "item.json")); err != nil {
			t.Fatal(err)
		}
		if _, err := Create(dir, NewItem{Text: "x"}); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAnIdeaIsDueForReviewAndKeepsItsPointers(t *testing.T) {
	dir := t.TempDir()
	mustCreate(t, dir, NewItem{Text: "Tools", Name: "tools", Area: true})
	tools := load(t, dir)["tools"].ID
	raw := readItem(t, dir, tools)
	raw["questions"] = []any{map[string]any{"id": "q1", "text": "which?"}}
	writeRaw(t, dir, tools, raw)
	made := mustCreate(t, dir, NewItem{Text: "after tools q1, not tools q2 or tools q1", Idea: true, Parent: "tools"})
	item := load(t, dir)[made.Name]
	raw = readItem(t, dir, item.ID)
	if raw["level"] != "idea" || raw["parked"] == nil || raw["reviewed"] != nil || raw["kept"] != 0.0 || !item.Due(time.Now()) {
		t.Errorf("idea = %v", raw)
	}
	if want := []any{map[string]any{"item": tools, "id": "q1"}}; !reflect.DeepEqual(raw["points_to"], want) {
		t.Errorf("points_to = %v", raw["points_to"])
	}
}

func TestCreateCountsAnAreasFrontItems(t *testing.T) {
	dir := t.TempDir()
	mustCreate(t, dir, NewItem{Text: "Tools", Name: "tools", Area: true})
	for k := range docket.FrontLimit {
		if made := mustCreate(t, dir, NewItem{Text: fmt.Sprint("n", k), Parent: "tools"}); made.Front != 0 {
			t.Errorf("item %d: %+v", k, made)
		}
	}
	made := mustCreate(t, dir, NewItem{Text: "one more", Parent: "tools"})
	if made.Front != docket.FrontLimit+1 || !slices.Equal(made.Oldest, []string{"n0", "n1", "n2"}) {
		t.Errorf("made %+v", made)
	}
}

func TestCreateWaitsForDocketsLock(t *testing.T) {
	dir := t.TempDir()
	defer func(was time.Duration) { lockWait = was }(lockWait)
	lockWait = 50 * time.Millisecond
	f, err := os.Create(filepath.Join(dir, ".lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(dir, NewItem{Text: "x"}); err == nil || !strings.Contains(err.Error(), "nothing was changed") {
		t.Errorf("Create while the lock is held: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "items")); err == nil {
		t.Error("an item was written without the lock")
	}
}

func TestCreateLeavesNoItemWhenItsLogLineCannotBeWritten(t *testing.T) {
	dir := t.TempDir()
	mustCreate(t, dir, NewItem{Text: "first"})
	log := filepath.Join(dir, "log.jsonl")
	if err := os.Remove(log); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(log, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(dir, NewItem{Text: "second"}); err == nil {
		t.Error("no error")
	}
	if _, ok := load(t, dir)["second"]; ok {
		t.Error("the item was kept")
	}
}

func TestSlug(t *testing.T) {
	for text, want := range map[string]string{
		"The area's list, and more words than five": "the-areas-list-and-more",
		"a'b'c": "abc", "it’s done": "its-done", "???": "item", "Größe": "gr-e",
	} {
		if got := slug(text); got != want {
			t.Errorf("slug(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestALineOfTheTextDoesNotBeginASection(t *testing.T) {
	dir := t.TempDir()
	mustCreate(t, dir, NewItem{Text: "## State\nof the search\n## State\nfast\r## History\u2028## Handoff\n## Detail\n## State of play\n## State\x1f\nx"})
	item, ok := load(t, dir)["state"]
	if !ok || item.Title != "## State" {
		t.Fatalf("item = %+v", item)
	}
	data, err := os.ReadFile(filepath.Join(dir, "items", item.ID, "record.md"))
	if err != nil {
		t.Fatal(err)
	}
	want := "# ## State\n\n## Purpose\n\n\\## State\nof the search\n\\## State\nfast\r\\## History\u2028\\## Handoff\n## Detail\n## State of play\n\\## State\x1f\nx\n\n## State\n\n\n\n## History"
	if !strings.HasPrefix(string(data), want) {
		t.Errorf("record = %q", data)
	}
}

func TestTheNameComesFromTheTitle(t *testing.T) {
	dir := t.TempDir()
	mustCreate(t, dir, NewItem{Text: "Search\nover every item"})
	if _, ok := load(t, dir)["search"]; !ok {
		t.Errorf("items = %v", load(t, dir))
	}
}

func TestAnUntitledItemTakesTheNextNumber(t *testing.T) {
	dir := t.TempDir()
	mustCreate(t, dir, NewItem{Text: "Taken", Name: "untitled-1"})
	made := mustCreate(t, dir, NewItem{Untitled: true})
	item := load(t, dir)[made.Name]
	if made.Name != "untitled-2" || item.Title != "Untitled" {
		t.Errorf("made %+v, title %q", made, item.Title)
	}
	record, _ := os.ReadFile(filepath.Join(dir, "items", item.ID, "record.md"))
	if !strings.Contains(string(record), "## Purpose\n\n\n\n## State") {
		t.Errorf("record = %q", record)
	}
}
