package docket

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestItemCacheReadsOnlyWhatChanged(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-time.Hour)
	write := func(name, title string) string {
		t.Helper()
		folder := filepath.Join(dir, "items", name)
		if err := os.MkdirAll(folder, 0o755); err != nil {
			t.Fatal(err)
		}
		// As docket writes it: a new file put in place.
		path := filepath.Join(folder, "item.json")
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, []byte(`{"name":"`+name+`","title":"`+title+`"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(tmp, old, old); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, path); err != nil {
			t.Fatal(err)
		}
		return path
	}
	titles := func(c *ItemCache) map[string]string {
		t.Helper()
		items, err := c.Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for name, item := range items {
			got[name] = item.Title
		}
		return got
	}
	write("a", "one")
	b := write("b", "two")
	c := &ItemCache{}
	if got := titles(c); got["a"] != "one" || got["b"] != "two" || len(got) != 2 {
		t.Fatal(got)
	}
	// A file rewritten in place with the same size and time is not read again.
	if err := os.WriteFile(b, []byte(`{"name":"b","title":"TWO"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(b, old, old); err != nil {
		t.Fatal(err)
	}
	if got := titles(c); got["b"] != "two" {
		t.Errorf("an unchanged file was read again: %v", got)
	}
	if got := titles(&ItemCache{}); got["b"] != "TWO" {
		t.Errorf("a new cache did not read the file: %v", got)
	}
	// A file put in place, even with the same size and time, is read again.
	write("b", "owt")
	if got := titles(c); got["b"] != "owt" {
		t.Errorf("a replaced file was not read again: %v", got)
	}
	// A file changed within the last two seconds is read at each load.
	if err := os.WriteFile(b, []byte(`{"name":"b","title":"new"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := titles(c); got["b"] != "new" {
		t.Errorf("a file just changed was not read: %v", got)
	}
	// An item that is gone is gone, and a new one is read.
	if err := os.RemoveAll(filepath.Join(dir, "items", "a")); err != nil {
		t.Fatal(err)
	}
	write("c", "three")
	if got := titles(c); len(got) != 2 || got["c"] != "three" {
		t.Errorf("%v", got)
	}
}

// writeItemFile writes data as items/<folder>/item.json under dir, with a
// time of change in the past.
func writeItemFile(t *testing.T, dir, folder, data string) {
	t.Helper()
	path := filepath.Join(dir, "items", folder, "item.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(tmp, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

func TestLoadItemsTurnsIDsIntoNames(t *testing.T) {
	dir := t.TempDir()
	writeItemFile(t, dir, "_root", `{"id":"_root","name":"_root","parent":null,
		"questions":[{"id":"q1","kind":"alert","text":"main fails","item":"fixer0000000000a"},
		             {"id":"q2","kind":"alert","text":"no owner","item":""}]}`)
	writeItemFile(t, dir, "area000000000000", `{"id":"area000000000000","name":"tools","kind":"area","parent":null,"place":"m"}`)
	writeItemFile(t, dir, "fixer0000000000a", `{"id":"fixer0000000000a","name":"fix-main","parent":"area000000000000","place":"a",
		"holds":[{"on":"the fix","item":"area000000000000"},{"on":"a date","until":"2026-12-31"}],
		"points_to":[{"item":"area000000000000","id":"q5"},{"item":"gone-item","id":"q1"}]}`)
	items, err := LoadItems(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 3 {
		t.Fatalf("items = %v", items)
	}
	fix := items["fix-main"]
	if fix.ID != "fixer0000000000a" || fix.Folder != "fixer0000000000a" {
		t.Errorf("id %q, folder %q", fix.ID, fix.Folder)
	}
	if fix.Parent == nil || *fix.Parent != "tools" {
		t.Errorf("parent = %v", fix.Parent)
	}
	if fix.Holds[0].Item != "tools" || fix.Holds[1].Item != "" {
		t.Errorf("holds = %+v", fix.Holds)
	}
	if fix.PointsTo[0] != (Pointer{Item: "tools", ID: "q5"}) || fix.PointsTo[1] != (Pointer{Item: "gone-item", ID: "q1"}) {
		t.Errorf("points_to = %+v", fix.PointsTo)
	}
	if q := items[RootItem].Questions; q[0].Item != "fix-main" || q[1].Item != "" {
		t.Errorf("alerts = %+v", q)
	}
	if got, want := ItemDir(dir, fix), filepath.Join(dir, "items", "fixer0000000000a"); got != want {
		t.Errorf("ItemDir = %q, want %q", got, want)
	}
	if got := Children(items, nil, "tools"); len(got) != 1 || got[0].Name != "fix-main" {
		t.Errorf("children of tools = %v", got)
	}
	if got := Children(items, nil, ""); len(got) != 1 || got[0].Name != "tools" {
		t.Errorf("children of the top = %v", got)
	}
}

func TestItemCacheFollowsARenameOfAReferencedItem(t *testing.T) {
	dir := t.TempDir()
	writeItemFile(t, dir, "area000000000000", `{"id":"area000000000000","name":"tools","kind":"area"}`)
	writeItemFile(t, dir, "kid0000000000000", `{"id":"kid0000000000000","name":"kid","parent":"area000000000000"}`)
	c := &ItemCache{}
	items, err := c.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if p := items["kid"].Parent; p == nil || *p != "tools" {
		t.Fatalf("parent = %v", p)
	}
	// A rename writes only the renamed item's file.
	writeItemFile(t, dir, "area000000000000", `{"id":"area000000000000","name":"tooling","kind":"area","aliases":["tools"]}`)
	items, err = c.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if p := items["kid"].Parent; p == nil || *p != "tooling" {
		t.Errorf("after the rename, parent = %v", p)
	}
	// The cache's own copy keeps the id.
	if p := c.files["kid0000000000000"].item.Parent; p == nil || *p != "area000000000000" {
		t.Errorf("the cached file's parent = %v", p)
	}
}

func TestChildrenByPlace(t *testing.T) {
	str := func(s string) *string { return &s }
	items := map[string]Item{
		"area": {ID: "area000000000000", Name: "area"},
		"c":    {ID: "c000000000000000", Name: "c", Parent: str("area"), Place: "n"},
		"b":    {ID: "b000000000000000", Name: "b", Parent: str("area"), Place: "n"},
		"a":    {ID: "a000000000000000", Name: "a", Parent: str("area"), Place: "t"},
		"z":    {ID: "z000000000000000", Name: "z", Parent: str("area"), Place: "0"},
		"late": {ID: "1000000000000000", Name: "late", Parent: str("area"), Created: "2026-01-02"},
		"old":  {ID: "2000000000000000", Name: "old", Parent: str("area"), Created: "2026-01-01"},
	}
	var got []string
	for _, kid := range Children(items, nil, "area") {
		got = append(got, kid.Name)
	}
	if want := []string{"z", "b", "c", "a", "old", "late"}; !slices.Equal(got, want) {
		t.Errorf("children = %v, want %v", got, want)
	}
	// An order list, while a parent still has one, decides the order.
	area := items["area"]
	area.Order = []string{"late", "a"}
	items["area"] = area
	got = nil
	for _, kid := range Children(items, nil, "area") {
		got = append(got, kid.Name)
	}
	if want := []string{"late", "a", "b", "c", "z", "old"}; !slices.Equal(got, want) {
		t.Errorf("children by order = %v, want %v", got, want)
	}
}

func TestLoadItemsReadsAMixedStore(t *testing.T) {
	dir := t.TempDir()
	// An item in the old layout, under an item in the new one, which is
	// under an item in the old one.
	writeItemFile(t, dir, "tools", `{"name":"tools","kind":"area","parent":null,"order":["mid"]}`)
	writeItemFile(t, dir, "mid0000000000000", `{"id":"mid0000000000000","name":"mid","parent":"tools","holds":[{"on":"x","item":"leaf"}]}`)
	writeItemFile(t, dir, "leaf", `{"name":"leaf","parent":"mid0000000000000","points_to":[{"item":"mid0000000000000","id":"q1"}]}`)
	// One item in both kinds of folder: the one with an id is kept.
	writeItemFile(t, dir, "moved", `{"name":"moved","title":"old copy"}`)
	writeItemFile(t, dir, "moved00000000000", `{"id":"moved00000000000","name":"moved","title":"new copy"}`)
	items, err := LoadItems(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 4 {
		t.Fatalf("items = %v", items)
	}
	if p := items["mid"].Parent; p == nil || *p != "tools" {
		t.Errorf("mid's parent = %v", p)
	}
	if p := items["leaf"].Parent; p == nil || *p != "mid" {
		t.Errorf("leaf's parent = %v", p)
	}
	if items["leaf"].PointsTo[0].Item != "mid" || items["mid"].Holds[0].Item != "leaf" {
		t.Errorf("leaf points to %+v, mid holds %+v", items["leaf"].PointsTo, items["mid"].Holds)
	}
	if items["leaf"].Folder != "leaf" || items["mid"].Folder != "mid0000000000000" {
		t.Errorf("folders: leaf %q, mid %q", items["leaf"].Folder, items["mid"].Folder)
	}
	if m := items["moved"]; m.Title != "new copy" || m.Folder != "moved00000000000" {
		t.Errorf("moved = %q in %q", m.Title, m.Folder)
	}
	if got := Children(items, nil, "mid"); len(got) != 1 || got[0].Name != "leaf" {
		t.Errorf("children of mid = %v", got)
	}
}

func TestLoadReadableItemsChecksTheFolder(t *testing.T) {
	dir := t.TempDir()
	writeItemFile(t, dir, "old-layout", `{"name":"old-layout"}`)
	writeItemFile(t, dir, "new0000000000000", `{"id":"new0000000000000","name":"new-layout"}`)
	writeItemFile(t, dir, "elsewhere", `{"name":"named-other"}`)
	writeItemFile(t, dir, "wrong00000000000", `{"id":"other00000000000","name":"wrong-id"}`)
	writeItemFile(t, dir, "new-named", `{"id":"name0000000000000","name":"new-named"}`)
	writeItemFile(t, dir, "broken", `{`)
	items, unreadable, err := LoadReadableItems(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for name := range items {
		got = append(got, name)
	}
	slices.Sort(got)
	if want := []string{"new-layout", "old-layout"}; !slices.Equal(got, want) {
		t.Errorf("items = %v, want %v", got, want)
	}
	want := map[string]string{
		"elsewhere":        `it names the item "named-other"`,
		"wrong00000000000": `it gives the id "other00000000000"`,
		"new-named":        `it gives the id "name0000000000000"`,
		"broken":           "unexpected end of JSON input",
	}
	if len(unreadable) != len(want) {
		t.Errorf("unreadable = %v", unreadable)
	}
	for folder, text := range want {
		if err := unreadable[folder]; err == nil || !strings.Contains(err.Error(), text) || !strings.Contains(err.Error(), filepath.Join(dir, "items", folder, "item.json")) {
			t.Errorf("unreadable[%q] = %v, want it to say %q", folder, err, text)
		}
	}
}
