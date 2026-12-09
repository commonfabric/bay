package cli

import "testing"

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
