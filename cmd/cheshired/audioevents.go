// audioevents.go: audiod events (audioclient.Handlers, all three ports): the turn, playback,
// volume, failures and statistics. A separate type, not daemon methods: the names Wake/Ready
// on the daemon next to the hub's Welcome/Command would read as the same thing.
package main

import (
	"context"
	"time"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/logging"
	"github.com/alice-and-cheshire/cheshire/internal/station/alarm"
	"github.com/alice-and-cheshire/cheshire/internal/station/state"
)

// statsFreshFor: an AudioStats snapshot older than this does not go to telemetry: audiod sends it
// every ~10 s, a minute of silence means the engine stalled, and the old numbers would lie.
const statsFreshFor = 60 * time.Second

type audioEvents struct{ d *daemon }

// Connected: a new audiod (or the same one after a disconnect) does not know the microphone
// is off: its mute lives in the process's memory. Without this an audiod restart while muted
// turned the microphone on, while the ring kept showing mute.
func (a audioEvents) Connected() {
	d := a.d
	d.mu.Lock()
	muted := d.sm.Muted()
	d.mu.Unlock()
	if muted {
		d.aud.SetMute(true)
	}
	d.ringer.Reconnected() // a ring in progress goes to the new audiod as a new stream
}

// Ready is what audiod attached: the words go into Hello of the next connection to the hub,
// the models into telemetry.
func (a audioEvents) Ready(r *devicev1.Ready) {
	d := a.d
	d.mu.Lock()
	d.ready = r
	d.mu.Unlock()
}

func (a audioEvents) Wake(w *stationv1.WakeDetected) {
	d := a.d
	d.trace("audiod: wake", "turn", w.TurnId)
	d.mu.Lock()
	d.wakeTurn = w.TurnId
	d.mu.Unlock()
	d.applyState(state.Event{Kind: state.KindWakeDetected, TurnID: w.TurnId, At: d.now()})
	if d.offlineTurn(w.TurnId) {
		return
	}
	d.sendEvent(&stationv1.Event{Kind: &stationv1.Event_Wake{Wake: w}})
}

func (a audioEvents) Listening(ls *stationv1.ListeningStarted) {
	d := a.d
	d.applyState(state.Event{Kind: state.KindListeningStarted, TurnID: ls.TurnId, At: d.now()})
	if d.offlineTurn(ls.TurnId) {
		return
	}
	d.sendEvent(&stationv1.Event{Kind: &stationv1.Event_Listening{Listening: ls}})
}

func (a audioEvents) UplinkFrame(f *stationv1.AudioFrame) {
	a.d.sendUp(&stationv1.Uplink{Msg: &stationv1.Uplink_Audio{Audio: f}})
}

// SpeechEnded goes to the hub as is: audiod fills in detector, duration, frames and rnnt_decode,
// cheshired only forwards them.
func (a audioEvents) SpeechEnded(se *stationv1.SpeechEnded) {
	d := a.d
	// A cancel (button, mute) closes the turn the same way as silence: the hub does not answer it.
	closed := se.Reason == stationv1.EndReason_END_REASON_NO_SPEECH ||
		se.Reason == stationv1.EndReason_END_REASON_CANCELLED
	d.mu.Lock()
	if se.TurnId != 0 && se.TurnId == d.wakeTurn {
		// A false wake is a wake word turn in which nobody said anything.
		if se.Reason == stationv1.EndReason_END_REASON_NO_SPEECH {
			d.falseWakes++
		}
		d.wakeTurn = 0
	}
	d.mu.Unlock()
	d.applyState(state.Event{Kind: state.KindSpeechEnded, TurnID: se.TurnId, NoSpeech: closed, At: d.now()})
	d.sendEvent(&stationv1.Event{Kind: &stationv1.Event_SpeechEnded{SpeechEnded: se}})
	// The hub is unreachable: the turn is kept (it goes out after a reconnect unless it goes stale),
	// but the speaker must show an error RIGHT AWAY instead of spinning "thinking".
	if !closed && !d.up.Connected() {
		d.log.Warn("hub unavailable: turn saved, station signals no connection", "turn", se.TurnId)
		d.signalOffline(d.now())
		d.applyState(state.Event{Kind: state.KindFaulted, At: d.now()})
	}
}

