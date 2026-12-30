package cli

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/quota"
)

// bay quota says why a stopped login counts as full and when that ends,
// and after that says that its use is not known.
func TestQuotaOutput_Stop(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	until := now.Add(24 * time.Hour)
	stopped := quota.Reading{
		Program: "codex", Login: "/codex", UsedPercent: 100, ReadAt: now, Source: "session",
		Stop: &quota.Stop{Reason: "the workspace has no credits left", Until: until},
	}
	summaries := []programQuotaSummary{{
		Program:    "codex",
		Candidates: []quota.Candidate{{Program: "codex", Login: "/codex"}},
		Choice:     quota.Choice{Readings: map[string]quota.Reading{"/codex": stopped}},
	}}
	end := until.Local().Format("Mon Jan 2 15:04")
	for _, tc := range []struct {
		at      time.Time
		text    string
		not     string
		reading bool
	}{
		{now, "100% used  the workspace has no credits left; counts as full until " + end, "not known", true},
		{until, "not known  the workspace has no credits left; counted as full until " + end, "% used", false},
	} {
		var text, js strings.Builder
		writeQuotaText(&text, summaries, "", "", tc.at)
		if !strings.Contains(text.String(), tc.text) || strings.Contains(text.String(), tc.not) {
			t.Errorf("text = %q, want %q", text.String(), tc.text)
		}
		if err := writeQuotaJSON(&js, summaries, "", "", tc.at); err != nil {
			t.Fatal(err)
		}
		var out struct {
			Logins []struct {
				Reading *quota.Reading
				Stop    *quota.Stop
			}
		}
		if err := json.Unmarshal([]byte(js.String()), &out); err != nil {
			t.Fatal(err)
		}
		l := out.Logins[0]
		if l.Stop == nil || l.Stop.Reason != stopped.Stop.Reason || !l.Stop.Until.Equal(until) || (l.Reading != nil) != tc.reading {
			t.Errorf("JSON at %s = %s", tc.at, js.String())
		}
	}
}
