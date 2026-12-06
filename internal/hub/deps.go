// deps.go — what the hub gets when built (New): the station registry, where people live, speech,
// metrics, the turn journal, music, weather, Home Assistant and the home time zone. main builds
// all of it (cmd/cheshire-hub, docs/architecture.md §8) and hands it over as one Deps: Config is
// only settings, and the store no longer rides into the hub inside the settings source.
//
// What must survive a restart (docs/architecture.md §4.3): people (voice profiles, memory,
// schedule labels) in internal/people, the station registry in internal/stations; both live in
// the hub's store (internal/store/hubstate) or, without one, people are kept as files in
// CHESHIRE_VOICE_DIR (people.Files). Without a backend, memory only (tests).
package hub

import (
	"context"
	"errors"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/people"
	"github.com/alice-and-cheshire/cheshire/internal/speech"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
	"github.com/alice-and-cheshire/cheshire/internal/telemetry"
	"github.com/alice-and-cheshire/cheshire/internal/turnlog"
)

// Deps — the hub's dependencies. Stations, STT, TTS and Quiet (NewTurnRouter) and Router (New) are
// required; the rest may be empty.
type Deps struct {
	// Agent — who answers the turn; nil means turns without an agent (tests).
	Agent TurnAgent
	// Router — the agent's tool target (NewTurnRouter), built before the agent from these same
	// Deps: New takes the stations, schedules, quiet, speech and people from it. Required for New.
	// New itself reads only Agent, Router, STT, Music, Updates, TurnSink, Turns and Recorder from
	// Deps; NewTurnRouter has already taken the rest.
	Router *TurnRouter
	// Stations — the station registry: live from the store or from CHESHIRE_STATIONS
	// (stations.NewRegistry).
	Stations *stations.Registry
	// People — where people live; an empty field means files in Config.VoiceDir.
	People people.Backends
	// STT and TTS — recognition and synthesis from the providers (docs/architecture.md §6);
	// an unconfigured provider is a stub returning ErrNotConfigured, not nil.
	STT speech.Transcriber
	TTS speech.Synthesizer
	// Metrics — OTel instruments; nil means no metrics (tests).
	Metrics *telemetry.Metrics
	// TurnSink — where else the turn record goes (OTLP); nil means nowhere.
	TurnSink TurnSink
	// Turns — where the UI reads turns from (the database); nil means a ring in the hub's memory.
	Turns turnlog.Store
	// Recorder — where the hub writes finished turns (the turns table of the database, usually the
	// same as Turns); nil means nowhere.
	Recorder turnlog.Recorder
	// Music — music; nil means not configured.
	Music Music
	// Quiet — station quiet over the hub's session layer (internal/hub/quiet, its quiet.Host is
	// QuietHost): main builds it this way and also starts its schedule. Required.
	Quiet func(QuietHost) Quiet
	// Updates — update distribution (internal/hub/updates, main starts its polling); nil means no
	// updates.
	Updates Updates
	// Devices — the HA device snapshot (internal/hub/inventory, main starts it); nil means no HA.
	Devices Devices
	// Location — the home time zone: the hub in the cluster lives in UTC. nil means the process's zone.
	Location *time.Location
	// Pairing — pairing from the UI (internal/hub/pairing); nil means a station without a valid
	// token is refused, as before.
	Pairing Pairing
}

// Pairing — the stream of a station without a valid token that can pair (Hello.pairing): a code,
// waiting for approval in the UI, a token (send). Ends together with the stream.
type Pairing interface {
	Serve(ctx context.Context, send func(*stationv1.Downlink) error, hello *stationv1.Hello) error
}

