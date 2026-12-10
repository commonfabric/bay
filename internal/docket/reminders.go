package docket

import (
	"fmt"
	"sort"
	"time"
)

// How long a conversation waits on the person before it gets a reminder:
// ReminderWait when the person has not looked at the bay's window since
// the agent's last reply, and ReminderWaitSeen when the person has.
const (
	ReminderWait     = time.Hour
	ReminderWaitSeen = 4 * time.Hour
)

// MaxReminders is how many reminders the hotlist shows before its
// "+N more" row.
const MaxReminders = 3

// RemindMark begins a reminder's mark. The wait follows it, as in ↺3h.
const RemindMark = "↺"

// remindLevels are the waits at which a reminder's mark reaches each
// level after the first.
var remindLevels = []time.Duration{4 * time.Hour, 24 * time.Hour}

// Reminder is an item with a conversation that waits on the person: an
// agent's turn ended in one of its bays after the person's last prompt
// there, and the person has not answered since.
type Reminder struct {
	Item  string
	Since time.Time // when the agent's turn ended
}

// Level is how strong the reminder's mark is, from 1 to 3, as the wait
// grows.
func (r Reminder) Level(now time.Time) int {
	level := 1
	for _, d := range remindLevels {
		if now.Sub(r.Since) >= d {
			level++
		}
	}
	return level
}

// RemindStyle is the style of a reminder's mark at a level.
func RemindStyle(level int) string {
	return fmt.Sprintf("remind%d", max(1, min(level, len(remindLevels)+1)))
}

// WaitText says a wait in short: minutes under an hour, hours under two
// days, and days after that.
func WaitText(wait time.Duration) string {
	switch {
	case wait < time.Hour:
		return fmt.Sprintf("%dm", int(wait/time.Minute))
	case wait < 48*time.Hour:
		return fmt.Sprintf("%dh", int(wait/time.Hour))
	}
	return fmt.Sprintf("%dd", int(wait/(24*time.Hour)))
}

// Reminders lists the items whose conversation waits on the person, the
// longest wait first. An item has one when all of these hold:
//
//   - in a transcript of one of its bays where the person was seen to type
//     a prompt, an agent's turn ended after the person's last prompt
//     there; or the item was made by the session of a bay where the
//     person was seen to type, and an agent's turn ended in a transcript
//     of its bays that has no prompt of the person's;
//   - the person has typed no prompt in any of its bays since;
//   - since that end of turn, ReminderWait has passed, or ReminderWaitSeen
//     when a terminal has shown one of the item's bay windows since;
//   - fewer than AgeDays[0] weekdays have passed since it, after which the
//     age mark speaks for a conversation left that long, on the items
//     that show one;
//   - the person has not dismissed the reminder since it.
//
// touches and shown are keyed by dock/bay. dismissed gives, for each
// item, when the person last dismissed its reminder; a dismissal under an
// old name of the item counts. The root item and closed items have none.
// Which items the hotlist holds is not looked at here.
func Reminders(items map[string]Item, touches map[string]Touch, events Events, shown, dismissed map[string]time.Time, now time.Time) []Reminder {
	var out []Reminder
	for name, item := range items {
		refs := item.BayRefs()
		if item.Status != "open" || name == RootItem || len(refs) == 0 {
			continue
		}
		var person, waits, unasked, seen time.Time
		for _, ref := range refs {
			person = later(person, touches[ref].Person)
			waits = later(waits, touches[ref].Waits)
			unasked = later(unasked, touches[ref].Unasked)
			seen = later(seen, shown[ref])
		}
		if waits.IsZero() && madeInConversation(item, touches, events) {
			waits = unasked
		}
		if waits.IsZero() || !waits.After(person) || Weekdays(waits, now) >= float64(AgeDays[0]) {
			continue
		}
		var d time.Time
		for _, n := range append([]string{name}, item.Aliases...) {
			d = later(d, dismissed[n])
		}
		if !d.IsZero() && !d.Before(waits) {
			continue
		}
		wait := ReminderWait
		if seen.After(waits) {
			wait = ReminderWaitSeen
		}
		if now.Sub(waits) < wait {
			continue
		}
		out = append(out, Reminder{Item: name, Since: waits})
	}
	sort.Slice(out, func(a, b int) bool {
		if !out[a].Since.Equal(out[b].Since) {
			return out[a].Since.Before(out[b].Since)
		}
		return out[a].Item < out[b].Item
	})
	return out
}

// madeInConversation reports whether the item was made by the session of
// a bay where the person was seen to type a prompt.
func madeInConversation(item Item, touches map[string]Touch, events Events) bool {
	for _, n := range append([]string{item.Name}, item.Aliases...) {
		if ref := events.madeIn[n]; ref != "" && !touches[ref].Typed.IsZero() {
			return true
		}
	}
	return false
}
