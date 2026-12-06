// Package quiet is quiet on stations: do-not-disturb with a volume ceiling and a schedule (dnd.go),
// noise (noise.go) and the sleep timer that turns off music and noise (sleep.go). Its own state is
// the stations' modes, the noise playing and the sleep timers; from the hub's session layer (Host)
// it needs sending a command to a station, its last known volume, the HA face and the home clock;
// from main, music. The hub sees quiet through its ports (hub.Quiet); main builds it.
package quiet

import (
	"log/slog"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
	"github.com/alice-and-cheshire/cheshire/internal/telemetry"
)

// Host — the hub's session layer as quiet sees it.
type Host interface {
	// Send — a message to a station by device_id; an error if the station is not connected.
	Send(deviceID string, dn *stationv1.Downlink) error
	// Volume — the station's volume from the last report; false if unknown or the station is not connected.
	Volume(deviceID string) (uint32, bool)
	// DND — the station's mode in HA (the «Не беспокоить» switch).
	DND(deviceID string, on bool)
	// Now — the time at home (schedule).
	Now() time.Time
}

// Music — music: the sleep timer pauses it.
type Music interface {
	OnVoiceCommand(deviceID, command string)
}

// Config — what quiet is built from.
type Config struct {
	Log      *slog.Logger
	Metrics  *telemetry.Metrics
	Stations *stations.Registry
	// VolumeCap and Schedule — CHESHIRE_DND_VOLUME and CHESHIRE_DND_SCHEDULE (hub.Config): windows by
	// room, name or device_id in lowercase.
	VolumeCap int
	Schedule  map[string]Window
	// Music — music; nil means not configured.
	Music Music
}

// Quiet — quiet on the stations.
type Quiet struct {
	log     *slog.Logger
	metrics *telemetry.Metrics
	reg     *stations.Registry
	host    Host
	// volumeCap and schedule — CHESHIRE_DND_VOLUME and CHESHIRE_DND_SCHEDULE (Config).
	volumeCap int
	schedule  map[string]Window
	// music — music (Config.Music); nil means not configured.
	music Music

	dnd   dndState // do-not-disturb per station (dnd.go)
	media media    // noise and sleep timers (noise.go, sleep.go)
}

// New — quiet over the session layer host.
func New(c Config, host Host) *Quiet {
	return &Quiet{log: c.Log, metrics: c.Metrics, reg: c.Stations, host: host, volumeCap: c.VolumeCap,
		schedule: c.Schedule, music: c.Music}
}
