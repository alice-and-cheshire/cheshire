// stationview.go — what the hub keeps about a station for the UI: between sessions and after a
// disconnect. Before, these were three maps (last telemetry, volume, turn duration), and a
// disconnected speaker's volume kept showing as current.
package hub

import (
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/hub/uiapi"
	"github.com/alice-and-cheshire/cheshire/internal/turnlog"
)

// stationView — a station's state. Everything under core.mu.
type stationView struct {
	platform  string
	bootID    string
	wakeWords []string

	lastSeen time.Time

	state      stationv1.State
	stateKnown bool
	volume     uint32
	muted      bool
	volumeSet  bool

	telemetry   *stationv1.Telemetry
	telemetryAt time.Time
	history     historyRing

	lastTurn *turnlog.Summary
}

// viewLocked — the station's state (created on first access); under c.mu.
func (c *core) viewLocked(deviceID string) *stationView {
	v := c.views[deviceID]
	if v == nil {
		v = &stationView{}
		c.views[deviceID] = v
	}
	return v
}

// onlineLocked — the station is connected now.
func (c *core) touch(deviceID string, at time.Time) {
	c.mu.Lock()
	c.viewLocked(deviceID).lastSeen = at
	c.mu.Unlock()
}

func (c *core) setStationState(deviceID string, s stationv1.State) {
	c.mu.Lock()
	v := c.viewLocked(deviceID)
	v.state, v.stateKnown = s, true
	c.mu.Unlock()
}

func (c *core) setVolume(deviceID string, level uint32, muted bool) {
	c.mu.Lock()
	v := c.viewLocked(deviceID)
	v.volume, v.muted, v.volumeSet = level, muted, true
	c.mu.Unlock()
}

// recordTelemetry — a snapshot for the UI and a history point. New firmware also sends the volume
// and microphone in telemetry: the UI knows them right after a hub restart.
func (c *core) recordTelemetry(deviceID string, tm *stationv1.Telemetry, at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v := c.viewLocked(deviceID)
	v.telemetry, v.telemetryAt = tm, at
	v.history.add(uiapi.NewHistoryPoint(at, tm))
	if tm.GetSystemUptime() != nil {
		v.volume, v.muted, v.volumeSet = tm.GetVolume(), tm.GetMuted(), true
	}
}

// rememberLastTurn — the station's "last turn" in the UI. Empty and cancelled turns do not replace
// it: otherwise after noise or an interrupted phrase the UI showed a turn that never happened.
func (c *core) rememberLastTurn(deviceID string, t turnlog.Turn) {
	if t.Route == routeEmpty || t.Route == routeFalseWake || t.Outcome == "cancelled" {
		return
	}
	s := t.Summary()
	c.mu.Lock()
	c.viewLocked(deviceID).lastTurn = &s
	c.mu.Unlock()
}

// telemetryOf — the station's latest telemetry; nil if there has been none. The snapshot is replaced
// whole (recordTelemetry), so it can be read without the lock.
func (c *core) telemetryOf(deviceID string) *stationv1.Telemetry {
	c.mu.Lock()
	defer c.mu.Unlock()
	if v := c.views[deviceID]; v != nil {
		return v.telemetry
	}
	return nil
}

// viewRow — what the hub keeps about a station (stationView) as an overview row; under the lock
// together with the session: volume, microphone and state only for one that is connected. Returns
// the session and the latest telemetry.
func (c *core) viewRow(row *uiapi.Station) (*stationSession, *stationv1.Telemetry, time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	sess := c.sessions[row.DeviceID]
	v := c.views[row.DeviceID]
	if v == nil {
		return sess, nil, time.Time{}
	}
	row.Platform, row.BootID = v.platform, v.bootID
	row.WakeWords = append([]string(nil), v.wakeWords...)
	if !v.lastSeen.IsZero() {
		row.LastSeen = new(v.lastSeen.UTC())
	}
	if v.lastTurn != nil {
		row.LastTurn = &uiapi.LastTurn{ID: v.lastTurn.ID, At: v.lastTurn.At, Route: v.lastTurn.Route, TotalMS: v.lastTurn.TotalMS}
	}
	// For a disconnected station the volume, microphone and state are no longer current
	// (forgetLive), and the UI would show them as they are.
	if sess != nil && v.volumeSet {
		row.Volume, row.Muted = new(v.volume), new(v.muted)
	}
	if sess != nil && v.stateKnown {
		row.State = uiapi.StateName(v.state)
	}
	return sess, v.telemetry, v.telemetryAt
}

// history — the station's telemetry history for the UI; false means no such station in the registry.
func (c *core) history(deviceID string) ([]uiapi.HistoryPoint, bool) {
	if c.reg.Get(deviceID) == nil {
		return nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if v := c.views[deviceID]; v != nil {
		return append([]uiapi.HistoryPoint(nil), v.history.points...), true
	}
	return nil, true
}

// forgetLive — the session ended: volume, microphone and state are no longer current.
func (v *stationView) forgetLive() {
	v.stateKnown = false
	v.volumeSet = false
}
