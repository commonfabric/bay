package occupant

import (
	"fmt"
	"os/exec"
	"strconv"
)

// executable is the path of the program file that the process pid runs.
// lsof lists the files mapped as a program's text in address order, and
// macOS maps the program file below its libraries.
func executable(pid int) (string, error) {
	out, err := exec.Command("lsof", "-a", "-p", strconv.Itoa(pid), "-d", "txt", "-F", "pn").Output()
	files, err := lsofResult(out, err)
	if err != nil {
		return "", err
	}
	if len(files[pid]) == 0 {
		return "", fmt.Errorf("the program file of pid %d is unknown", pid)
	}
	return files[pid][0], nil
}
