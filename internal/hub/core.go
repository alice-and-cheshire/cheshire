// core.go — the station session layer: the registry, live sessions and what the UI knows about
// them (the station view and their logs), the HA face and the stations' devices in the HA
// registry. It exists before the agent: NewTurnRouter builds it together with the station services
// (schedules, quiet, speech, people, the HA snapshot), the agent's tools work with it, and the hub
// (Hub, the station turn) takes it from the router last, already with the agent. This way no part
// waits to be tied to another.
package hub

import (
	"log/slog"
	"sync"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
	"github.com/alice-and-cheshire/cheshire/internal/telemetry"
)

type core struct {
	log     *slog.Logger
	reg     *stations.Registry
	metrics *telemetry.Metrics // OTel instruments; nil in tests

	// mu — sessions, what the UI knows about the stations, and the HA face.
	mu       sync.Mutex
	sessions map[string]*stationSession // device_id → active
	views    map[string]*stationView    // what the UI knows about the stations (stationview.go)
	ha       haFace                     // the hub's HA face (haface.go): StartMQTT sets it in the background
	// haDev — device_ids of the stations in the HA registry (hadevices.go); it has its own lock.
	haDev haDevices
}

func newCore(log *slog.Logger, d Deps) *core {
	return &core{log: log, reg: d.Stations, metrics: d.Metrics, sessions: map[string]*stationSession{},
		views: map[string]*stationView{}, ha: faceOf(haNop{})}
}

// stationVolume — the station's volume from the last report; false if unknown or the station is offline.
func (c *core) stationVolume(deviceID string) (uint32, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v := c.views[deviceID]
	if v == nil || !v.volumeSet || c.sessions[deviceID] == nil {
		return 0, false
	}
	return v.volume, true
}

// QuietHost — the hub's session layer as quiet sees it (quiet.Host): a station command, its volume
// from the last report, the mode in HA, the home clock. Deps.Quiet gets it.
type QuietHost struct {
	c     *core
	clock homeClock
}

// Send — a command to the station; an error if it is offline.
func (q QuietHost) Send(deviceID string, dn *stationv1.Downlink) error {
	return q.c.sendToStation(deviceID, dn)
}

// Volume — the station's volume from the last report; false if unknown or the station is offline.
func (q QuietHost) Volume(deviceID string) (uint32, bool) { return q.c.stationVolume(deviceID) }

// DND — the station's mode in HA.
func (q QuietHost) DND(deviceID string, on bool) { q.c.haFace().DND(deviceID, on) }

// Now — the time at home.
func (q QuietHost) Now() time.Time { return q.clock.now() }

// StationLink — a station's live session for things that broadcast into it outside a turn (music)
// or drop it (a token change in the UI): send and drop (the speaker reconnects with a fresh stream).
type StationLink interface {
	Send(*stationv1.Downlink) error
	Kill(cause error)
}

// Link — the station's live session; nil if offline.
func (h *Hub) Link(deviceID string) StationLink {
	if s := h.c.snapshotSession(deviceID); s != nil {
		return s
	}
	return nil
}
