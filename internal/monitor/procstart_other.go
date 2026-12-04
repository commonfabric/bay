//go:build !darwin && !linux

package monitor

import (
	"errors"
	"time"
)

// processStart is not known on this system. A process that holds no lock
// is then not taken for a monitor.
func processStart(pid int) (time.Time, error) {
	return time.Time{}, errors.New("process start times are not read on this system")
}
