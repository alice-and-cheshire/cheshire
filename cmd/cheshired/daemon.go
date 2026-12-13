// daemon.go is the heart of cheshired: routing hub ↔ audiod ↔ LEDs/buttons.
// Hub commands are in commands.go, audiod events in audioevents.go, the ring and the state
// machine in ledstate.go.
package main

import (
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/station/alarm"
	"github.com/alice-and-cheshire/cheshire/internal/station/clock"
	"github.com/alice-and-cheshire/cheshire/internal/station/leds"
	"github.com/alice-and-cheshire/cheshire/internal/station/state"
	"github.com/alice-and-cheshire/cheshire/internal/station/sysinfo"
	"github.com/alice-and-cheshire/cheshire/internal/station/timers"
	"github.com/alice-and-cheshire/cheshire/internal/station/turnid"
	"github.com/alice-and-cheshire/cheshire/internal/station/uplink"
)

// audioLink is what the daemon uses to command audiod (audioclient.Client; a fake in tests).
type audioLink interface {
	Play(*stationv1.PlayStream) error
	Frame(*stationv1.AudioFrame)
	Stop(*stationv1.StopStream)
	Listen(turnID, streamID uint32, reason stationv1.ListenReason, windowMs uint32)
	StopListening(turnID uint32, reason stationv1.EndReason)
	SetVolume(level uint32)
	VolumeDelta(delta int32)
	SetMute(muted bool)
	Configure(*stationv1.StationConfig)
	Connected() bool
}

type daemon struct {
	log    *slog.Logger
	device string
	room   string
	aud    audioLink
	bootID string
	now    func() time.Time

	// turns are the IDs of turns started by cheshired (button, hub): the range turnid.StationBase+.
	turns turnid.Counter

	mu      sync.Mutex
	sm      *state.Machine
	session sessionSender
	up      *uplink.Queue // sending to the hub that survives a disconnect

	// The last known from audiod (under mu): the volume is audiod's, cheshired only
	// shows it; ready and the statistics are for Hello and telemetry.
	volume       uint32
	volumeKnown  bool
	ready        *devicev1.Ready
	audioStats   *stationv1.AudioStats
	audioStatsAt time.Time
	// wakeTurn is the last wake word turn not yet closed; falseWakes counts such turns
	// closed without speech since the last telemetry report.
	wakeTurn   uint32
	falseWakes uint32

	ring   leds.Shower
	render *leds.Renderer
	// idleScene is the idle scene (when the state machine is inactive):
	// off per the spec, but CHESHIRE_LED_SCENE sets an ambient preset
	// from the registry (pride, fire, aurora...): then the speaker "breathes" on
	// its own until called.
	idleScene leds.Scene
	idleName  string
	// spectrum holds audiod's music bands: idle with music becomes an equalizer.
	spectrum *leds.Spectrum
	// answerScene is the scene of the hub's next answer; nil means the usual one. Under mu.
	answerScene leds.Scene
	// mediaStreams are the music streams in progress. Under mu. The speaker does not "speak" during them: music is not a turn.
	mediaStreams map[uint32]struct{}
	// clock is the clock display (on the Mini only timers and the stopwatch, without a screen).
	clock *clock.Controller
	// lightSensor is the light sensor ("" if none): auto brightness and telemetry.
	lightSensor string

	// timers holds timers, alarms, reminders (timers.go).
	timers *timers.Scheduler
	// loc is the station's zone: the clock on the display and alarm repeats; nil means the system
	// zone. The hub's Welcome.time_zone replaces it (hubtime.go). Under mu.
	loc *time.Location
	// hubTime compares the station's clock with the hub's server_time (hubtime.go).
	hubTime *clock.HubTime
	// ringer is the ring of a fired schedule on the speaker itself (ringing.go).
	ringer *alarm.Controller
	// localStreams are the stream_ids of sounds the speaker plays by itself (the ring, the
	// "no connection" signal): their own range, the hub never issues these (localStreamBase).
	localStreams atomic.Uint32
	// offlineUntil is until when the ring shows "no connection". Under mu.
	offlineUntil time.Time

	// updateMu guards an install or its confirmation. The hub repeats the offer while the station
	// downloads, and confirming the old version while the new one is being installed would leave the new one
	// without a rollback. After a successful install it is never released: the process exits.
	updateMu sync.Mutex
	// offlineSince is since when the hub has been gone: the state tick writes it, the turn reads it too. Under mu.
	offlineSince time.Time

	// Telemetry (telemetry.go).
	sys          *sysinfo.Reader
	sampler      *sysinfo.Sampler
	counters     counters
	startedAt    time.Time
	telemetryNow chan struct{}
	update       atomic.Value // string: the update state for telemetry (updateflow.go)
	// stopAudiod stops our own audiod before exit (supervisor); nil if audiod is someone else's.
	stopAudiod func()

	// pairing is the pairing code from the hub UI while the speaker has no token (pairing.go); tokenFile is where
	// the token issued by the hub goes ("" means nowhere, tests).
	pairing   pairingState
	tokenFile string
}

