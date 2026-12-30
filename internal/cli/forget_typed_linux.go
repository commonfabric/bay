package cli

import "golang.org/x/sys/unix"

// forgetTyped drops what was typed at the terminal fd and not read yet. It
// does nothing for what is not a terminal.
func forgetTyped(fd int) { _ = unix.IoctlSetInt(fd, unix.TCFLSH, unix.TCIFLUSH) }
