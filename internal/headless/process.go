package headless

import (
	"time"

	"github.com/commonfabric/bay/internal/occupant"
)

type processTable map[int]occupant.Process

func (s Store) snapshot() (processTable, error) {
	processes, err := s.processes()
	if err != nil {
		return nil, err
	}
	table := make(processTable, len(processes))
	for _, p := range processes {
		table[p.PID] = p
	}
	return table, nil
}

func (table processTable) matches(pid int, start time.Time) bool {
	p, ok := table[pid]
	return pid > 0 && ok && !start.IsZero() && p.Start.Sub(start).Abs() <= time.Second
}

// Grow the set from living members of the tree, including children
// already reparented after the program exited.
func (table processTable) collect(known map[int]time.Time) {
	children := make(map[int][]occupant.Process)
	for _, p := range table {
		children[p.PPID] = append(children[p.PPID], p)
	}
	var queue []int
	for pid, start := range known {
		if table.matches(pid, start) {
			queue = append(queue, pid)
		}
	}
	for i := 0; i < len(queue); i++ {
		for _, p := range children[queue[i]] {
			if start, ok := known[p.PID]; ok && table.matches(p.PID, start) {
				continue
			}
			known[p.PID] = p.Start
			queue = append(queue, p.PID)
		}
	}
}
