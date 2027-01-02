package picker

import (
	"io"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
)

func TestReadText(t *testing.T) {
	const typed = "aé漢\x1bo\x1b[Z\t\x17\x1b\x7f\x1b[200~x\ry\x1b[201~\x1b[A\x1b[3~\x1b[1;5C\r"
	want := []int{'a', 'é', '漢', KeyOption - 'o', KeyShiftTab, KeyTab, KeyWordDelete, KeyWordDelete,
		KeyPasteStart, 'x', KeyEnter, 'y', KeyPasteEnd, KeyUp, KeyDelete, KeyUnknown, KeyEnter, KeyEOF}
	r := NewKeyReader(strings.NewReader(typed))
	var got []int
	for range want {
		got = append(got, r.ReadText())
	}
	if !slices.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

func TestReadTextJoinsACharacterReadInParts(t *testing.T) {
	r := NewKeyReader(iotest.OneByteReader(io.MultiReader(strings.NewReader("漢b"))))
	if a, b := r.ReadText(), r.ReadText(); a != '漢' || b != 'b' {
		t.Errorf("got %q %q", rune(a), rune(b))
	}
}

func TestReadTextGivesEscapeAlone(t *testing.T) {
	if got := NewKeyReader(strings.NewReader("\x1b")).ReadText(); got != KeyEscape {
		t.Errorf("got %d", got)
	}
}

// readPiped returns the keys of what is typed, read from a pipe.
func readPiped(t *testing.T, typed string) (keys []int) {
	t.Helper()
	in, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if _, err := io.WriteString(w, typed); err != nil {
		t.Fatal(err)
	}
	w.Close()
	for r := NewKeyReader(in); ; {
		key := r.ReadText()
		if key == KeyEOF {
			return keys
		}
		keys = append(keys, key)
	}
}

func TestReadTextEndsAPasteOfAnyLength(t *testing.T) {
	for n := 240; n < 520; n++ {
		keys := readPiped(t, "\x1b[200~"+strings.Repeat("a", n)+"\x1b[201~b")
		if len(keys) != n+3 || keys[0] != KeyPasteStart || keys[n] != 'a' || keys[n+1] != KeyPasteEnd || keys[n+2] != 'b' {
			t.Errorf("%d pasted characters gave %d keys, the last %v", n, len(keys), keys[max(len(keys)-8, 0):])
		}
	}
}

func TestReadTextJoinsAKeyReadInParts(t *testing.T) {
	for n := 250; n < 260; n++ {
		keys := readPiped(t, strings.Repeat("a", n)+"\x1b[Zb")
		if len(keys) != n+2 || keys[n] != KeyShiftTab || keys[n+1] != 'b' {
			t.Errorf("after %d characters: %v", n, keys[n-1:])
		}
	}
}

func TestReadTextIgnoresControlBytesInAPaste(t *testing.T) {
	const pasted = "a\x1b\x03b\x1b[31mc\x1bod\r\ne\n\nf\x1b["
	want := []int{KeyPasteStart, 'a', 'b', '[', '3', '1', 'm', 'c', 'o', 'd', KeyEnter, 'e', KeyEnter, KeyEnter, 'f', '[', KeyPasteEnd, 'g', KeyEscape}
	keys := slices.DeleteFunc(readPiped(t, "\x1b[200~"+pasted+"\x1b[201~g\x1b"), func(key int) bool { return key == KeyUnknown })
	if !slices.Equal(keys, want) {
		t.Errorf("got  %v\nwant %v", keys, want)
	}
}

func TestReadTextGivesAKeyPressedInAPasteWithNoEnd(t *testing.T) {
	for typed, want := range map[string]int{"\x1b": KeyEscape, "\x03": KeyCtrlC} {
		in, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer in.Close()
		defer w.Close()
		io.WriteString(w, "\x1b[200~a"+typed)
		r := NewKeyReader(in)
		if got := []int{r.ReadText(), r.ReadText(), r.ReadText()}; got[2] != want {
			t.Errorf("%q gave %v", typed, got)
		}
	}
}

func TestVisibleRowsHoldTheCursor(t *testing.T) {
	for _, c := range [][5]int{{3, 1, 10, 0, 3}, {30, 0, 10, 0, 10}, {30, 15, 10, 10, 20}, {30, 29, 10, 20, 30}, {0, 0, 5, 0, 0}, {5, 4, 1, 4, 5}} {
		if from, to := visibleRows(c[0], c[1], c[2]); from != c[3] || to != c[4] {
			t.Errorf("visibleRows(%d, %d, %d) = %d, %d", c[0], c[1], c[2], from, to)
		}
	}
}
