package quota

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Candidate is a login an agent can start under.
type Candidate struct {
	// Program is the agent program of the login ("claude", "codex", or
	// "antigravity"). Empty defaults to "claude".
	Program string
	// Account is the login's name in the config's accounts table, or ""
	// for the program's default login when no account names its folder.
	Account string
	// Login is the login's folder, an absolute path.
	Login string
}

// FreshFor is how old a reading may be and still be used without asking
// the login again.
const FreshFor = time.Hour

// FullAt is the share used at which a login counts as nearly full: it is
// chosen only when every login is at least this full.
const FullAt = 90.0

// Choice is the login chosen, with the readings it was chosen from.
type Choice struct {
	Candidate
	Reading Reading
	// Readings holds the reading used for each candidate login that had
	// one, keyed by login folder.
	Readings map[string]Reading
	// Problems says, for each candidate with no reading, why.
	Problems map[string]error
}

// Chooser chooses the login an agent starts under.
type Chooser struct {
	Store Store
	// Request asks a login for its usage when its stored reading is
	// missing or older than FreshFor. Nil uses stored readings only.
	Request func(ctx context.Context, cand Candidate) (Reading, error)
	Now     func() time.Time
}

// Choose returns the login to start under: of the logins less than FullAt
// used, the one whose weekly quota resets soonest; when every login is at
// least that full, the one least used. A login whose reading no longer says
// how much is used is chosen before a full one only, so that its agent gives
// a new reading. A login with no reading, even after asking it, is not
// chosen. ok is false when no candidate has a reading.
func (c Chooser) Choose(ctx context.Context, cands []Candidate) (Choice, bool) {
	now := time.Now()
	if c.Now != nil {
		now = c.Now()
	}
	stored, err := c.Store.Load()
	if err != nil {
		stored = map[string]Reading{}
	}
	ch := Choice{Readings: map[string]Reading{}, Problems: map[string]error{}}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, cand := range cands {
		r, ok := stored[cand.Login]
		if ok && now.Sub(r.ReadAt) < FreshFor {
			ch.Readings[cand.Login] = r
			continue
		}
		if c.Request == nil {
			if ok {
				ch.Readings[cand.Login] = r
			} else {
				ch.Problems[cand.Login] = fmt.Errorf("no reading")
			}
			continue
		}
		wg.Add(1)
		go func(cand Candidate, old Reading, hadOld bool) {
			defer wg.Done()
			r, err := c.Request(ctx, cand)
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				ch.Readings[cand.Login] = r
				_ = c.Store.Save(r)
			case hadOld:
				ch.Readings[cand.Login] = old
			default:
				ch.Problems[cand.Login] = err
			}
		}(cand, r, ok)
	}
	wg.Wait()

	best := -1
	for i, cand := range cands {
		r, ok := ch.Readings[cand.Login]
		if !ok {
			continue
		}
		if best < 0 || better(r, ch.Readings[cands[best].Login], now) {
			best = i
		}
	}
	if best < 0 {
		return ch, false
	}
	ch.Candidate = cands[best]
	ch.Reading = ch.Readings[cands[best].Login]
	return ch, true
}

// better reports whether login reading a is to be chosen over b.
func better(a, b Reading, now time.Time) bool {
	ua, ub := a.UsedAt(now), b.UsedAt(now)
	roomA, roomB := a.HasRoom(now), b.HasRoom(now)
	switch {
	case roomA != roomB:
		return roomA
	case !roomA:
		// A login whose use is not known counts as 0 here, before a full one.
		return ua < ub
	}
	ra, rb := a.NextReset(now), b.NextReset(now)
	if ra.IsZero() != rb.IsZero() {
		return !ra.IsZero()
	}
	if !ra.Equal(rb) {
		return ra.Before(rb)
	}
	return ua < ub
}
