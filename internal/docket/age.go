package docket

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// AgeDays is how many weekdays an item in front goes untouched before it
// reaches each level of age, from level 1.
var AgeDays = []int{2, 4, 8, 16}

// ageMarks are the marks of the levels of age, from level 1.
var ageMarks = []string{"▁", "▃", "▅", "▇"}

// Touch is when work in a bay was last done.
type Touch struct {
	Person time.Time `json:"person"` // the person last typed a prompt
	Agent  time.Time `json:"agent"`  // an agent last worked, in a turn of at least activity.MinTurn
	// Typed is the last prompt the person was seen to type: one sent while
	// keys were pressed in the bay's window, or chosen in the agent's own
	// input box. A prompt nobody watched being sent is not counted.
	Typed time.Time `json:"typed"`
	// Waits is the last end of an agent's turn in one of the bay's
	// transcripts that the person typed in, when it came after the
	// person's last prompt in that transcript.
	Waits time.Time `json:"waits"`
	// Unasked is the last end of an agent's turn in one of the bay's
	// transcripts that has no prompt of the person's at all.
	Unasked time.Time `json:"unasked"`
}

// Age is how long an open goal in front has gone untouched.
type Age struct {
	Person time.Time // the person's last action, zero when none is known
	Agent  time.Time // an agent's last work, zero when none is known
	Since  time.Time // when the count started
	Level  int       // 0 to 4
}

// AgeMark returns the mark of a level of age and its style.
func AgeMark(level int) (mark, style string) {
	switch {
	case level <= 0:
		return "", ""
	case level >= len(ageMarks):
		return ageMarks[len(ageMarks)-1], "oldest"
	}
	return ageMarks[level-1], "age"
}

// Weekdays is how many weekdays passed from one time to another: the time
// between them without Saturdays and Sundays, in units of a day. A day is
// 24 hours by the wall clock, also when the clocks change.
func Weekdays(from, to time.Time) float64 {
	to = to.Local()
	from = from.Local()
	days := 0.0
	for day := from; day.Before(to); {
		y, m, d := day.Date()
		next := time.Date(y, m, d+1, 0, 0, 0, 0, time.Local)
		end := next
		if to.Before(next) {
			end = to
		}
		if wd := day.Weekday(); wd != time.Saturday && wd != time.Sunday {
			start := time.Date(y, m, d, 0, 0, 0, 0, time.Local)
			days += float64(end.Sub(day)) / float64(next.Sub(start))
		}
		day = next
	}
	return days
}

// Events is what docket's log says that the ages are worked out from.
type Events struct {
	closed   map[string]time.Time // when each item was last closed
	released map[string]time.Time // when a hold of each item was last released
	fronted  map[string]time.Time // when each item was last moved to front, except in bulk
	created  map[string]time.Time // when each item was created, except in bulk
	madeIn   map[string]string    // the bay, as dock/bay, whose session created each item, when docket recorded it
}

// bulk is how many items created, or given a level, in one minute are a
// bulk change. Such a change is not an action on any one of the items.
const bulk = 6

