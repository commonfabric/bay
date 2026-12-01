package headless

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/commonfabric/bay/internal/config"
)

var ErrCloseBlocked = errors.New("the bay cannot be closed")

type closingBay struct {
	Worktree string    `json:"worktree"`
	BayID    string    `json:"bay_id"`
	PID      int       `json:"pid"`
	Start    time.Time `json:"start"`
	extra    fields
}

type closingBayJSON closingBay

func (c *closingBay) UnmarshalJSON(data []byte) error {
	return decode(data, (*closingBayJSON)(c), &c.extra)
}

func (c closingBay) MarshalJSON() ([]byte, error) {
	return encode(closingBayJSON(c), c.extra)
}

func (c closingBay) same(other closingBay) bool {
	return c.Worktree == other.Worktree && c.BayID == other.BayID &&
		c.PID == other.PID && c.Start.Equal(other.Start)
}

func (rs *records) closer(worktree, bay string) (closingBay, bool) {
	for _, mark := range rs.Closing {
		if mark.Worktree == worktree && mark.BayID == bay {
			return mark, true
		}
	}
	return closingBay{}, false
}

func (s Store) checkClosing(rs *records, worktree, bay string) error {
	mark, ok := rs.closer(worktree, bay)
	if !ok {
		return nil
	}
	table, err := s.snapshot()
	if err != nil {
		return err
	}
	if table.matches(mark.PID, mark.Start) {
		return fmt.Errorf("bay %q is closing", bay)
	}
	return nil
}

// BeginClose reserves the bay until the caller finishes removing it.
// Starting and reopening reviews check this reservation under the store lock.
func (s Store) BeginClose(worktree, bay string) (func() error, error) {
	worktree = config.ExpandPath(worktree)
	mark := closingBay{Worktree: worktree, BayID: bay, PID: os.Getpid()}
	err := s.update(func(rs *records) error {
		if err := s.checkClosing(rs, worktree, bay); err != nil {
			return err
		}
		var agents []Record
		for _, r := range rs.Agents {
			if sameBay(r, worktree, bay) {
				agents = append(agents, r)
			}
		}
		if err := s.refresh(agents); err != nil {
			return err
		}
		for _, r := range agents {
			for _, round := range r.Rounds {
				if round.Active() {
					return fmt.Errorf("agent %q has a round in progress; stop it first", r.Name)
				}
			}
		}
		table, err := s.snapshot()
		if err != nil {
			return err
		}
		mark.Start = table[mark.PID].Start
		if mark.Start.IsZero() {
			return fmt.Errorf("closer pid %d is missing from the process table", mark.PID)
		}
		rs.Closing = slices.DeleteFunc(rs.Closing, func(c closingBay) bool {
			return c.Worktree == worktree && c.BayID == bay
		})
		rs.Closing = append(rs.Closing, mark)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCloseBlocked, err)
	}
	return func() error {
		return s.update(func(rs *records) error {
			rs.Closing = slices.DeleteFunc(rs.Closing, func(c closingBay) bool { return c.same(mark) })
			return nil
		})
	}, nil
}