// sessionSender is what the daemon sends to the hub through (implemented by session.Client).
type sessionSender interface {
	uplink.Sender
	Telemetry(t *stationv1.Telemetry) error
	NextCommandID() uint64
}

// daemonConfig is everything the daemon gets from outside: the hardware is already open (hardware.go),
// so in tests the daemon touches neither /dev nor /sys.
type daemonConfig struct {
	log    *slog.Logger
	device string
	room   string
	aud    audioLink
	bootID string
	hw     hardware
	// loc is the time zone of the clock display; nil means the system zone.
	loc *time.Location
	// timersFile is where to keep alarms; "" means nowhere (tests).
	timersFile string
	// sys is the source of system information; nil means the real system.
	sys *sysinfo.Reader
	// counters are the session, audiod and log counters for telemetry.
	counters counters
	// tokenFile is the token file: cheshired writes the token issued by the hub here; "" means nowhere.
	tokenFile string
}

func newDaemon(cfg daemonConfig) *daemon {
	log := cfg.log
	d := &daemon{
		log: log, device: cfg.device, room: cfg.room, aud: cfg.aud, bootID: cfg.bootID, now: time.Now,
		sm: state.New(state.Config{}), up: uplink.New(),
		mediaStreams: map[uint32]struct{}{},
		ring:         cfg.hw.ring, lightSensor: cfg.hw.lightSensor,
		sys: cfg.sys, counters: cfg.counters, telemetryNow: make(chan struct{}, 1), tokenFile: cfg.tokenFile,
	}
	if d.sys == nil {
		d.sys = &sysinfo.Reader{}
	}
	d.sampler = newSampler(d.sys)
	d.startedAt = d.now()
	if d.ring != nil {
		d.render = leds.NewRenderer(d.ring, 0)
	}
	// Idle is a steady glow: the speaker waits for input from a person and is always
	// "connected" (the owner's spec of 2026-10-26: waiting is steady,
	// thinking spins, answering breathes). CHESHIRE_LED_SCENE
	// overrides it (the registry's ambient presets), "off" means dark.
	d.idleName = "steady"
	if v := os.Getenv("CHESHIRE_LED_SCENE"); v != "" {
		if s, ok := leds.SceneByName(v); ok {
			d.idleName, d.idleScene = v, s
			log.Info("LED: idle ambient", "scene", v)
		} else {
			log.Info("LED: unknown CHESHIRE_LED_SCENE, idle = dark",
				"value", v, "available", strings.Join(leds.Presets(), ","))
		}
	}
	if d.idleScene == nil {
		d.idleScene = leds.NewOffScene()
	}
	d.spectrum = leds.NewSpectrum()
	d.idleScene = leds.NewEqualizerScene(d.spectrum, d.idleScene)
	var store *timers.Store
	if cfg.timersFile != "" {
		store = timers.NewStore(cfg.timersFile)
	}
	d.timers = timers.NewScheduler(store, nil, timers.Hooks{Fired: d.timerFired})
	d.loc = cfg.loc
	d.timers.SetLocation(cfg.loc)
	d.hubTime = clock.NewHubTime(log, nil)
	d.ringer = alarm.New(alarm.Config{
		Out: cfg.aud, NextStream: d.nextLocalStream, OnStopped: d.ringStopped, Log: log,
	})
	// The controller is created right away and always: hub commands read it from their goroutines,
	// and timers and the stopwatch are needed even without a display. It draws only if there is something to draw on.
	d.clock = clock.NewController(clock.ControllerConfig{
		Screen: cfg.hw.screen, Log: log, Location: cfg.loc,
		Brightness: clockBrightness(cfg.hw.lightSensor, log),
	})
	return d
}

