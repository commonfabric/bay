package cli

import (
	"testing"
	"time"
)

func TestALookCountsAfterFiveSecondsAndFollowsTheKeys(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	sec := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Second) }
	w := newLookWatch(dir)
	step := func(what string, moved, want bool) {
		t.Helper()
		if moved != want {
			t.Errorf("%s: moved %v, want %v", what, moved, want)
		}
	}
	// Passing over an area is not a look.
	_ = w.shows("a", t0)
	step("after 2 s", w.pressed(sec(2), sec(2)), false)
	_ = w.shows("b", sec(2))
	if len(w.looks) != 0 {
		t.Errorf("looks = %v", w.looks)
	}
	// The key that led to b was pressed before the right side showed it.
	step("after 6 s", w.pressed(sec(1), sec(8)), true)
	if !w.looks["b"].Equal(sec(2)) {
		t.Errorf("b looked at %v", w.looks["b"])
	}
	step("no new key", w.pressed(sec(1), sec(60)), false)
	step("a key", w.pressed(sec(50), sec(61)), true)
	// The first key after a pause begins a new look.
	step("the first key after a pause", w.pressed(sec(500), sec(500)), false)
	step("5 s later", w.pressed(sec(500), sec(505)), true)
	step("another pause, then a key that leaves", w.pressed(sec(900), sec(900)), false)
	if err := w.shows("", sec(900)); err != nil {
		t.Fatal(err)
	}
	if got := loadLooks(dir); len(got) != 1 || !got["b"].Equal(sec(500)) {
		t.Errorf("saved looks = %v", got)
	}
	// A list that starts on an area while nobody is there has no look.
	_ = w.shows("c", sec(1000))
	step("nobody there", w.pressed(sec(70), sec(1060)), false)
	step("back at the keyboard", w.pressed(sec(1100), sec(1100)), false)
	step("and still there", w.pressed(sec(1100), sec(1106)), true)
}

func TestTwoViewsKeepEachOthersLooks(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	one, two := newLookWatch(dir), newLookWatch(dir)
	for w, key := range map[*lookWatch]string{one: "a", two: "b"} {
		_ = w.shows(key, t0)
		w.pressed(t0, t0.Add(6*time.Second))
		if err := w.shows("", t0.Add(7*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	if got := loadLooks(dir); len(got) != 2 {
		t.Errorf("looks = %v", got)
	}
}
