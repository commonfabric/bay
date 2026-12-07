package cli

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/backup"
	"github.com/commonfabric/bay/internal/config"
)

func TestCheckBackup(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	on := config.BackupConfig{Repository: "/repo"}
	cases := []struct {
		name   string
		cfg    config.BackupConfig
		status *backup.Status
		ok     bool
		want   string
	}{
		{"not configured", config.BackupConfig{}, nil, true, ""},
		{"never made", on, nil, false, "no copy has been made yet"},
		{"failed", on, &backup.Status{LastSuccess: now.Add(-time.Hour), LastError: "restic backup: boom"}, false, "the last copy failed: restic backup: boom"},
		{"old", on, &backup.Status{LastSuccess: now.Add(-4 * time.Hour)}, false, "the last copy is 4h0m0s old"},
		{"recent", on, &backup.Status{LastSuccess: now.Add(-20 * time.Minute)}, true, "[OK] backup: last copy 20m0s ago"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if c.status != nil {
				if err := backup.WriteStatus(dir, *c.status); err != nil {
					t.Fatal(err)
				}
			}
			var out bytes.Buffer
			if ok := checkBackup(&out, c.cfg, dir, now); ok != c.ok {
				t.Errorf("ok = %v, want %v (%s)", ok, c.ok, out.String())
			}
			if !strings.Contains(out.String(), c.want) {
				t.Errorf("output %q, want it to contain %q", out.String(), c.want)
			}
		})
	}
}
