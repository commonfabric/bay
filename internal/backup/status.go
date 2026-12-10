package backup

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// StatusFile is the record, in bay's data folder, of the last copies.
const StatusFile = "backup-status.json"

// Status records when copies were last tried, made and pruned.
type Status struct {
	LastAttempt time.Time `json:"last_attempt,omitzero"`
	LastSuccess time.Time `json:"last_success,omitzero"`
	LastPrune   time.Time `json:"last_prune,omitzero"`
	// LastError is why the last attempt failed; empty when it did not.
	LastError    string   `json:"last_error,omitempty"`
	LastSnapshot string   `json:"last_snapshot,omitempty"`
	Bays         int      `json:"bays,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
	// HeldSince is when the gate command began to hold the scheduled
	// copies; zero when the last one was not held.
	HeldSince time.Time `json:"held_since,omitzero"`
	LastHeld  time.Time `json:"last_held,omitzero"`
	// AlertID names the docket alert raised for the failures since the
	// last copy made; empty when none is raised.
	AlertID string `json:"alert_id,omitempty"`
}

// ReadStatus reads the status in dataDir. A missing file is an empty
// status.
func ReadStatus(dataDir string) (Status, error) {
	var s Status
	data, err := os.ReadFile(filepath.Join(dataDir, StatusFile))
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(data, &s)
}

// WriteStatus writes the status in dataDir.
func WriteStatus(dataDir string, s Status) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dataDir, StatusFile+".tmp")
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dataDir, StatusFile))
}

// Due reports whether a copy is due at now, every interval.
func (s Status) Due(now time.Time, interval time.Duration) bool {
	return now.Sub(s.LastAttempt) >= interval
}

// PruneDue reports whether old snapshots are due to be dropped at now.
// That is done once a day.
func (s Status) PruneDue(now time.Time) bool {
	return now.Sub(s.LastPrune) >= 24*time.Hour
}

// lock takes the lock that lets one copy be made at a time.
func lock(dataDir string) (unlock func(), err error) {
	f, err := os.OpenFile(filepath.Join(dataDir, "backup.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrBusy
		}
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}
