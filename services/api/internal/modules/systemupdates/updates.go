// Package systemupdates exchanges bounded intents with the installer. No
// server process runs commands, downloads software, or writes trusted state.
package systemupdates

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

type Command struct {
	Action      string `json:"action" enum:"check,preferences,install,schedule,cancel"`
	Version     string `json:"version,omitempty" maxLength:"64"`
	ScheduledAt string `json:"scheduled_at,omitempty" maxLength:"40"`
	Checks      *bool  `json:"checks,omitempty"`
	Automatic   *bool  `json:"automatic,omitempty"`
}

type UpdateHistoryItem struct {
	Version string `json:"version"`
	At      string `json:"at"`
	Phase   string `json:"phase"`
	Error   string `json:"error"`
}

type UpdateStatus struct {
	Enabled     bool                `json:"enabled"`
	Current     string              `json:"current"`
	Latest      string              `json:"latest"`
	Notes       string              `json:"notes"`
	Security    bool                `json:"security"`
	Checks      bool                `json:"checks"`
	Automatic   bool                `json:"automatic"`
	Phase       string              `json:"phase"`
	ScheduledAt string              `json:"scheduled_at"`
	CheckedAt   string              `json:"checked_at"`
	Error       string              `json:"error"`
	History     []UpdateHistoryItem `json:"history" nullable:"false"`
}

var (
	ErrConflict    = errors.New("update in progress or stale release")
	ErrInput       = errors.New("invalid update command")
	ErrUnavailable = errors.New("update worker unavailable")
)

func (c Command) validate(s UpdateStatus) error {
	if s.Error == "recovery_failed" {
		return ErrConflict
	}
	switch s.Phase {
	case "scheduled":
		if c.Action != "cancel" {
			return ErrConflict
		}
	case "idle", "failed", "rolled_back", "succeeded":
		if c.Action == "cancel" {
			return ErrConflict
		}
	default:
		return ErrConflict
	}
	if c.Action != "preferences" && (c.Checks != nil || c.Automatic != nil) || c.Action != "schedule" && c.ScheduledAt != "" {
		return ErrInput
	}
	if c.Action != "install" && c.Action != "schedule" && c.Version != "" {
		return ErrInput
	}
	switch c.Action {
	case "preferences":
		if c.Checks == nil || c.Automatic == nil || !*c.Checks && *c.Automatic {
			return ErrInput
		}
	case "install", "schedule":
		if s.Latest == "" || c.Version != s.Latest {
			return ErrConflict
		}
		if c.Action == "schedule" {
			when, err := time.Parse(time.RFC3339, c.ScheduledAt)
			if delay := time.Until(when); err != nil || delay <= 0 || delay > 366*24*time.Hour {
				return ErrInput
			}
		}
	case "check", "cancel":
	default:
		return ErrInput
	}
	return nil
}

// Request takes the same short directory lock as the worker when it changes
// revisions. The worker never holds it over a download or maintenance.
func Request(cmd *Command) (UpdateStatus, error) {
	s := UpdateStatus{History: []UpdateHistoryItem{}}
	dir := os.Getenv("MERQA_UPDATE_DIR")
	if dir == "" {
		if cmd != nil {
			return s, ErrUnavailable
		}
		return s, nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return s, err
	}
	defer d.Close()
	if err = syscall.Flock(int(d.Fd()), syscall.LOCK_EX); err != nil {
		return s, err
	}
	state := struct {
		*UpdateStatus
		Revision string `json:"revision"`
	}{UpdateStatus: &s}
	raw, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil || json.Unmarshal(raw, &state) != nil || state.Revision == "" || s.Current == "" {
		return s, ErrUnavailable
	}
	s.Enabled = true
	inbox := filepath.Join(dir, "inbox")
	target := filepath.Join(inbox, "request")
	if _, err = os.Lstat(target); err == nil {
		s.Phase = "queued"
	} else if !os.IsNotExist(err) {
		return s, err
	}
	if cmd == nil {
		return s, nil
	}
	if err = cmd.validate(s); err != nil {
		return s, err
	}
	f, err := os.CreateTemp(inbox, "intent-")
	if err != nil {
		return s, err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(struct {
		*Command
		Revision string `json:"revision"`
	}{cmd, state.Revision})
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return s, err
	}
	if err = os.Link(f.Name(), target); err != nil {
		if os.IsExist(err) {
			return s, ErrConflict
		}
		return s, err
	}
	s.Phase = "queued"
	return s, nil
}
