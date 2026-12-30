package picker

import (
	"io"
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

func TestVisibleRowsHoldTheCursor(t *testing.T) {
	for _, c := range [][5]int{{3, 1, 10, 0, 3}, {30, 0, 10, 0, 10}, {30, 15, 10, 10, 20}, {30, 29, 10, 20, 30}, {0, 0, 5, 0, 0}, {5, 4, 1, 4, 5}} {
		if from, to := visibleRows(c[0], c[1], c[2]); from != c[3] || to != c[4] {
			t.Errorf("visibleRows(%d, %d, %d) = %d, %d", c[0], c[1], c[2], from, to)
		}
	}
}
