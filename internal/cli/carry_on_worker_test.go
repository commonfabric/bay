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

// A held gate is asked again until it lets the session start, or the time
// is over. One that cannot be run holds nothing.
func TestPassGate(t *testing.T) {
	for name, tc := range map[string]struct {
		command []string
		answers []error // the last one is given again
		held    bool
	}{
		"none":       {nil, []error{errHeld}, false},
		"open":       {[]string{"g"}, []error{nil}, false},
		"held once":  {[]string{"g"}, []error{errHeld, nil}, false},
		"held":       {[]string{"g"}, []error{errHeld}, true},
		"cannot run": {[]string{"g"}, []error{errors.New("not found")}, false},
	} {
		limit := time.Minute
		if tc.held {
			limit = 20 * time.Millisecond
		}
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		asked := 0
		err := passGate(ctx, tc.command, func(context.Context, []string) error {
			asked++
			return tc.answers[min(asked, len(tc.answers))-1]
		}, time.Millisecond)
		cancel()
		if errors.Is(err, errHeld) != tc.held || (err != nil) != tc.held {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A command that does not end is stopped.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	from := time.Now()
	if err := passGate(ctx, []string{"sleep", "60"}, gate, time.Millisecond); !errors.Is(err, errHeld) || time.Since(from) > 30*time.Second {
		t.Errorf("a command that hangs: %v after %s", err, time.Since(from))
	}
}

// The log says a thing once while it stays the same.
func TestLogCarryOn(t *testing.T) {
	dir := t.TempDir()
	for _, text := range []string{"a\nb", "a\nb", "c", "a\nb"} {
		logWorker(dir, "carry-on.log", errors.New(text), time.Unix(0, 0).UTC())
	}
	got, _ := os.ReadFile(filepath.Join(dir, "logs", "carry-on.log"))
	if want := "1970-01-01T00:00:00Z a; b\n1970-01-01T00:00:00Z c\n1970-01-01T00:00:00Z a; b\n"; string(got) != want {
		t.Errorf("log = %q, want %q", got, want)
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
	// An item that cannot be read holds back its own sessions, and those of
	// an item that is not found, whose old name it may have.
	// "before" is also the old name of the readable item front.
	if err := os.MkdirAll(filepath.Join(dir, "items", "before"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"{", "null", "{}", `{"name":"front","status":"open","level":"back"}`} {
		for _, name := range []string{"back", "before"} {
			if err := os.WriteFile(filepath.Join(dir, "items", name, "item.json"), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if work, err = itemWorkInDocket(); err != nil {
			t.Fatal(err)
		}
		for name, bad := range map[string]bool{"front": false, "before": true, "back": true, "unknown": true} {
			if got := work(name); (got.Problem != nil) != bad || (got.Rests != "") != bad || (name == "front") != got.Front {
				t.Errorf("with %s unreadable, %s: %+v", text, name, got)
			}
		}
	}
}
