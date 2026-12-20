package occupant

import (
	"fmt"
	"os"
)

// executable is the path of the program file that the process pid runs.
// Linux adds " (deleted)" to the path of a file that was removed or
// replaced.
func executable(pid int) (string, error) {
	return os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
}
