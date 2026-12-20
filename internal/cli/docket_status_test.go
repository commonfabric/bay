package cli

import (
	"strings"
	"testing"
	"time"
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
	tell := func(name string) func() string {
		return func() string {
			running <- name
			<-release
			return name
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
	if got := <-p.done; got != "q1" || len(running) != 0 {
		t.Errorf("done %s, %d others ran beside it", got, len(running))
	}
	p.finish()
	close(release)
	var said []string
	p.drain(func(text string) { said = append(said, text) })
	if strings.Join(said, " ") != "q2 q3" || p.busy {
		t.Errorf("drained %q, busy %v", said, p.busy)
	}
}
