package monitor

import (
	"testing"
	"time"

	"github.com/commonfabric/bay/internal/backup"
	"github.com/commonfabric/bay/internal/config"
)

func TestBackupDue(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	on := config.BackupConfig{Repository: "/repo"}

	if backupDue(config.BackupConfig{}, dir, now) {
		t.Error("due with no repository configured")
	}
	if !backupDue(on, dir, now) {
		t.Error("not due when no copy was ever tried")
	}
	if err := backup.WriteStatus(dir, backup.Status{LastAttempt: now.Add(-30 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if backupDue(on, dir, now) {
		t.Error("due half an hour after the last attempt")
	}
	if !backupDue(on, dir, now.Add(31*time.Minute)) {
		t.Error("not due an hour after the last attempt")
	}
	if backupDue(config.BackupConfig{Repository: "/repo", IntervalMinutes: 120}, dir, now.Add(31*time.Minute)) {
		t.Error("due before a two-hour interval passed")
	}
}
