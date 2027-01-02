package cli

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/docketwrite"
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

func TestAPageStartedAgainNamesTheSameChanges(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	sec := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Second) }
	earlier := newLookWatch(dir)
	_ = earlier.shows("a", t0)
	earlier.pressed(sec(6), sec(6))
	if err := earlier.end(sec(6)); err != nil {
		t.Fatal(err)
	}
	w := newLookWatch(dir)
	from := func(what, key string, now, want time.Time) {
		t.Helper()
		if got := w.lookedBefore(key, now); !got.Equal(want) {
			t.Errorf("%s: from %v, want %v", what, got, want)
		}
	}
	from("before a is shown", "a", sec(100), sec(6))
	_ = w.shows("a", sec(100))
	w.pressed(sec(110), sec(110))
	from("a again, after the look counts", "a", sec(111), sec(6))
	_ = w.shows("b", sec(120))
	from("b, never looked at", "b", sec(130), sec(120))
	from("a, after something else", "a", sec(130), sec(110))
}

func TestALookIsKeptUntilTheLockIsFree(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	w := newLookWatch(dir)
	_ = w.shows("a", t0)
	w.pressed(t0, t0.Add(6*time.Second))
	err := docketwrite.WithLock(dir, 0, func() error {
		if err := w.saveDue(t0.Add(7 * time.Second)); err == nil {
			t.Error("saved while another command holds the lock")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := loadLooks(dir); len(got) != 0 {
		t.Errorf("looks = %v", got)
	}
	if err := w.saveDue(t0.Add(9 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if got := loadLooks(dir); len(got) != 1 {
		t.Errorf("looks = %v", got)
	}
}

func TestStatusNamesWhatChangedSinceTheTimeGiven(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DOCKET_STATE", dir)
	folder := filepath.Join(dir, "items", "top")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	item := `{"name":"top","title":"Top","kind":"area","status":"open","level":"front",
		"questions":[{"id":"q1","text":"Which?","added":"2027-01-02T10:00:00+00:00","answered":null}]}`
	if err := os.WriteFile(filepath.Join(folder, "item.json"), []byte(item), 0o644); err != nil {
		t.Fatal(err)
	}
	for at, want := range map[string]bool{"2027-01-02T09:00:00Z": true, "2027-01-02T11:00:00Z": false} {
		read, write, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		stdout := os.Stdout
		os.Stdout = write
		cmd := newDocketStatusCmd()
		cmd.SetArgs([]string{"top", "--looked-at", at})
		err = cmd.Execute()
		os.Stdout = stdout
		write.Close()
		out, _ := io.ReadAll(read)
		if err != nil || !strings.Contains(string(out), "Top") {
			t.Fatalf("%v\n%s", err, out)
		}
		if got := strings.Contains(string(out), "asked top q1"); got != want {
			t.Errorf("since %s: named %v, want %v\n%s", at, got, want, out)
		}
	}
}
