// schedules.go — station schedules as the hub sees them: the mirror of timers, alarms and reminders
// (timers.go), what is ringing and stop/snooze of a ring (alarms.go), whose they are (owners.go).
// The station runs the schedules itself; here is what HA, the UI, the agent's tools and the firing
// phrases know about them. From the session layer the component needs the station's session and
// sending it a command; from the hub, the HA face and announcements (notify.go, announce.go).
package hub

import (
	"context"
	"log/slog"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/people"
	"github.com/alice-and-cheshire/cheshire/internal/telemetry"
)

type schedules struct {
	log     *slog.Logger
	metrics *telemetry.Metrics
	people  *people.People
	// ha — the hub's HA face (core.haFace: Hub.StartMQTT sets it in the background).
	ha func() haFace
	// session — the station's live session (nil if offline); send — a command to a station by device_id.
	session func(deviceID string) *stationSession
	send    func(deviceID string, dn *stationv1.Downlink) error
	// announce and announceTimer — speak on the station over a ring, and announce a firing on old
	// firmware (announce.go).
	announce      func(ctx context.Context, sess *stationSession, kind string, u utterance) error
	announceTimer func(ctx context.Context, sess *stationSession, kind, label, owner string)

	rings        rings  // what is ringing on the stations (alarms.go)
	timersMirror timers // the stations' active schedules (timers.go)
}