// LoadEvents reads docket's log. A log that cannot be read has no events.
func LoadEvents(stateDir string) Events {
	e := Events{closed: map[string]time.Time{}, released: map[string]time.Time{},
		fronted: map[string]time.Time{}, created: map[string]time.Time{}, madeIn: map[string]string{}}
	f, err := os.Open(filepath.Join(stateDir, "log.jsonl"))
	if err != nil {
		return e
	}
	defer f.Close()
	type change struct {
		event, name string
		at          time.Time
	}
	minutes := map[string][]change{}
	add := func(event, name string, at time.Time) {
		kind, _, _ := strings.Cut(event, " ")
		key := fmt.Sprint(kind, at.Unix()/60)
		minutes[key] = append(minutes[key], change{event, name, at})
	}
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scan.Scan() {
		var l struct {
			At    string `json:"at"`
			Event string `json:"event"`
			Name  string `json:"name"`
			Now   string `json:"now"`
			Bay   string `json:"bay"`
			// Paused is set on the release of a hold that paused the age.
			Paused bool `json:"paused"`
		}
		if json.Unmarshal(scan.Bytes(), &l) != nil {
			continue
		}
		at := stamp(l.At)
		switch l.Event {
		case "closed":
			e.closed[l.Name] = at
		case "released":
			if l.Paused {
				e.released[l.Name] = at
			}
		case "level":
			add("level "+l.Now, l.Name, at)
		case "reopened":
			e.fronted[l.Name] = at
		case "created":
			add("created", l.Name, at)
			if l.Bay != "" {
				e.madeIn[l.Name] = l.Bay
			}
		}
	}
	for _, made := range minutes {
		if len(made) >= bulk {
			continue
		}
		for _, c := range made {
			switch c.event {
			case "created":
				e.created[c.name] = c.at
			case "level front":
				e.fronted[c.name] = later(e.fronted[c.name], c.at)
			}
		}
	}
	return e
}

func stamp(text string) time.Time {
	at, _ := time.Parse(time.RFC3339, text)
	return at
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// Ages works out the age of every open goal in front that is not paused.
// The count starts at the last of: a prompt the person typed in one of the
// item's bays, an agent's work there, an answer, a trial's verdict or a
// decision dismissed or reversed, the item's creation, its move to front
// and the end of a hold on an item or a date. touches is keyed by
// dock/bay.
//
// A hold pauses the age while it names an open goal in front, which has
// an age of its own, or a date that has not come. Any other hold does not.
func Ages(items map[string]Item, touches map[string]Touch, events Events, now time.Time) map[string]Age {
	renames := Renames(items)
	ages := map[string]Age{}
	for name, item := range items {
		if item.Status != "open" || item.Kind == "area" || item.Level != "front" || name == RootItem {
			continue
		}
		// Docket's log names an item as it was named then.
		old := append([]string{name}, item.Aliases...)
		var age Age
		var ended time.Time
		paused := false
		for _, n := range old {
			age.Person = later(age.Person, events.created[n])
			age.Person = later(age.Person, events.fronted[n])
			ended = later(ended, events.released[n])
		}
		for _, q := range item.Questions {
			if !q.Open() && !q.Withdrawn && q.KindOf() != KindAlert {
				age.Person = later(age.Person, stamp(*q.Answered))
			}
		}
		for _, ref := range item.BayRefs() {
			age.Person = later(age.Person, touches[ref].Person)
			age.Agent = later(age.Agent, touches[ref].Agent)
		}
		for _, h := range item.Holds {
			if day, err := time.ParseInLocation(time.DateOnly, h.Until, time.Local); err == nil {
				if now.Before(day) {
					paused = true
				} else {
					ended = later(ended, day)
				}
			}
			if h.Item != "" {
				waited := items[Renamed(h.Item, renames)]
				if waited.Status == "open" && waited.Level == "front" && waited.Kind != "area" {
					paused = true
				}
				for _, n := range append([]string{h.Item, waited.Name}, waited.Aliases...) {
					if waited.Status == "closed" {
						ended = later(ended, events.closed[n])
					}
				}
			}
		}
		if paused {
			continue
		}
		age.Since = later(later(age.Person, age.Agent), ended)
		if age.Since.IsZero() {
			age.Since = stamp(item.Created)
		}
		days := Weekdays(age.Since, now)
		for _, d := range AgeDays {
			if days >= float64(d) {
				age.Level++
			}
		}
		ages[name] = age
	}
	return ages
}

// Levels returns the items whose age has reached a level, and the level.
func Levels(ages map[string]Age) map[string]int {
	levels := map[string]int{}
	for name, age := range ages {
		if age.Level > 0 {
			levels[name] = age.Level
		}
	}
	return levels
}
