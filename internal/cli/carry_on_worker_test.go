package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/engine"
)

func TestCarryOnLine(t *testing.T) {
	a := engine.AutoCarryOn{
		StoppedPane: engine.StoppedPane{Dock: "labs", Bay: "b1", Surface: "agent", Limit: "weekly"},
		Result:      &engine.CarryOnResult{Account: "second", Surface: "agent"},
	}
	if got := carryOnLine("labs/b1", a); !strings.Contains(got, "labs/b1 stopped at its login's weekly limit") ||
		!strings.Contains(got, "under login second, in the pane agent") || !strings.Contains(got, "question") {
		t.Errorf("carried on: %s", got)
	}
	a.Result, a.Err = nil, errors.New("Claude did not start")
	if got := carryOnLine("labs/b1", a); !strings.Contains(got, "could not: Claude did not start") {
		t.Errorf("not started: %s", got)
	}
}

// A held gate is asked again until it lets the session start, for gateWait
// at most. One that cannot be run holds nothing.
func TestPassGate(t *testing.T) {
	for name, tc := range map[string]struct {
		answers []error // the last one is given again
		asked   int
		want    error
	}{
		"open":       {[]error{nil}, 1, nil},
		"held once":  {[]error{errHeld, nil}, 2, nil},
		"held":       {[]error{errHeld}, int(gateWait/gateRetry) + 1, errHeld},
		"cannot run": {[]error{errors.New("not found")}, 1, nil},
	} {
		asked := 0
		err := passGate([]string{"g"}, func(context.Context, []string) error {
			asked++
			return tc.answers[min(asked, len(tc.answers))-1]
		}, func(time.Duration) {})
		if !errors.Is(err, tc.want) || (err != nil) != (tc.want != nil) || asked != tc.asked {
			t.Errorf("%s: %v after %d times, want %v after %d", name, err, asked, tc.want, tc.asked)
		}
	}
}

// The sessions of an item that rests are left alone, and those of a front
// item are marked. An old name of an item finds it.
func TestItemWorkInDocket(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DOCKET_STATE", dir)
	if work, err := itemWorkInDocket(); err != nil || work("a") != (engine.ItemWork{}) {
		t.Fatalf("no docket: %v", err)
	}
	for name, fields := range map[string]string{
		"front":   `"status":"open","level":"front","work":"running","aliases":["before"]`,
		"back":    `"status":"open","level":"back","work":"ready"`,
		"paused":  `"status":"open","level":"paused","work":"ready"`,
		"shelved": `"status":"open","level":"shelved","work":"ready"`,
		"idea":    `"status":"open","level":"idea","work":"ready"`,
		"held":    `"status":"open","level":"front","work":"held"`,
		"closed":  `"status":"closed","level":"front","work":"running"`,
	} {
		if err := os.MkdirAll(filepath.Join(dir, "items", name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "items", name, "item.json"), []byte(`{"name":"`+name+`",`+fields+`}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	work, err := itemWorkInDocket()
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]engine.ItemWork{
		"front": {Front: true}, "before": {Front: true}, "back": {}, "unknown": {},
		"paused": {Rests: "paused"}, "shelved": {Rests: "shelved"}, "idea": {Rests: "idea"},
		"held": {Front: true, Rests: "held"}, "closed": {Front: true, Rests: "closed"},
	} {
		got := work(name)
		if got.Front != want.Front || (want.Rests == "") != (got.Rests == "") || !strings.Contains(got.Rests, want.Rests) {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
	}
}
