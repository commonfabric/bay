package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/docket"
	"github.com/commonfabric/bay/internal/docketcheck"
	"github.com/commonfabric/bay/internal/manifest"
)

func checkManifest() *manifest.Manifest {
	return &manifest.Manifest{Docks: []manifest.Dock{{Name: "loom", Bays: []manifest.Bay{
		{ID: "b1", Type: manifest.BayTypeWorktree, Path: "/w/b1", Item: "restart"},
		{ID: "b2", Type: manifest.BayTypeWorktree, Path: "/w/b2"},
		{ID: "b3", Type: manifest.BayTypeWorktree, Path: "/w/b3"},
		{ID: "b4", Type: manifest.BayTypeWorktree, Path: "/w/b4", Item: "finished"},
		{ID: "b5", Type: manifest.BayTypeWorktree},
		{ID: manifest.HomeBayID, Type: manifest.BayTypeHome, Path: "/w/home"},
	}}}}
}

func checkItems() map[string]docket.Item {
	return map[string]docket.Item{
		"restart":  {Name: "restart", Status: "open"},
		"finished": {Name: "finished", Status: "closed"},
		"asked":    {Name: "asked", Status: "open", Questions: []docket.Question{{ID: "q1", Bay: "loom/b2"}}},
	}
}

func TestDocketCheckBaysPicksTheBaysThatHaveDocketWork(t *testing.T) {
	got, err := docketCheckBays(checkManifest(), checkItems(), nil)
	if err != nil {
		t.Fatal(err)
	}
	// b1 works on an open item and b2 asked a question; b3 has neither, b4's
	// item is closed, b5 has no worktree, and the home bay is never checked.
	if len(got) != 2 || got[0].ref != "loom/b1" || got[1].ref != "loom/b2" ||
		len(got[0].linked) != 1 || got[0].linked[0] != "restart" || len(got[1].linked) != 0 {
		t.Errorf("bays: %+v", got)
	}
	got, err = docketCheckBays(checkManifest(), checkItems(), []string{"loom/b3"})
	if err != nil || len(got) != 1 || got[0].ref != "loom/b3" {
		t.Errorf("a named bay: %+v %v", got, err)
	}
	if _, err := docketCheckBays(checkManifest(), checkItems(), []string{"loom/b9"}); err == nil {
		t.Error("a bay that does not exist was accepted")
	}
}

func TestPrintDocketChecksShowsDifferencesThenQuietBaysThenFailures(t *testing.T) {
	var out bytes.Buffer
	printDocketChecks(&out, []docketcheck.Report{
		{Bay: "loom/b1", CheckedAt: time.Now(), Findings: []docketcheck.Finding{
			{Kind: docketcheck.Missing, Text: "Merge it?", Evidence: "Shall I merge?"},
			{Kind: docketcheck.Answered, Entry: "restart q1", Evidence: "yes"},
			{Kind: docketcheck.Settled, Entry: "restart q2", Evidence: "done"},
		}},
		{Bay: "loom/b2"},
	}, []string{"loom/b3: timed out"})
	for _, want := range []string{
		"not in docket: Merge it?", `"Shall I merge?"`,
		"answered in the session: restart q1", "no longer needs an answer: restart q2",
		"No differences: loom/b2", "Not checked: loom/b3: timed out",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	printDocketChecks(&out, nil, nil)
	if !strings.Contains(out.String(), "No bays to check.") {
		t.Errorf("no bays: %q", out.String())
	}
}
