package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStart(t *testing.T) {
	f := newSpinoffFixture(t)
	if err := f.start("over", "labs", ""); err == nil || !strings.Contains(err.Error(), "docket reopen over") {
		t.Error("started a closed item")
	}
	if err := f.start("nothing", "labs", ""); err == nil {
		t.Error("started an item docket does not have")
	}
	if err := f.start("search", "labs", ""); err != nil {
		t.Fatal(err)
	}
	if err := f.start("search", "labs", ""); err == nil || !strings.Contains(err.Error(), "already has a bay, labs/b1001") {
		t.Errorf("starting an item that has a bay: %v", err)
	}
}

func TestStartShowChangesNothing(t *testing.T) {
	f := newSpinoffFixture(t)
	if err := f.show("search"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{startPrompt("search"), "bay start search", "the record of search"} {
		if !strings.Contains(f.out.String(), want) {
			t.Errorf("output lacks %q", want)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("calls = %v", f.calls)
	}
}

// An item whose last bay was closed by hand, and an area, can be started.
func TestStartAfterTheLastBayIsClosed(t *testing.T) {
	for _, name := range []string{"search", "tooling"} {
		f := newSpinoffFixture(t)
		if err := f.start(name, "labs", ""); err != nil {
			t.Fatal(err)
		}
		if err := f.eng.BayClose("labs", "b1001", true); err != nil {
			t.Fatal(err)
		}
		f.out.Reset()
		if err := f.start(name, "labs", ""); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !strings.Contains(f.out.String(), "Started an agent on "+name) {
			t.Errorf("%s: output = %q", name, f.out.String())
		}
	}
}

func TestStartRefusesAnItemWhoseBayHasItsOldName(t *testing.T) {
	f := newSpinoffFixture(t)
	if err := f.start("search", "labs", ""); err != nil {
		t.Fatal(err)
	}
	f.addItem(t, "search", `{"name":"search","kind":"goal","status":"closed"}`)
	if err := f.start("search", "labs", ""); err == nil {
		t.Fatal("started a closed item")
	}
	f.addItem(t, "find", `{"name":"find","kind":"goal","status":"open","aliases":["search"]}`)
	if err := os.RemoveAll(filepath.Join(f.stateDir, "items", "search")); err != nil {
		t.Fatal(err)
	}
	if err := f.start("find", "labs", ""); err == nil || !strings.Contains(err.Error(), "already has a bay, labs/b1001") {
		t.Errorf("err = %v", err)
	}
}
