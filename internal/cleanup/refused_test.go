package cleanup

import (
	"testing"

	"github.com/commonfabric/bay/internal/engine"
	"github.com/commonfabric/bay/internal/manifest"
)

// A refused close is recorded as a short reason that is the same on each
// pass while the refusal lasts, so the record is written once.
func TestARefusedCloseIsRecordedOnce(t *testing.T) {
	for _, refused := range []*engine.NotOwnerError{
		{What: "the bay labs:b1", Dock: "labs"},
		{What: "the bay labs:b1", Dock: "labs", Unanswered: true},
	} {
		first, second := refusedBlock(refused), refusedBlock(refused)
		if first.Kind != manifest.BlockSession || len(first.Detail) > 24 || !first.Same(second) {
			t.Errorf("%+v, then %+v", first, second)
		}
	}
}
