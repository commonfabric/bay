// Package keymenu shows a small menu whose choices are single keys, in the
// popup of a key that waits for a second key.
package keymenu

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/commonfabric/bay/internal/picker"
	"golang.org/x/term"
)

// Row is one choice: its key, and the columns that say what it is.
type Row struct {
	Key   string
	Cells []string
}

// Menu is what the popup shows.
type Menu struct {
	Title    string
	Rows     []Row
	Problems []string // faults to tell the person, above the foot
	Foot     []string // the other keys, one line each
}

// Lines returns the menu as lines of at most width characters, and at most
// height lines. Rows that do not fit are left out, and a line says how many.
func (m Menu) Lines(width, height int) []string {
	var below []string
	if len(m.Problems) > 0 {
		below = append(below, "")
	}
	for _, p := range m.Problems {
		below = append(below, wrap(p, width-4)...)
	}
	below = append(below, "")
	below = append(below, m.Foot...)

	var out []string
	if m.Title != "" {
		out = append(out, m.Title, "")
	}

	rows, more := m.Rows, 0
	if room := max(height-len(out)-len(below), 1); len(rows) > room {
		rows, more = rows[:room-1], len(rows)-room+1
	}
	var widths []int
	for _, r := range rows {
		for k, cell := range r.Cells {
			if k == len(widths) {
				widths = append(widths, 0)
			}
			widths[k] = max(widths[k], len([]rune(cell)))
		}
	}
	for _, r := range rows {
		line := fmt.Sprintf("%-3s", r.Key)
		for k, cell := range r.Cells {
			line += fmt.Sprintf("%-*s  ", widths[k], cell)
		}
		out = append(out, line)
	}
	if more > 0 {
		out = append(out, fmt.Sprintf("   and %d more", more))
	}
	out = append(out, below...)
	for k, line := range out {
		out[k] = cut(strings.TrimRight("  "+line, " "), width)
	}
	return out
}

func cut(line string, width int) string {
	if r := []rune(line); width > 0 && len(r) > width {
		return string(r[:width-1]) + "…"
	}
	return line
}

func wrap(text string, width int) (lines []string) {
	line := ""
	for _, word := range strings.Fields(text) {
		if line != "" && len([]rune(line))+1+len([]rune(word)) > width {
			lines, line = append(lines, line), ""
		}
		line = strings.TrimSpace(line + " " + word)
	}
	return append(lines, line)
}

// Screen is a terminal that shows menus and reads one key at a time.
type Screen struct {
	in    *os.File
	out   io.Writer
	keys  *picker.KeyReader
	state *term.State
}

// Open prepares the terminal. Keys typed before it is called are kept.
func Open(in *os.File, out io.Writer) *Screen {
	s := &Screen{in: in, out: out, keys: picker.NewKeyReader(in)}
	if state, err := term.MakeRaw(int(in.Fd())); err == nil {
		s.state = state
	}
	fmt.Fprint(out, "\x1b[?25l")
	return s
}

// Close gives the terminal back as Open found it.
func (s *Screen) Close() {
	fmt.Fprint(s.out, "\x1b[?25h")
	if s.state != nil {
		_ = term.Restore(int(s.in.Fd()), s.state)
	}
}

// Show draws the lines in place of what was shown.
func (s *Screen) Show(lines []string) {
	fmt.Fprint(s.out, "\x1b[H\x1b[2J"+strings.Join(lines, "\r\n"))
}

// Tell shows a text until a key is pressed.
func (s *Screen) Tell(text string) {
	width, _ := s.Size()
	var lines []string
	for line := range strings.SplitSeq(text, "\n") {
		lines = append(lines, wrap(line, width-1)...)
	}
	s.Show(append(lines, "", "Press a key."))
	s.Key()
}

// Size returns the terminal's width and height.
func (s *Screen) Size() (width, height int) {
	width, height, err := term.GetSize(int(s.in.Fd()))
	if err != nil || width <= 0 || height <= 0 {
		return 80, 24
	}
	return width, height
}

// Key waits for a key. It returns the character typed, "enter", or "" when
// the person gives up with Escape or Ctrl-C, or the terminal has gone.
func (s *Screen) Key() string {
	for {
		switch k := s.keys.Read(); k {
		case picker.KeyEscape, picker.KeyCtrlC, picker.KeyEOF:
			return ""
		case picker.KeyEnter:
			return "enter"
		default:
			if k > ' ' {
				return string(rune(k))
			}
		}
	}
}
