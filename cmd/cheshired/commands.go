// commands.go: hub commands (Command) and actions shared by the hub and the buttons:
// open the microphone, volume, mute.
package main

import (
	"strconv"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/station/state"
)

// defaultListenWindow is the StartListening window when none is given: nothing said within it means
// NO_SPEECH, the turn is closed.
const defaultListenWindow = 5 * time.Second

// Command executes a hub command and answers with Result.
func (d *daemon) Command(cmd *stationv1.Command) {
	ok, errText := d.runCommand(cmd)
	if s := d.currentSession(); s != nil {
		_ = s.Send(&stationv1.Uplink{Msg: &stationv1.Uplink_Result{Result: &stationv1.CommandResult{
			CommandId: cmd.CommandId, Ok: ok, Error: errText,
		}}})
	}
}

func (d *daemon) runCommand(cmd *stationv1.Command) (ok bool, errText string) {
	switch k := cmd.Kind.(type) {
	case *stationv1.Command_Play:
		d.log.Info("hub: play", "stream", k.Play.StreamId, "channel", k.Play.Channel)
		if err := d.aud.Play(k.Play); err != nil {
			// The stream was not announced: wait neither for its end nor for an answer on the ring.
			d.log.Warn("hub: play rejected", "stream", k.Play.StreamId, "err", err)
			return false, err.Error()
		}
		if k.Play.Channel == stationv1.Channel_CHANNEL_MEDIA {
			d.mu.Lock()
			d.mediaStreams[k.Play.StreamId] = struct{}{}
			d.mu.Unlock()
		} else {
			d.applyState(state.Event{Kind: state.KindPlayStarted, At: d.now()})
		}
	case *stationv1.Command_Stop:
		d.aud.Stop(k.Stop)
		// The hub stopped everything or the live answer: there will be no answer. audiod confirms the stop
		// only if something was playing, and without this «Алиса, стоп» ("Alice, stop") in silence kept the ring in "thinking"
		// until ThinkGiveUp: half a minute of blinking (2026-11-30).
		if id := k.Stop.GetStreamId(); id == 0 || id == liveTTSStream {
			d.applyState(state.Event{Kind: state.KindPlaybackFinished, Interrupted: true, At: d.now()})
		}
	case *stationv1.Command_Listen:
		// the hub's follow-up window goes to the speaker: the window serves as the turn's give-up
		window := defaultListenWindow
		if w := k.Listen.Window.AsDuration(); w > 0 {
			window = w
		}
		d.startListening(k.Listen.Reason, window)
	case *stationv1.Command_StopListening:
		d.aud.StopListening(k.StopListening.TurnId, k.StopListening.Reason)
	case *stationv1.Command_Volume:
		d.setVolume(k.Volume)
	case *stationv1.Command_Leds:
		d.ledScene(k.Leds)
	case *stationv1.Command_SetTimer:
		d.setTimer(k.SetTimer)
	case *stationv1.Command_CancelTimer:
		d.cancelTimer(k.CancelTimer.TimerId)
	case *stationv1.Command_AlarmControl:
		d.log.Info("hub: alarm control", "id", k.AlarmControl.GetTimerId(), "action", k.AlarmControl.GetAction().String())
		return d.alarmControl(k.AlarmControl)
	case *stationv1.Command_StartStopwatch:
		d.clock.StartStopwatch()
		d.log.Info("hub: stopwatch started")
	case *stationv1.Command_StopStopwatch:
		elapsed := d.clock.StopStopwatch()
		d.log.Info("hub: stopwatch stopped", "seconds", int(elapsed.Seconds()))
		d.sendEvent(&stationv1.Event{Kind: &stationv1.Event_Stopwatch{Stopwatch: &stationv1.StopwatchStopped{
			ElapsedSeconds: int32(elapsed.Seconds()),
		}}})
	case *stationv1.Command_SetMute:
		d.setMute(k.SetMute.Muted)
	case *stationv1.Command_Configure:
		d.aud.Configure(k.Configure)
	case *stationv1.Command_Update:
		d.log.Info("hub: update", "version", k.Update.Version, "url", k.Update.Url)
		// Asynchronously: the download takes seconds, the command stream
		// must not wait (Result has already gone out with ok).
		go d.applyUpdate(k.Update)
	case *stationv1.Command_Reboot:
		d.log.Warn("reboot requested by hub")
		go func() {
			time.Sleep(300 * time.Millisecond) // let Result get out
			reboot()
		}()
	default:
		return false, "unknown command"
	}
	return true, ""
}

// startListening starts a turn without a wake word (button, follow-up, hub). The turn and stream IDs
// come from cheshired's range (internal/station/turnid) and do not overlap with audiod's turns.
func (d *daemon) startListening(reason stationv1.ListenReason, window time.Duration) {
	id := d.turns.Next()
	d.aud.Listen(id, id, reason, uint32(window.Milliseconds()))
}

// setVolume is a hub command: it is only forwarded to audiod (audiod is the source
// of truth for volume). The display and Event_Volume come back as its
// VolumeChanged IPC event: one path for the hub's command, the buttons
// and the local remote ("louder"/"quieter" changed the volume in audiod
// while cheshired did not know about it: the shadow copy drifted and
// the following commands missed, 2026-10-27).
func (d *daemon) setVolume(v *stationv1.SetVolume) {
	switch ch := v.Change.(type) {
	case *stationv1.SetVolume_Delta:
		d.aud.VolumeDelta(ch.Delta)
	default:
		d.aud.SetVolume(v.GetLevel())
	}
}

func (d *daemon) volumeDelta(delta int32) {
	d.setVolume(&stationv1.SetVolume{Change: &stationv1.SetVolume_Delta{Delta: delta}})
}

// onVolumeChanged: audiod applied a volume (from any source):
// the display for a couple of seconds (like the stock firmware) + an event to the hub (HA).
func (d *daemon) onVolumeChanged(level uint32) {
	d.mu.Lock()
	changed := d.volume != level // a repeat (hub reconnect): do not poke the display
	d.volume, d.volumeKnown = level, true
	muted := d.sm.Muted()
	d.mu.Unlock()
	d.sendEvent(&stationv1.Event{Kind: &stationv1.Event_Volume{Volume: &stationv1.VolumeChanged{Level: level, Muted: muted}}})
	if changed {
		d.clock.Display(&stationv1.DisplayShow{
			Text:       strconv.FormatUint(uint64(level), 10),
			DurationMs: 2500,
		})
	}
}

func (d *daemon) toggleMute() {
	d.mu.Lock()
	muted := d.sm.Muted()
	d.mu.Unlock()
	d.setMute(!muted)
}

// setMute turns the microphone on/off from any source (button, hub):
// silences the spotter in audiod and drives the state machine (the LEDs show mute).
func (d *daemon) setMute(muted bool) {
	d.aud.SetMute(muted)
	d.applyState(state.Event{Kind: state.KindMuteChanged, Muted: muted, At: d.now()})
}

// liveTTSStream is the hub's live speech stream (internal/hub: ttsStreamID).
const liveTTSStream = 1000
