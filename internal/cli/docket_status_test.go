package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/manifest"
)

func TestKeysTypedWhileDocketRanAreDroppedButFocusAndQuitAreKept(t *testing.T) {
	keys := make(chan string, 8)
	for _, k := range []string{"y", "focus-out", "l", "focus-in", "j"} {
		keys <- k
	}
	if focus, quit := discardTyped(keys); focus != "focus-in" || quit || len(keys) != 0 {
		t.Errorf("focus %q quit %v, %d keys left", focus, quit, len(keys))
	}
	keys <- "y"
	keys <- "ctrl-c"
	if _, quit := discardTyped(keys); !quit {
		t.Error("ctrl-c was dropped")
	}
	if focus, quit := discardTyped(keys); focus != "" || quit {
		t.Errorf("an empty channel: %q %v", focus, quit)
	}
}

func TestPageTellsRunsOneAtATimeInOrderOffTheKeyLoop(t *testing.T) {
	p := newPageTells()
	release := make(chan bool)
	running := make(chan string, 3)
	tell := func(name string) func() tellResult {
		return func() tellResult {
			running <- name
			<-release
			return tellResult{Note: name}
		}
	}
	added := make(chan bool)
	go func() {
		for _, name := range []string{"q1", "q2", "q3"} {
			p.add(tell(name))
		}
		close(added)
	}()
	select {
	case <-added:
	case <-time.After(5 * time.Second):
		t.Fatal("adding a tell waits for it")
	}
	if got := <-running; got != "q1" || !p.busy {
		t.Errorf("began %s, busy %v", got, p.busy)
	}
	release <- true
	if got := (<-p.done).Note; got != "q1" || len(running) != 0 {
		t.Errorf("done %s, %d others ran beside it", got, len(running))
	}
	p.finish()
	close(release)
	var said []string
	p.drain(func(r tellResult) { said = append(said, r.Note) })
	if strings.Join(said, " ") != "q2 q3" || p.busy {
		t.Errorf("drained %q, busy %v", said, p.busy)
	}
}

func TestAnOutcomeThatNoPageShowedIsTakenOnce(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	at := time.Date(2026, 12, 2, 10, 42, 0, 0, time.Local)
	if got := takeUnseen(time.Now()); got != nil {
		t.Errorf("before any: %q", got)
	}
	for _, text := range []string{"the line is still\nin its box", "not known"} {
		if err := saveUnseen(text, at); err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Join(takeUnseen(time.Now()), "|"); got != "10:42 the line is still in its box|10:42 not known" {
		t.Errorf("taken: %q", got)
	}
	if got := takeUnseen(time.Now()); got != nil {
		t.Errorf("taken again: %q", got)
	}
	if err := saveUnseen("old", at); err != nil {
		t.Fatal(err)
	}
	if got := takeUnseen(time.Now().Add(tellKeep + time.Hour)); got != nil {
		t.Errorf("an old one: %q", got)
	}
}

// halfClosedPage makes a closed item in private data folders. page returns
// the text of its status page, and setBays sets the bays it has left.
func halfClosedPage(t *testing.T) (page func(looks *bayLooks, closing bool) string, setBays func(ids ...string)) {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"HOME", "XDG_DATA_HOME", "XDG_CONFIG_HOME", "TMUX_TMPDIR"} {
		t.Setenv(name, filepath.Join(dir, name))
	}
	t.Setenv("TMUX", "")
	state := filepath.Join(dir, "docket")
	t.Setenv("DOCKET_STATE", state)
	if err := os.MkdirAll(filepath.Join(state, "items", "job"), 0o755); err != nil {
		t.Fatal(err)
	}
	item := `{"name":"job","title":"Job","kind":"goal","parent":null,"status":"closed","level":"front","cleanup":"wanted","outcome":"finished","sites":[]}`
	if err := os.WriteFile(filepath.Join(state, "items", "job", "item.json"), []byte(item), 0o644); err != nil {
		t.Fatal(err)
	}
	file := bayPaths().ManifestFile
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	setBays = func(ids ...string) {
		t.Helper()
		var bays []manifest.Bay
		for _, id := range ids {
			bays = append(bays, manifest.Bay{ID: id, Item: "job"})
		}
		if err := manifest.LockedUpdate(file, func(m *manifest.Manifest) error {
			m.Docks = []manifest.Dock{{Name: "lab", Bays: bays}}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	return func(looks *bayLooks, closing bool) string {
		t.Helper()
		p, err := statusPage(state, "job", 100, closing, looks)
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for _, l := range p.Lines {
			b.WriteString(l.String() + "\n")
		}
		return b.String()
	}, setBays
}

func TestThePageOfAHalfClosedItemDoesNotWaitForTheLookInItsBays(t *testing.T) {
	page, setBays := halfClosedPage(t)
	setBays("b1")
	release := make(chan int)
	begun := 0
	looks := newBayLooks(func(refs []string) func() bayFindings {
		begun++
		return func() bayFindings {
			files := <-release
			found := bayFindings{}
			for _, ref := range refs {
				found[ref] = &manifest.CloseBlock{Kind: manifest.BlockFiles, Files: files}
			}
			return found
		}
	})
	check := func(when string, has, hasNot []string) {
		t.Helper()
		// A page that waited for the look would never return.
		got := page(looks, false)
		for _, want := range has {
			if !strings.Contains(got, want) {
				t.Errorf("%s: no %q in\n%s", when, want, got)
			}
		}
		for _, not := range hasNot {
			if strings.Contains(got, not) {
				t.Errorf("%s: %q in\n%s", when, not, got)
			}
		}
	}
	const looking = ": looking in the bay…"
	if page(looks, true); looks.busy {
		t.Error("the page of what closing would ignore looks in the bays")
	}
	check("first", []string{"lab/b1" + looking}, []string{"now lab/b1"})
	check("while looking", []string{"lab/b1" + looking}, nil)
	release <- 3
	looks.wait()
	check("found", []string{"now lab/b1: 3 uncommitted files"}, []string{looking})
	if looks.busy {
		t.Error("it looks again at once")
	}
	// The next look leaves what was found on the page until it is done.
	looks.at = time.Now().Add(-foundFor)
	check("looking again", []string{"now lab/b1: 3 uncommitted files"}, []string{looking})
	if !looks.busy {
		t.Error("it does not look again")
	}
	// A bay that the look under way does not cover gets a look after it.
	setBays("b1", "b2")
	check("another bay", []string{"now lab/b1: 3", "lab/b2" + looking}, []string{"lab/b1" + looking})
	release <- 4
	looks.wait()
	check("after the second look", []string{"now lab/b1: 4", "lab/b2" + looking}, nil)
	release <- 5
	looks.wait()
	check("after the third look", []string{"now lab/b1: 5", "now lab/b2: 5"}, []string{looking})
	if begun != 3 || looks.busy {
		t.Errorf("%d looks, busy %v", begun, looks.busy)
	}
}

func TestRunDocketKeepsWarningsOutOfWhatItReturnsUnlessItFails(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\necho said\necho warned >&2\nexit $1\n"
	if err := os.WriteFile(filepath.Join(dir, "docket"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	if out, err := runDocket("0"); err != nil || out != "said" {
		t.Errorf("returned %q, %v", out, err)
	}
	if out, err := runDocket("1"); err == nil || !strings.Contains(out, "said") || !strings.Contains(out, "warned") {
		t.Errorf("a failure returned %q, %v", out, err)
	}
}