func (a audioEvents) PlaybackFinished(pf *stationv1.PlaybackFinished) {
	d := a.d
	// Our own sounds (the ring, the "no connection" signal) are not a turn and not the hub's business: its music
	// would take the end of someone else's stream for its own.
	if isLocalStream(pf.StreamId) {
		d.ringer.StreamFinished(pf.StreamId, pf.Interrupted, pf.Starved)
		return
	}
	d.mu.Lock()
	_, media := d.mediaStreams[pf.StreamId]
	delete(d.mediaStreams, pf.StreamId)
	d.mu.Unlock()
	if !media {
		d.applyState(state.Event{Kind: state.KindPlaybackFinished, Interrupted: pf.Interrupted, At: d.now()})
	}
	d.sendEvent(&stationv1.Event{Kind: &stationv1.Event_PlaybackFinished{PlaybackFinished: pf}})
}

// VoiceCommand is a remote word. audiod sends «Стоп» ("stop") during a ring even in the middle of a turn: the ring
// stops here, and the hub gets AlarmStopped{by: voice} and the word as stop_ring.
func (a audioEvents) VoiceCommand(vc *stationv1.VoiceCommand) {
	d := a.d
	d.log.Info("remote: word", "command", vc.Command, "phrase", vc.Phrase)
	if vc.Command == voiceStop {
		// Stop turns off at once and without flashes: the turn and the LED ring go straight to idle.
		rang := d.ringer.Stop("", alarm.ByVoice)
		d.applyState(state.Event{Kind: state.KindPlaybackFinished, Interrupted: true, At: d.now()})
		if rang {
			// The word silenced a ring and nothing else: Spotify music, noise and the sleep timer
			// keep going (issue #7). The hub learns it was the ring's stop, not "stop everything";
			// the next «стоп», with nothing ringing, is the plain stop again.
			vc = &stationv1.VoiceCommand{Command: voiceStopRing, Phrase: vc.Phrase}
		}
		// Otherwise the hub handles Spotify music, noise and the sleep timer on the same event.
	}
	d.sendEvent(&stationv1.Event{Kind: &stationv1.Event_VoiceCommand{VoiceCommand: vc}})
}

// voiceStop is the VoiceCommand.command of the stop word; voiceStopRing is what the hub gets when
// that word stopped a ring (and so only the ring).
const (
	voiceStop     = "stop"
	voiceStopRing = "stop_ring"
)

func (a audioEvents) VolumeChanged(v *stationv1.VolumeChanged) { a.d.onVolumeChanged(v.Level) }

// Fault is an audiod component failure. The ring shows an error and goes back by itself
// after ErrorGiveUp (mute survives it, internal/station/state).
func (a audioEvents) Fault(*devicev1.Fault) {
	a.d.applyState(state.Event{Kind: state.KindFaulted, At: a.d.now()})
}

func (a audioEvents) Levels(bands []byte) { a.d.spectrum.Set(bands) }

// Stats is the latest snapshot of the audio path for telemetry.
func (a audioEvents) Stats(s *stationv1.AudioStats) {
	d := a.d
	d.mu.Lock()
	d.audioStats, d.audioStatsAt = s, d.now()
	d.mu.Unlock()
}

// freshAudioStats returns a snapshot for telemetry, or nil: audiod is not connected or has been silent for long.
func (d *daemon) freshAudioStats(now time.Time) *stationv1.AudioStats {
	if !d.aud.Connected() {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.audioStats == nil || now.Sub(d.audioStatsAt) > statsFreshFor {
		return nil
	}
	return d.audioStats
}

// trace logs a TRACE line without extra allocations when TRACE is off.
func (d *daemon) trace(msg string, args ...any) {
	if d.log.Enabled(context.Background(), logging.LevelTrace) {
		d.log.Log(context.Background(), logging.LevelTrace, msg, args...)
	}
}

// defaultWakeWords: until audiod sends Ready (an old audiod never sends it),
// the hub sees what the speaker has always listened for.
var defaultWakeWords = []string{"alisa"}

// wakeWords returns the words audiod is listening for now.
func (d *daemon) wakeWords() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if w := d.ready.GetWakeWords(); len(w) > 0 {
		return append([]string(nil), w...)
	}
	return defaultWakeWords
}

// models returns audiod's models for telemetry.
func (d *daemon) models() []*stationv1.ModelStatus {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.ready.GetModels()
}
