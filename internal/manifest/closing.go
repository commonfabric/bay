package manifest

import "errors"

// closingClaimSeconds is how long a claim on a bay holds. A claim older
// than this was left by a cleanup that did not finish.
const closingClaimSeconds = 300

// ErrBayClosing is returned for a bay that cleanup is removing.
var ErrBayClosing = errors.New("this bay is being closed with its item; try again in a moment")

// BeingClosed reports whether cleanup has a claim on the bay at the given
// time, in unix seconds.
func (b *Bay) BeingClosed(now int64) bool {
	return b.ClosingSince != 0 && now-b.ClosingSince < closingClaimSeconds
}
