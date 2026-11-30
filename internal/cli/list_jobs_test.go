package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/docket"
)

func TestListJobs(t *testing.T) {
	j := newListJobs()
	release := make(chan bool)
	began := time.Now()
	note := j.start("checking a", func() func() string {
		<-release
		return func() string { return "done" }
	})
	if time.Since(began) > 5*time.Second || !strings.Contains(note, "checking a") {
		t.Error(note)
	}
	if note := j.start("closing b", func() func() string { t.Error("ran"); return nil }); !strings.Contains(note, "still checking a") {
		t.Error(note)
	}
	close(release)
	if note := j.finish(<-j.done); note != "done" {
		t.Error(note)
	}
	if note := j.start("c", func() func() string { return func() string { return "" } }); strings.Contains(note, "still") {
		t.Error(note)
	}
	j.finish(<-j.done)
}

func TestAskIfThere(t *testing.T) {
	outcome := "finished"
	s := docket.NewSidebar(map[string]docket.Item{
		"a": {Name: "a", Title: "A", Kind: "goal", Status: "open", Level: "front"},
		"b": {Name: "b", Title: "B", Kind: "goal", Status: "open", Level: "front", Outcome: &outcome},
	})
	at := s.Current().Name
	asked := 0
	ask := func() { asked++ }
	askIfThere(s, at, ask)
	if note := askIfThere(s, "elsewhere", ask); asked != 1 || note == "" {
		t.Error("asked on another row", asked, note)
	}
	s.Key("/")
	if note := askIfThere(s, at, ask); asked != 1 || note == "" {
		t.Error("asked while a filter is typed", asked, note)
	}
}
