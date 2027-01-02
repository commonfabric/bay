//go:build !linux

package cli

import "golang.org/x/sys/unix"

// forgetTyped drops what was typed at the terminal fd and not read yet. It
// does nothing for what is not a terminal.
func forgetTyped(fd int) { _ = unix.IoctlSetPointerInt(fd, unix.TIOCFLUSH, unix.TCIFLUSH) }
