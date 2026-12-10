package cli

import (
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/docket"
)

func TestTwoViewsKeepEachOthersDismissals(t *testing.T) {
	dir := t.TempDir()
	items := map[string]docket.Item{
		"a": {Name: "a", Status: "open"}, "b": {Name: "b", Status: "open"}, "gone": {Name: "gone", Status: "closed"},
	}
	t0 := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	one := map[string]time.Time{"a": t0}
	two := map[string]time.Time{"b": t0, "gone": t0}
	if err := saveDismissed(dir, one, items); err != nil {
		t.Fatal(err)
	}
	if err := saveDismissed(dir, two, items); err != nil {
		t.Fatal(err)
	}
	got := loadDismissed(dir)
	if len(got) != 2 || !got["a"].Equal(t0) || !got["b"].Equal(t0) {
		t.Errorf("dismissed = %v", got)
	}
	// The first view learns of the second's dismissal at its next merge.
	mergeDismissed(dir, one)
	if !one["b"].Equal(t0) {
		t.Errorf("merged = %v", one)
	}
}
