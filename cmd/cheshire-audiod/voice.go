// voice.go: the local remote: the command model hears words through music and
// our own answer, without a turn to the cloud.
package main

import (
	"github.com/alice-and-cheshire/cheshire/internal/audio/turn"
	"time"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/dsp"
	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

// voiceAction is what a remote word does: a command to the hub (Web API on
// the station's soloist device), a local volume step, or a stop of the answer and the
// music (the hub pauses Soloist on the PlaybackFinished hook).
type voiceAction struct {
	command string // VoiceCommand.command; "" means the hub is not told
	volStep int
	stop    bool
	// stat is the voice_commands key in telemetry
	stat string
}

// voiceRoutes maps a word to an action. The model's other words (выше, влево, домой ("up", "left", "home"),
// «включи свет» ("turn on the light")…) have no action here and do not cut the answer: their thresholds are 0.01-0.1.
// An empty word means PhraseID is unavailable: degrading to a plain stop word.
var voiceRoutes = map[string]voiceAction{
	// «включи» ("turn on") without «Алиса» no longer opens the microphone: the word constantly sounds on TV and in
	// conversations, and in 1.5 days all four such turns were other people's speech, which the hub answered
	// without checking the name (2026-12-01).
	"дальше":    {command: "next", stat: "next"}, // the track switches: the local stream continues by itself
	"следующий": {command: "next", stat: "next"},
	"назад":     {command: "prev", stat: "prev"},
	"играй":     {command: "resume", stat: "resume"},
	"продолжи":  {command: "resume", stat: "resume"},
	"пауза":     {stop: true, stat: "pause"}, // turned off locally; the hub pauses Soloist on the hook
	"громче":    {command: "louder", volStep: +10, stat: "louder"},
	"тише":      {command: "quieter", volStep: -10, stat: "quieter"},
	"лайк":      {command: "like", stat: "like"},
	"дизлайк":   {command: "dislike", stat: "dislike"},
	"стоп":      {command: "stop", stop: true, stat: "stop"},
	"хватит":    {command: "stop", stop: true, stat: "stop"},
	"замолчи":   {command: "stop", stop: true, stat: "stop"}, // exists only in the stop context: under an answer and a ring
	"":          {stop: true, stat: "stop"},
}

// alarmStopCommand is the VoiceCommand.command of the stop word: cheshired starts and stops the ring,
// the hub handles everything else (Spotify music, noise, the sleep timer); audiod reports that "stop" was said.
const alarmStopCommand = "stop"

// stopWordTurnWindow is how long after wake a stop word still counts as «Алиса, стоп» ("Alice, stop") and not as a word
// inside a long request («…и поставь стопку на стол», "…and put the glass on the table"). The owner wants stop to turn everything off
// right away, without "thinking" on the ring and without a trip to the hub (2026-11-30).
const stopWordTurnWindow = 2500 * time.Millisecond

// voiceCommand is a confirmed word of the main command model.
func (e *engine) voiceCommand() { e.voiceCommandFrom(e.stopword, "") }

// voiceCommandFrom maps a phrase ID → a word (words.txt of the command model or the context map) → a route.
func (e *engine) voiceCommandFrom(sp spotterFace, context string) {
	word := ""
	if id, err := sp.PhraseID(); err == nil && id >= 0 {
		if context == "" {
			word = e.cmdWords[id]
		} else {
			word = e.contextWords[context][id]
		}
	}
	if context != "" && word == "" {
		e.log.Debug("remote: unknown context phrase", "context", context)
		return
	}
	act, ok := voiceRoutes[word]
	// «Алиса, стоп» at the start of a turn: close the turn right here, turn everything off and tell the hub. The ring
	// does not get to go into "thinking", and the hub does not need to recognise the utterance.
	if e.turn != nil && ok && act.stat == "stop" && word != "" &&
		e.clock().Sub(e.turn.StartedAt()) < stopWordTurnWindow {
		e.log.Info("stop word ends the turn", "phrase", word, "turn", e.turn.ID())
		e.stats.VoiceCommand(act.stat)
		e.endTurn(stationv1.EndReason_END_REASON_CANCELLED, turn.DetectorStopWord)
		if e.stopSpeechFor(e.sound.alert) {
			e.stats.Interruption()
		}
		e.emit(&devicev1.FromAudio{Msg: &devicev1.FromAudio_VoiceCommand{VoiceCommand: &stationv1.VoiceCommand{
			Command: alarmStopCommand, Phrase: word,
		}}})
		return
	}
	// An alarm is ringing: «стоп» turns it off at any moment, mid-turn too: «Алиса,
	// стоп» would otherwise stop nothing without the hub, and the ring has to work without the hub.
	// The word is about the ring only: the music keeps playing (it was ducked under the ring and
	// comes back by itself once the ALERT stream is gone); a second «стоп» stops it (issue #7).
	if ok && act.stat == "stop" && e.sound.alert {
		e.log.Info("stop word while the station rings", "phrase", word)
		e.stats.VoiceCommand(act.stat)
		e.emit(&devicev1.FromAudio{Msg: &devicev1.FromAudio_VoiceCommand{VoiceCommand: &stationv1.VoiceCommand{
			Command: alarmStopCommand, Phrase: word,
		}}})
		if e.turn == nil && e.stopSpeechFor(true) {
			e.stats.Interruption()
		}
		return
	}
	// Other words in an active turn are already heard by the wake path: the hub parses the whole utterance
	// («алиса, громче», "alice, louder", is a tool step of the agent). Do not trigger twice.
	if e.turn != nil {
		e.log.Debug("remote: word during turn, hub will handle it", "phrase", word)
		return
	}
	if !ok {
		e.log.Debug("remote: word has no action", "phrase", word)
		return
	}
	e.log.Info("remote control word", "phrase", word)
	e.stats.VoiceCommand(act.stat)
	if act.volStep != 0 && e.vol != nil {
		e.vol.VolStep(act.volStep)
	}
	if act.stop {
		e.log.Info("stop word confirmed", "phrase", word)
		if e.stopper != nil && e.stopper.StopSpeechAndMedia() {
			e.stats.Interruption()
		}
	}
	if act.command != "" {
		e.emit(&devicev1.FromAudio{Msg: &devicev1.FromAudio_VoiceCommand{VoiceCommand: &stationv1.VoiceCommand{
			Command: act.command, Phrase: word,
		}}})
	}
}

// stopSpeechFor is what the stop word silences: during a ring only the speech over it (the label),
// the ring itself is cheshired's and the music stays; otherwise the answer and the music, as stock.
// true means there was something to interrupt.
func (e *engine) stopSpeechFor(ringing bool) bool {
	if e.stopper == nil {
		return false
	}
	if ringing {
		return e.stopper.StopSpeech()
	}
	return e.stopper.StopSpeechAndMedia()
}

// selectedCommand picks one model per period so that two spotters do not
// execute one command twice. video/navi can be chosen explicitly
// (CHESHIRE_COMMAND_CONTEXT) for a test or a future UI state.
func (e *engine) selectedCommand() (spotterFace, string) {
	if len(e.contextCommands) == 0 {
		return e.stopword, ""
	}
	context := e.commandContext
	if context == "" {
		switch {
		case e.sound.tts, e.sound.alert: // a ring needs the same "stop" model as an answer
			context = "stop"
		case e.sound.any:
			context = "music"
		default:
			context = "general"
		}
	}
	if sp := e.contextCommands[context]; sp != nil {
		return sp, context
	}
	return e.stopword, ""
}

// feedCommandModel feeds a period of the speech channel to the command model and parses its events.
// The model is fed ALWAYS (idle too): «громче»/«тише» ("louder"/"quieter") change the volume at
// any moment (2026-10-27). It hears the same channel as STT, not the feed of
// «Алиса»: on the pm/mixed outputs our own answer is 10-40 times louder than silence
// (RMS 170-280 versus 17) and drowns out the person. Running recordings through the model on
// the speaker (2026-11-06, docs/hardware.md): «Алиса, стоп» under an answer 1 of 10, on
// the clean AEC channel 10 of 10, and not a single false detection in 275 s of speech.
func (e *engine) feedCommandModel(speech []float32) {
	sp, context := e.selectedCommand()
	if sp == nil {
		return
	}
	start := time.Now()
	defer func() { e.diag.stop.Add(time.Since(start)) }()
	if len(speech) > 0 {
		e.stopFeed = dsp.ToInt16(e.stopFeed, speech)
		consumed, err := sp.Submit(e.stopFeed)
		if err != nil {
			e.fault("stopword", err, false)
		}
		e.stats.StopwordFed(!consumed)
		e.watchSpeechUnderTTS(speech)
	}
	if err := drainSpotter(sp, func(ev yevil.Event) bool {
		if ev.IsConfirmedActivation() {
			e.voiceCommandFrom(sp, context)
			return true
		}
		e.log.Debug("stop-word event", "event", ev.String())
		return false
	}); err != nil {
		e.fault("stopword", err, false)
	}
}

// watchSpeechUnderTTS reports, once a second of an answer, the peak of the speech channel: whether a person's voice got through
// AEC when the stop word did not fire. No microphone recording is needed for this.
func (e *engine) watchSpeechUnderTTS(speech []float32) {
	if !e.sound.tts {
		e.ttsPeak, e.ttsPeakPeriods = 0, 0
		return
	}
	e.ttsPeak = max(e.ttsPeak, dsp.RMS16(speech))
	if e.ttsPeakPeriods++; e.ttsPeakPeriods >= 31 {
		e.log.Debug("speech channel during response", "peak", int(e.ttsPeak))
		e.ttsPeak, e.ttsPeakPeriods = 0, 0
	}
}