// SetSession attaches the hub session (the client calls it after the handshake).
func (d *daemon) SetSession(s sessionSender) {
	d.mu.Lock()
	d.session = s
	d.mu.Unlock()
	d.up.Bind(s)
}

// currentSession returns the hub session, or nil before the handshake.
func (d *daemon) currentSession() sessionSender {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.session
}

// sendUp sends upstream: a disconnect in the middle of a turn does not cost an utterance (internal/station/uplink).
func (d *daemon) sendUp(m *stationv1.Uplink) {
	d.up.Push(m)
}

// sendEvent sends an event to the hub with the moment it happened: otherwise one resent after a
// reconnect would look as if it had just happened.
func (d *daemon) sendEvent(ev *stationv1.Event) {
	if ev.At == nil {
		ev.At = timestamppb.New(d.now())
	}
	d.sendUp(&stationv1.Uplink{Msg: &stationv1.Uplink_Event{Event: ev}})
}

// --- session.Handler ---------------------------------------------------------

func (d *daemon) Welcome(w *stationv1.Welcome) {
	d.log.Info("hub welcomed station", "name", w.StationName, "room", w.Room)
	d.hubZone(w.GetTimeZone())
	d.endPairing() // the hub let us in: the pairing code on the clock is no longer needed
	// First what piled up while offline: new events go after it.
	sent, stale := d.up.Flush()
	if sent > 0 || stale > 0 {
		d.log.Info("session restored, flushing backlog", "sent", sent, "stale", stale)
	}
	// The old session's turn died with it: neither an answer nor the last marker will come, and
	// the ring would stay in "thinking" or "speaking". If the turn was resent, its answer will come.
	if sent == 0 {
		d.applyState(state.Event{Kind: state.KindPlaybackFinished, Interrupted: true, At: d.now()})
	}
	// DefaultVolume is NOT applied: every hub reconnect returned 50
	// and reset the user's volume ("after a switch it lit up at 50",
	// 2026-10-27). The volume lives in audiod and survives restarts
	// (volume.json); the hub learns the current one from events.
	// The list of active alarms/reminders/timers goes to the hub: it
	// answers "which alarms are set?" and survives its own restart.
	d.sendTimers()
	d.applyState(state.Event{Kind: state.KindTick, At: d.now()})
	d.requestTelemetry()
}

// Display is a hub command to the segment display (marquee, animation,
// temperature): it goes to the controller, which owns the timer that returns to the clock.
func (d *daemon) Display(show *stationv1.DisplayShow) {
	d.log.Info("hub: display", "text", show.GetText(), "scroll", show.GetScroll(),
		"anim", show.GetAnimation(), "ms", show.GetDurationMs(),
		"frames", len(show.GetFrames()), "frame_ms", show.GetFrameMs(), "expire", show.GetExpire())
	d.clock.Display(show)
}

func (d *daemon) Audio(frame *stationv1.AudioFrame) {
	if frame.Seq == 0 {
		d.log.Info("hub: first stream frame", "stream", frame.StreamId, "bytes", len(frame.Data), "last", frame.Last)
	} else {
		d.trace("hub: frame", "stream", frame.StreamId, "seq", frame.Seq, "bytes", len(frame.Data), "last", frame.Last)
	}
	d.aud.Frame(frame)
}
