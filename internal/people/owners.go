// owners.go records whose schedules are whose: a timer, alarm or reminder set by a recognised
// voice remembers who set it. When it fires it then calls the person by name («Глаша,
// напоминание: …»), and «мои напоминания» shows only theirs (stationtools, mine=true).
//
// The station does not and must not know about people (its proto is a schedule, not a person), so
// the label lives on the hub: device_id + schedule id → profile id. The name is taken from the profile
// when it fires: a deleted profile means no label. Labels are persisted (OwnerBackend,
// people.go: the hub's store or the file CHESHIRE_VOICE_DIR/owners/schedules.json) because
// the station keeps alarms across reboots, and after a restart the hub must remember their owners.
package people

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/fsx"
)

// ownerGrace is how long a label lives even if the schedule is not in the station's list: SetTimer
// goes out before the station sends a new TimersListed.
const ownerGrace = time.Minute

// ScheduleOwner is who set a schedule.
type ScheduleOwner struct {
	Person   string    `json:"person"` // voice profile id
	Kind     string    `json:"kind"`
	Deadline time.Time `json:"deadline"` // when it fires (the first time)
	SetAt    time.Time `json:"set_at"`
}

// Owners are labels per station; a nil backend means in memory only (tests).
type Owners struct {
	backend OwnerBackend
	log     *slog.Logger

	mu    sync.Mutex
	byDev map[string]map[string]ScheduleOwner
}

// NewOwners loads labels from backend.
func NewOwners(backend OwnerBackend, log *slog.Logger) *Owners {
	o := &Owners{backend: backend, log: log, byDev: map[string]map[string]ScheduleOwner{}}
	if backend == nil {
		return o
	}
	all, err := backend.LoadOwners()
	if err != nil {
		log.Warn("schedule owners unreadable", "err", err)
	}
	if all != nil {
		o.byDev = all
	}
	return o
}

// fileOwners keeps labels in one JSON file.
type fileOwners struct{ path string }

// ownerFile is the file backend; an empty voiceDir gives nil.
func ownerFile(voiceDir string) OwnerBackend {
	if voiceDir == "" {
		return nil
	}
	return fileOwners{path: filepath.Join(voiceDir, "owners", "schedules.json")}
}

// LoadOwners reads the file; no file means empty, a broken one is an error with the path.
func (f fileOwners) LoadOwners() (map[string]map[string]ScheduleOwner, error) {
	data, err := os.ReadFile(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	var out map[string]map[string]ScheduleOwner
	if err == nil {
		err = json.Unmarshal(data, &out)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", f.path, err)
	}
	return out, nil
}

// SaveOwners writes the whole file (atomically).
func (f fileOwners) SaveOwners(all map[string]map[string]ScheduleOwner) error {
	data, err := json.Marshal(all)
	if err == nil {
		err = fsx.WriteFileAtomic(f.path, data)
	}
	return err
}

// Set records that a person set schedule id on station device.
func (o *Owners) Set(device, id string, ow ScheduleOwner) {
	o.mu.Lock()
	defer o.mu.Unlock()
	m := o.byDev[device]
	if m == nil {
		m = map[string]ScheduleOwner{}
		o.byDev[device] = m
	}
	m[id] = ow
	o.saveLocked()
}

// Get returns whose schedule it is; false means nobody's.
func (o *Owners) Get(device, id string) (ScheduleOwner, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	ow, ok := o.byDev[device][id]
	return ow, ok
}

// All returns the station's labels: schedule id → profile id.
func (o *Owners) All(device string) map[string]string {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make(map[string]string, len(o.byDev[device]))
	for id, ow := range o.byDev[device] {
		out[id] = ow.Person
	}
	return out
}

// Drop: the schedule was removed.
func (o *Owners) Drop(device, id string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, ok := o.byDev[device][id]; !ok {
		return
	}
	delete(o.byDev[device], id)
	o.saveLocked()
}

// DropPerson: the person was forgotten, and their labels too.
func (o *Owners) DropPerson(person string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	changed := false
	for _, m := range o.byDev {
		for id, ow := range m {
			if ow.Person == person {
				delete(m, id)
				changed = true
			}
		}
	}
	if changed {
		o.saveLocked()
	}
}

// Prune: the station sent its schedule list (their ids), and labels of those not in it go away.
// Except fresh ones (ownerGrace) and those that fired recently: a one-off timer leaves the list while still
// ringing, and its owner must be named.
func (o *Owners) Prune(device string, ids []string, now time.Time, ringStale time.Duration) {
	present := make(map[string]bool, len(ids))
	for _, id := range ids {
		present[id] = true
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	changed := false
	for id, ow := range o.byDev[device] {
		switch {
		case present[id], now.Sub(ow.SetAt) < ownerGrace:
			continue
		case ow.Deadline.Before(now) && now.Sub(ow.Deadline) < ringStale:
			continue
		}
		delete(o.byDev[device], id)
		changed = true
	}
	if changed {
		o.saveLocked()
	}
}

func (o *Owners) saveLocked() {
	if o.backend == nil {
		return
	}
	if err := o.backend.SaveOwners(o.byDev); err != nil {
		o.log.Warn("schedule owners not saved", "err", err)
	}
}
