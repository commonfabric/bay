package picker

import (
	"bytes"
	"unicode/utf8"
)

// Keys that only ReadText returns.
const (
	KeyShiftTab   = -15
	KeyWordDelete = -16 // Ctrl-W, or Option with Backspace
	KeyPasteStart = -17 // the keys up to KeyPasteEnd are pasted text
	KeyPasteEnd   = -18
	KeyUnknown    = -100
	// KeyOption less a character is that character typed with Option held.
	KeyOption = -1000
)

// ReadText returns the next key as Read does, for a line that a person types
// text in. It also returns characters outside ASCII and the keys above.
func (r *keyReader) ReadText() int {
	if len(r.buf) == 0 && !r.more() {
		return KeyEOF
	}
	switch b := r.buf[0]; {
	case b == 0x17:
		return r.take(1, KeyWordDelete)
	case b >= utf8.RuneSelf:
		for !utf8.FullRune(r.buf) && r.more() {
		}
		c, size := utf8.DecodeRune(r.buf)
		if c == utf8.RuneError {
			return r.take(size, KeyUnknown)
		}
		return r.take(size, int(c))
	case b != 0x1b || len(r.buf) == 1:
		return r.read()
	}
	switch b := r.buf[1]; {
	case b == 0x7f:
		return r.take(2, KeyWordDelete)
	case b == '[':
		return r.sequence()
	case b > ' ' && b < 0x7f:
		return r.take(2, KeyOption-int(b))
	}
	return r.read()
}

// sequence returns the key of the escape sequence that the buffer starts
// with. A sequence ends at the first byte from '@' to '~' after its '['.
func (r *keyReader) sequence() int {
	end := -1
	for {
		end = bytes.IndexFunc(r.buf[2:], func(c rune) bool { return c >= '@' && c <= '~' })
		if end >= 0 || !r.more() {
			break
		}
	}
	if end < 0 {
		return r.take(len(r.buf), KeyUnknown)
	}
	size := 2 + end + 1
	switch string(r.buf[2:size]) {
	case "Z":
		return r.take(size, KeyShiftTab)
	case "200~":
		return r.take(size, KeyPasteStart)
	case "201~":
		return r.take(size, KeyPasteEnd)
	}
	if size > 4 || size == 4 && r.buf[3] != '~' {
		return r.take(size, KeyUnknown)
	}
	return r.read()
}

// take removes the first size bytes of the buffer and returns key.
func (r *keyReader) take(size, key int) int {
	r.buf = r.buf[size:]
	return key
}

// more reads more bytes into the buffer, and reports whether any came.
func (r *keyReader) more() bool {
	tmp := make([]byte, 256)
	n, err := r.in.Read(tmp)
	r.buf = append(r.buf, tmp[:n]...)
	return n > 0 && err == nil
}
