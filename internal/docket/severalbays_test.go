package docket

import (
	"slices"
	"testing"
)

func place(t *testing.T, s *Sidebar, name string) {
	t.Helper()
	for k, r := range s.rows {
		if r.Name == name && !r.HotRow {
			s.cursor = k
			return
		}
	}
	t.Fatalf("no row %q", name)
}

func TestAnItemWithSeveralBaysShowsItsLastTabOnItsOwnRow(t *testing.T) {
	items := tree()
	images := items["images"]
	images.Level, images.Sites = "front", []Site{{"bay", "loom/b3"}}
	items["images"] = images
	s := NewSidebar(items)

	place(t, s, "sidebar")
	if cur := s.Current(); len(cur.Bays) != 2 {
		t.Fatalf("sidebar has bays %v, want two", cur.Bays)
	}
	if got := s.Shown(); got.Name != "sidebar" || !slices.Equal(got.Bays, []string{"bay/b8"}) {
		t.Errorf("the item's row shows %q with bays %v, want its first bay", got.Name, got.Bays)
	}
	place(t, s, "sidebar loom/b19")
	s.Showed()
	place(t, s, "sidebar")
	s.Showed()
	if got := s.Shown(); !slices.Equal(got.Bays, []string{"loom/b19"}) {
		t.Errorf("the item's row shows bays %v, want loom/b19, shown last", got.Bays)
	}
	s.SetMissing(map[string]bool{"loom/b19": true})
	place(t, s, "sidebar")
	if got := s.Shown(); !slices.Equal(got.Bays, []string{"bay/b8"}) {
		t.Errorf("the item's row shows bays %v, want the bay that exists", got.Bays)
	}
	if k := s.shownRow(); k != s.cursor {
		t.Errorf("the row shown is %d, want the item's own row %d", k, s.cursor)
	}

	place(t, s, "sidebar bay/b8")
	if got := s.Shown(); len(got.Bays) != 1 || got.Bays[0] != "bay/b8" {
		t.Errorf("a bay's row shows bays %v, want bay/b8", got.Bays)
	}

	place(t, s, "images")
	if got := s.Shown(); len(got.Bays) != 1 || got.Bays[0] != "loom/b3" {
		t.Errorf("an item with one bay shows bays %v, want loom/b3", got.Bays)
	}

	// With a row for every bay, an item with one bay shows that bay, and
	// the bay's row is the row shown.
	s.Key("B")
	place(t, s, "images")
	s.Showed()
	if k := s.shownRow(); k != s.cursor+1 || s.rows[k].Bay != "loom/b3" {
		t.Errorf("the row shown is %d, want the bay's row %d", k, s.cursor+1)
	}
}
