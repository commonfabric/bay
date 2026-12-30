package docket

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ParseKeys turns bytes read from the terminal into key names, and returns
// the bytes at the end that are the start of a key whose remainder has not
// arrived. The caller puts those bytes in front of its next read.
//
// A printable character is named by itself. The other names are "enter",
// "esc", "tab", "backspace", "up", "down", "ctrl-c" and "f5" to "f12". A press of the left mouse
// button is "click:", its line, ":" and its column, both counted from 0, and its release is
// "release:" with the line and column where it was released. The wheel is "wheelup"
// or "wheeldown". A terminal that reports when it gains and loses the
// keyboard sends "focus-in" and "focus-out". Every other key and mouse
// report produces no name.
func ParseKeys(input string) (keys []string, rest string) {
	if input == "\x1b" {
		// Nothing came with it, so the Escape key was pressed.
		return []string{"esc"}, ""
	}
	for input != "" {
		switch c := input[0]; {
		case c == '\x1b':
			name, used, complete := parseEscape(input)
			if !complete {
				return keys, input
			}
			if name != "" {
				keys = append(keys, name)
			}
			input = input[used:]
			continue
		case c == '\r' || c == '\n':
			keys = append(keys, "enter")
		case c == '\x7f' || c == '\b':
			keys = append(keys, "backspace")
		case c == '\x03':
			keys = append(keys, "ctrl-c")
		case c == '\t':
			keys = append(keys, "tab")
		case c < ' ':
		default:
			if !utf8.FullRuneInString(input) {
				return keys, input
			}
			r, size := utf8.DecodeRuneInString(input)
			if r != utf8.RuneError {
				keys = append(keys, string(r))
			}
			input = input[size:]
			continue
		}
		input = input[1:]
	}
	return keys, ""
}

// parseEscape reads the key at the start of input, which begins with the
// escape character. It returns the key's name, or "" for a key that has
// none, and how many bytes the key takes. complete is false when the key's
// last bytes have not arrived.
func parseEscape(input string) (name string, used int, complete bool) {
	if len(input) == 1 {
		return "", 0, false
	}
	switch input[1] {
	case 'O':
		if len(input) < 3 {
			return "", 0, false
		}
		return arrow(input[2]), 3, true
	case '[':
		// The sequence ends at the first byte from '@' to '~'.
		for k := 2; k < len(input); k++ {
			if input[k] >= '@' && input[k] <= '~' {
				body, final := input[2:k], input[k]
				if strings.HasPrefix(body, "<") {
					return mouse(body[1:], final), k + 1, true
				}
				if body == "" && final == 'I' {
					return "focus-in", k + 1, true
				}
				if body == "" && final == 'O' {
					return "focus-out", k + 1, true
				}
				if body == "" {
					return arrow(final), k + 1, true
				}
				if final == '~' {
					return functionKey(body), k + 1, true
				}
				return "", k + 1, true
			}
		}
		return "", 0, false
	}
	// Escape followed by another character is that key with Option held.
	_, size := utf8.DecodeRuneInString(input[1:])
	return "", 1 + size, true
}

// functionKey names F5 to F11, which the view's tmux keys send, from the
// number a terminal reports for them.
func functionKey(number string) string {
	return map[string]string{"15": "f5", "17": "f6", "18": "f7", "19": "f8", "20": "f9", "21": "f10", "23": "f11", "24": "f12"}[number]
}

func arrow(final byte) string {
	switch final {
	case 'A':
		return "up"
	case 'B':
		return "down"
	}
	return ""
}

// mouse names a mouse report from its fields "button;column;line" and its
// last byte, which is 'M' for a press and 'm' for a release.
func mouse(fields string, final byte) string {
	parts := strings.Split(fields, ";")
	if len(parts) != 3 {
		return ""
	}
	column, err := strconv.Atoi(parts[1])
	if err != nil {
		return ""
	}
	line, err := strconv.Atoi(parts[2])
	if err != nil {
		return ""
	}
	if final == 'm' {
		if parts[0] == "0" {
			return fmt.Sprintf("release:%d:%d", line-1, column-1)
		}
		return ""
	}
	switch parts[0] {
	case "0":
		return fmt.Sprintf("click:%d:%d", line-1, column-1)
	case "64":
		return "wheelup"
	case "65":
		return "wheeldown"
	}
	return ""
}

// DoubleClickTime is the longest time between the two presses of a double
// click.
const DoubleClickTime = 500 * time.Millisecond

// DoubleClicks finds the double clicks among the names ParseKeys gives.
type DoubleClicks struct {
	line, column int
	at           time.Time // when the last press came; zero when the next press cannot end a double click
}

// Name returns the name of a key that was read at the given time. The
// second press of a double click is "double:", its line, ":" and its
// column; every other key keeps its name. The two presses are on one line,
// at most one column apart, with no key or turn of the wheel between them.
func (d *DoubleClicks) Name(key string, at time.Time) string {
	place, ok := strings.CutPrefix(key, "click:")
	if !ok {
		// The first press can bring the keyboard to the list, which is
		// reported between the presses, as the button's release is.
		if !strings.HasPrefix(key, "release:") && key != "focus-in" {
			d.at = time.Time{}
		}
		return key
	}
	var line, column int
	if _, err := fmt.Sscanf(place, "%d:%d", &line, &column); err != nil {
		return key
	}
	if !d.at.IsZero() && at.Sub(d.at) <= DoubleClickTime && line == d.line && max(column-d.column, d.column-column) <= 1 {
		d.at = time.Time{}
		return "double:" + place
	}
	d.line, d.column, d.at = line, column, at
	return key
}