// Music — music as the hub sees it (internal/hub/music.Spotify): the stop word (PlaybackFinished of
// the MEDIA stream pauses Soloist so that Spotify's cloud state does not falsely say "playing";
// starved means the speaker's watchdog took the stream down because the sound stopped arriving)
// and the words of the local remote (next/prev/resume/louder/quieter/like/dislike, through the Web
// API on the station's soloist device). main hands the stations to music (live sessions via Link,
// the turn's station and person via TurnRouter), and the UI takes its status from music itself.
type Music interface {
	OnMediaStopped(deviceID string, streamID uint32, starved bool)
	OnVoiceCommand(deviceID, command string)
}

// Quiet — quiet on the stations (internal/hub/quiet) through three ports: do-not-disturb, noise and
// the sleep timer.
type Quiet struct {
	DND   DNDSwitch
	Noise NoisePlayer
	Sleep SleepTimers
}

// DNDSwitch — a station's do-not-disturb: the mode, switching (source is for the log), the volume
// from the station's report (the ceiling, if the mode was turned on blind) and the view for the UI
// (the ceiling, the schedule window). main starts the schedule in the background on the quiet itself.
type DNDSwitch interface {
	DNDOn(deviceID string) bool
	SetDND(ctx context.Context, deviceID string, on bool, source string) error
	OnVolume(deviceID string, level uint32)
	DNDView(st *stations.Station) (volumeCap uint32, schedule string)
}

// NoisePlayer — sleep noise on a station: frames go into its session through send.
type NoisePlayer interface {
	StartNoise(ctx context.Context, st *stations.Station, send func(*stationv1.Downlink) error, color string) error
	StopNoise(deviceID string, tell bool) bool
	NoiseFinished(deviceID string, streamID uint32)
	NoiseColor(deviceID string) string
}

// SleepTimers — a station's sleep timer: fading out and stopping the MEDIA channel.
type SleepTimers interface {
	SetSleepTimer(ctx context.Context, st *stations.Station, after time.Duration) time.Time
	SleepTimerAt(deviceID string) time.Time
	CancelSleepTimer(deviceID string)
}

// Updates — update distribution to stations (internal/hub/updates): offering a bundle to a session
// on connect and on request from the UI, the bundle version and version comparison (UI).
type Updates interface {
	Offer(ctx context.Context, s otaSession)
	OfferNow(ctx context.Context, s otaSession) error
	Bundle() string
	Newer(bundle, firmware string) bool
}

// otaSession — a session as update distribution sees it: the same unnamed interface as
// updates.Session (stationSession: Station, Firmware, Send, OfferDue, ForgetOffer).
type otaSession = interface {
	Station() *stations.Station
	Firmware() string
	Send(*stationv1.Downlink) error
	OfferDue(version string, now time.Time, every time.Duration) bool
	ForgetOffer(version string)
}

// noUpdates — no distribution: nothing to offer.
type noUpdates struct{}

func (noUpdates) Offer(context.Context, otaSession) {}
func (noUpdates) OfferNow(context.Context, otaSession) error {
	return errors.New("предлагать нечего: обновления не настроены") // Russian: the UI shows it verbatim
}
func (noUpdates) Bundle() string                     { return "" }
func (noUpdates) Newer(bundle, firmware string) bool { return false }

// UpdateSessions — live sessions for update polling (updates.Updates.Start).
func (h *Hub) UpdateSessions() []otaSession {
	live := h.c.snapshotSessions()
	out := make([]otaSession, 0, len(live))
	for _, s := range live {
		out = append(out, s)
	}
	return out
}

// Devices — the smart home device snapshot (internal/hub/inventory): the list for the turn's
// prompt, when it was last taken (UI), an extra snapshot and an entity check (agent tools).
type Devices interface {
	Text() string
	Status() (at time.Time, entities int)
	Refresh()
	Known(entityID string) bool
}

// noDevices — HA is not connected: there is no list, and no entity is known.
type noDevices struct{}

func (noDevices) Text() string               { return "" }
func (noDevices) Status() (time.Time, int)   { return time.Time{}, 0 }
func (noDevices) Refresh()                   {}
func (noDevices) Known(entityID string) bool { return false }
