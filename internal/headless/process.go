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
	return pid > 0 && ok && !start.IsZero() && !p.Zombie && p.Start.Equal(start)
}

// Grow the set from living members of the tree, including children
// already reparented after the program exited.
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
	changed := false
	add := func(p occupant.Process) {
		if p.Start.Equal(known[p.PID]) {
			return
		}
		known[p.PID] = p.Start
		queue = append(queue, p)
		changed = true
	}
	scanned := make(map[int]bool)
	scanGroup := func(pgid int, start time.Time) {
		if scanned[pgid] {
			return
		}
		scanned[pgid] = true
		for _, member := range members[pgid] {
			if !member.Start.Before(start) {
				add(member)
			}
		}
	}
	for pgid, start := range groups {
		leader, hasLeader := table[pgid]
		if pgid == runnerGroup || len(members[pgid]) == 0 || (hasLeader && (leader.PGID != pgid || !leader.Start.Equal(start))) {
			delete(groups, pgid)
			changed = true
			continue
		}
		scanGroup(pgid, start)
	}
	for i := 0; i < len(queue); i++ {
		p := queue[i]
		for _, child := range children[p.PID] {
			add(child)
		}
		leader, ok := table[p.PGID]
		if groups == nil || scanned[p.PGID] || p.PGID == runnerGroup || !ok || leader.PGID != leader.PID ||
			leader.Start.Before(roundStart.Truncate(time.Second)) {
			continue
		}
		groups[p.PGID] = leader.Start
		changed = true
		scanGroup(p.PGID, leader.Start)
	}
	return changed
}
