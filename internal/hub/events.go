// events.go — station events: parsing an Event and dispatching it to the session loop's handlers.
package hub

import (
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

func (c *stationConn) onEvent(ev *stationv1.Event) {
	h, device := c.h, c.sess.st.DeviceID
	switch e := ev.Kind.(type) {
	case *stationv1.Event_Wake:
		w := e.Wake
		// A new wake breaks the previous turn: interrupted while the speaker was talking means
		// barge_in, otherwise the previous turn simply gave way to a new one.
		cause := errSuperseded
		if w.GetBargeIn() {
			cause = errBargeIn
		}
		// inFollowup: the agent waits for a reply (the turn's depth in the journal shows it); the
		// window's own turn already counted in the chain, a wake that replaces it is not counted again.
		inFollowup, replacesWindow := c.awaitingReply(), c.rx != nil && c.rx.open.start == startFollowup
		c.beginTurn(w.GetTurnId(), cause, turnOpen{start: startWake, wakeWord: w.GetWakeWord(),
			bargeIn: w.GetBargeIn(), doa: doaOf(w), caScore: w.CaScore, inFollowup: inFollowup})
		switch {
		case !inFollowup:
			c.followupDepth = 0
		case !replacesWindow:
			c.followupDepth++ // a reply that cut into the question: the chain guard counts it too
		}
		c.enterWakeRound()
	case *stationv1.Event_Listening:
		// follow-up/button/StartListening — the same turn for audio
		start := listenStart(e.Listening.GetReason())
		if start == startFollowup {
			c.followupDepth++
		}
		c.beginTurn(e.Listening.GetTurnId(), errSuperseded, turnOpen{start: start})
	case *stationv1.Event_SpeechEnded:
		c.onSpeechEnded(e.SpeechEnded)
	case *stationv1.Event_PlaybackFinished:
		c.onPlaybackFinished(e.PlaybackFinished)
	case *stationv1.Event_State:
		h.c.setStationState(device, e.State.GetState())
	case *stationv1.Event_Volume:
		h.c.setVolume(device, e.Volume.GetLevel(), e.Volume.GetMuted())
		h.quiet.DND.OnVolume(device, e.Volume.GetLevel())
		// volume and microphone in HA (number «Громкость», switch «Микрофон»)
		h.c.haFace().Volume(device, e.Volume.GetLevel(), e.Volume.GetMuted())
	case *stationv1.Event_Button:
		// station buttons in HA (event «Кнопки», automations)
		h.c.haFace().Button(device, e.Button.GetButton(), gestureName(e.Button.GetGesture()))
	case *stationv1.Event_TimerFired:
		// The display is already blinking; new firmware rings by itself (alarms.go), the hub
		// announces the firing for old firmware. An event goes to HA.
		h.sched.onTimerFired(c.ctx, c.sess, e.TimerFired)
	case *stationv1.Event_AlarmStopped:
		h.sched.onAlarmStopped(c.ctx, c.sess.st, e.AlarmStopped)
	case *stationv1.Event_Stopwatch:
		c.sess.stopwatch.Store(false)
		go h.say.announceStopwatch(c.ctx, c.sess, e.Stopwatch.GetElapsedSeconds())
	case *stationv1.Event_VoiceCommand:
		c.onVoiceCommand(e.VoiceCommand)
	case *stationv1.Event_Timers:
		// the station sent its schedule list (Connect/change)
		h.sched.onTimersListed(c.ctx, c.sess.st, e.Timers)
	}
}

// awaitingReply — the agent asked something and the person may be answering: its question is
// still playing (the answer expects a follow-up) or the follow-up window is open. The spotter
// firing on the reply (the Yandex and Ясмина models have no second stage) made it a wake turn
// without the name, dropped as a false wake (issue #6, «Что записать?»).
func (c *stationConn) awaitingReply() bool {
	open := time.Now().Before(c.followupUntil) // a zero time is long past
	c.followupUntil = time.Time{}
	return open || c.reply != nil && c.reply.expect.Load()
}

// onVoiceCommand — a word of the local remote (the command model): «слушай» opens the microphone,
// media commands are executed by music on the station's Connect device.
func (c *stationConn) onVoiceCommand(vc *stationv1.VoiceCommand) {
	h, device := c.h, c.sess.st.DeviceID
	h.log.Info("remote: command", "device", device, "cmd", vc.GetCommand(), "phrase", vc.GetPhrase())
	if vc.GetCommand() == "listen" {
		c.sendAsync(listenCommand())
		return
	}
	if vc.GetCommand() == "stop_ring" {
		// The stop word silenced a ring on the speaker (it has already sent AlarmStopped): that is
		// all it meant. Music, noise and the sleep timer keep going; the answer in flight goes,
		// as with any stop word (issue #7). A second «стоп» with nothing ringing is the plain stop.
		c.cancelReply(errStopWord)
		return
	}
	if vc.GetCommand() == "stop" {
		// Any "stop" from the speaker stops everything: the answer in flight, music, noise, the
		// sleep timer, the ring. The speaker has already closed the turn; the hub does what it cannot see.
		c.cancelReply(errStopWord)
		h.turn.stopEverything(c.sess)
		return
	}
	if h.music != nil {
		go h.music.OnVoiceCommand(device, vc.GetCommand())
	}
}

// listenCommand — opens the microphone without the wake word (remote, UI).
func listenCommand() *stationv1.Command {
	return &stationv1.Command{
		CommandId: cmdListen,
		Kind: &stationv1.Command_Listen{Listen: &stationv1.StartListening{
			Reason: stationv1.ListenReason_LISTEN_REASON_HUB,
		}},
	}
}

// Where the turn started (Turn.start).
const (
	startWake     = "wake"
	startFollowup = "followup"
	startButton   = "button"
	startHub      = "hub"
)

func listenStart(r stationv1.ListenReason) string {
	switch r {
	case stationv1.ListenReason_LISTEN_REASON_FOLLOWUP:
		return startFollowup
	case stationv1.ListenReason_LISTEN_REASON_BUTTON:
		return startButton
	}
	return startHub
}

// doaOf — the direction to the voice, if VQE gave it (0 from old audiod means "no data").
func doaOf(w *stationv1.WakeDetected) *float64 {
	if w.GetDirectionDeg() == 0 {
		return nil
	}
	d := float64(w.GetDirectionDeg())
	return &d
}

// gestureName — a button gesture as a short name for the HA event entity.
func gestureName(g stationv1.Gesture) string {
	switch g {
	case stationv1.Gesture_GESTURE_LONG:
		return "long"
	case stationv1.Gesture_GESTURE_DOUBLE:
		return "double"
	}
	return "press"
}
