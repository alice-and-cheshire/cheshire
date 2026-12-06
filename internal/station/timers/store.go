// Package timers is the speaker's timers, alarms and reminders: they ring without the network and without
// the hub (design §4.3). Store keeps alarms and reminders on disk, Scheduler
// schedules the firings; what to do when one fires (display, event to the hub)
// is decided by the caller through Hooks.
package timers

import (
	"encoding/json"
	"errors"
	"os"

	"github.com/alice-and-cheshire/cheshire/internal/fsx"
)

// Kinds of schedules (SetTimer.kind).
const (
	KindTimer    = "timer"
	KindAlarm    = "alarm"
	KindReminder = "reminder"
)

// DefaultPath is the schedules file on the speaker.
const DefaultPath = "/data/cheshire/timers.json"

// Record is one schedule. The JSON format matches the old timers.json: the file
// survives a cheshired update.
type Record struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"` // timer | alarm | reminder
	At    int64  `json:"at"`   // deadline (for a repeat, the nearest regular time), unix
	Label string `json:"label"`
	// Weekdays is the weekday repeat, ISO 1..7; empty means a one-off.
	Weekdays []int `json:"weekdays,omitempty"`
	// TimeOfDay is the time of day of a repeat, seconds since midnight in the station's zone: the next time is
	// computed from it, not from At (At shifts after the night the clocks change).
	TimeOfDay int `json:"time_of_day,omitempty"`
	// Snooze is the snoozed ring ("9 more minutes"), unix; 0 means none. Rings before At.
	Snooze int64 `json:"snooze,omitempty"`
}

// persistent reports whether a record survives a reboot. Timers are short and losing them does no harm, while
// the morning alarm matters most.
func (r Record) persistent() bool { return r.Kind != KindTimer }

// Store is timers.json with alarms and reminders.
type Store struct {
	path string
}

// NewStore uses the file path ("" means DefaultPath).
func NewStore(path string) *Store {
	if path == "" {
		path = DefaultPath
	}
	return &Store{path: path}
}

// Load returns the saved schedules; no file means empty without an error.
func (s *Store) Load() ([]Record, error) {
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var recs []Record
	if err := json.Unmarshal(raw, &recs); err != nil {
		return nil, err
	}
	return recs, nil
}

// Save writes the alarms and reminders of recs (timers are dropped) atomically and through to the disk:
// neither an interrupted write nor a pulled plug may erase the morning alarm.
func (s *Store) Save(recs []Record) error {
	keep := make([]Record, 0, len(recs))
	for _, r := range recs {
		if r.persistent() {
			keep = append(keep, r)
		}
	}
	raw, err := json.MarshalIndent(keep, "", " ")
	if err != nil {
		return err
	}
	return fsx.WriteFileAtomic(s.path, raw)
}
