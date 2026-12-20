package occupant

import (
	"bytes"
	"fmt"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Arguments of the proc_info system call that ask for the path of a
// process's program file, as proc_pidpath(3) does.
const (
	procInfoCallPIDInfo  = 2
	procPIDPathInfo      = 11
	procPIDPathInfoBytes = 4 * unix.PathMax
)

// executable is the path of the program file that the process pid runs.
func executable(pid int) (string, error) {
	buf := make([]byte, procPIDPathInfoBytes)
	_, _, errno := unix.Syscall6(unix.SYS_PROC_INFO, procInfoCallPIDInfo, uintptr(pid), procPIDPathInfo,
		0, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if errno != 0 {
		return "", fmt.Errorf("the program file of pid %d: %w", pid, errno)
	}
	path, _, _ := bytes.Cut(buf, []byte{0})
	if len(path) == 0 {
		return "", fmt.Errorf("the program file of pid %d is unknown", pid)
	}
	return string(path), nil
}
