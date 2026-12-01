package headless

import (
	"slices"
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
	return pid > 0 && ok && !start.IsZero() && !p.Zombie && p.Start.Equal(start)
}

func (table processTable) earlierBoot(start time.Time) bool {
	if start.IsZero() {
		return false
	}
	var oldest time.Time
	for _, p := range table {
		if !p.Start.IsZero() && (oldest.IsZero() || p.Start.Before(oldest)) {
			oldest = p.Start
		}
	}
	return !oldest.IsZero() && start.Before(oldest)
}

// Only a recorded, matching member in this snapshot can anchor discovery
// within a group. An empty or reused group cannot supply new identities.
func (table processTable) collect(known, groups map[int]time.Time, roundStart time.Time, runnerGroup int) bool {
	children := make(map[int][]occupant.Process)
	members := make(map[int][]occupant.Process)
	for _, p := range table {
		if !p.Zombie {
			children[p.PPID] = append(children[p.PPID], p)
			members[p.PGID] = append(members[p.PGID], p)
		}
	}
	var queue []occupant.Process
	for pid, start := range known {
		if table.matches(pid, start) {
			queue = append(queue, table[pid])
		}
	}
	anchors := len(queue)
	changed := false
	add := func(p occupant.Process) {
		if p.Start.Equal(known[p.PID]) {
			return
		}
		known[p.PID] = p.Start
		queue = append(queue, p)
		changed = true
	}
	for i := 0; i < len(queue); i++ {
		p := queue[i]
		for _, child := range children[p.PID] {
			add(child)
		}
		if i >= anchors || groups == nil || p.PGID == runnerGroup {
			continue
		}
		start := groups[p.PGID]
		if leader, ok := table[p.PGID]; ok {
			if leader.PGID != p.PGID || leader.Start.Before(roundStart.Truncate(time.Second)) {
				continue
			}
			start = leader.Start
		}
		if start.IsZero() || table.reusedGroup(p.PGID, start) {
			continue
		}
		groups[p.PGID] = start
		for _, member := range members[p.PGID] {
			if !member.Start.Before(start) {
				add(member)
			}
		}
	}
	return changed
}

func (table processTable) reusedGroup(pgid int, start time.Time) bool {
	leader, ok := table[pgid]
	return ok && (leader.PGID != pgid || !leader.Start.Equal(start))
}

func (table processTable) remaining(known, groups map[int]time.Time) []int {
	var live []int
	for pid, p := range table {
		if table.matches(pid, known[pid]) {
			live = append(live, pid)
		} else if start, ok := groups[p.PGID]; ok && !p.Zombie && !p.Start.Before(start) &&
			!table.reusedGroup(p.PGID, start) {
			// Report members of a group whose last anchor disappeared.
			// A PID seen only through this check is never signalled.
			live = append(live, pid)
		}
	}
	slices.Sort(live)
	return live
}
