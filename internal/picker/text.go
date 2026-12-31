package picker

import (
	"bytes"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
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

// pasteEnd is what the terminal sends after pasted text.
const pasteEnd = "\x1b[201~"

// The rest of a key that starts with an escape byte comes within escapeWait.
// In a paste, the text after such a byte comes within pasteWait.
const (
	escapeWait = 50 * time.Millisecond
	pasteWait  = 500 * time.Millisecond
)

// ReadText returns the next key as Read does, for a line that a person types
// text in. It also returns characters outside ASCII and the keys above.
func (r *keyReader) ReadText() int {
	if len(r.buf) == 0 && !r.more() {
		return KeyEOF
	}
	if r.pasting {
		if key, ok := r.pasted(); ok {
			return key
		}
	}
	if r.buf[0] == 0x1b && len(r.buf) == 1 && r.waits(escapeWait) {
		r.more()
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

// pasted returns the next key of a paste, when its first byte has a meaning of
// its own there. An escape byte or a Ctrl-C with more text after it is part of
// the paste and is ignored. With nothing after it, it is a key that the person
// pressed. A carriage return and a line feed together are one Enter.
func (r *keyReader) pasted() (key int, ok bool) {
	b, afterReturn := r.buf[0], r.returned
	r.returned = b == '\r'
	switch b {
	case '\n':
		if afterReturn {
			return r.take(1, KeyUnknown), true
		}
	case 0x03:
		if len(r.buf) > 1 || r.waits(pasteWait) {
			return r.take(1, KeyUnknown), true
		}
	case 0x1b:
		for len(r.buf) < len(pasteEnd) && strings.HasPrefix(pasteEnd, string(r.buf)) && r.waits(pasteWait) && r.more() {
		}
		switch {
		case bytes.HasPrefix(r.buf, []byte(pasteEnd)):
			r.pasting = false
			return r.take(len(pasteEnd), KeyPasteEnd), true
		case len(r.buf) == 1:
			return r.take(1, KeyEscape), true
		}
		return r.take(1, KeyUnknown), true
	}
	return 0, false
}

// Drop forgets the keys typed and not yet read.
func (r *keyReader) Drop() {
	r.pasting = false
	for r.buf = nil; r.Waiting() && r.more(); r.buf = nil {
	}
}

// Waiting reports whether keys were typed that are not yet read.
func (r *keyReader) Waiting() bool {
	return len(r.buf) > 0 || r.waits(0)
}

// waits reports whether input that is not in the buffer comes within d.
func (r *keyReader) waits(d time.Duration) bool {
	f, ok := r.in.(*os.File)
	if !ok {
		return false
	}
	fds := []unix.PollFd{{Fd: int32(f.Fd()), Events: unix.POLLIN}}
	n, err := unix.Poll(fds, int(d.Milliseconds()))
	return err == nil && n > 0 && fds[0].Revents&unix.POLLIN != 0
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
		r.pasting, r.returned = true, false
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
