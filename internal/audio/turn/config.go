package turn

import (
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

const (
	// DefaultEndSilenceMs: silence after speech = end of the phrase. It was 900:
	// natural pauses («алиса… [думает] …включи музыку Найка Борзова») are
	// longer, and the turn broke off mid-phrase ("cuts off too early", 2026-10-27). 1500
	// leaves room for unhurried speech.
	DefaultEndSilenceMs = 1500
	// DefaultWakeGraceMs is how long to wait after the wake word for the command
	// to start. End silence is not enough here: the person waits for the ring and collects
	// their thoughts, but the turn closed 1.5 s after «Алиса», and the command went
	// nowhere. The hub waits longer (internal/hub/endspeech).
	DefaultWakeGraceMs = 2500
	// WakeTail: for this long after the word is confirmed, speech counts as its end,
	// not as a command: the spotter fires before the word finishes.
	WakeTail          = 300 * time.Millisecond
	DefaultNoSpeechMs = 3000 // nobody spoke after wake
	// DefaultMaxMs: 12 s instead of 30. In one room with a Midi/background noise the Mini's
	// microphone hears someone else's answer, the VAD never closes and the turn runs up to the ceiling:
	// the answer comes half a minute later, and STT transcribes someone else's speech
	// ("empty sample"). The 12 s ceiling cuts this tail off (2026-10-26).
	DefaultMaxMs     = 12000
	DefaultPrerollMs = 1500
	// ListenSettle: in the first moments of a window without a wake word, sound is still playing out of
	// the ALSA buffer: it is recorded but does not count as speech.
	ListenSettle = 300 * time.Millisecond
	// interwordGraceMs: a gap between words shorter than this does not break the speech
	// build-up (two Midi periods).
	interwordGraceMs = 64
)

// Config holds the turn parameters; AudioConfig from cheshired changes some of them.
type Config struct {
	PrerollMs    int
	EndSilenceMs int
	WakeGraceMs  int
	NoSpeechMs   int
	MaxMs        int
	// VAD: speech threshold above the noise floor (a multiplier), minimum int16 RMS.
	VADRatio float64
	VADMin   float64
	// SpeechRunMs is how much continuous time above the threshold counts as speech.
	SpeechRunMs int
}

// DefaultConfig holds values checked live.
func DefaultConfig() Config {
	return Config{
		PrerollMs:    DefaultPrerollMs,
		EndSilenceMs: DefaultEndSilenceMs,
		WakeGraceMs:  DefaultWakeGraceMs,
		NoSpeechMs:   DefaultNoSpeechMs,
		MaxMs:        DefaultMaxMs,
		// The Midi microphones are quiet by nature (ambient 30–90 int16 RMS,
		// hardware.md): speech at 1–2 m gives ~150–600; on the AEC channel a quiet
		// bedroom is 5-9 (2026-11-06). The multiplier applies to the lower envelope,
		// so it is larger than the former 1.6 applied to the mean. A threshold above speech breaks
		// the phrase: rms 146 at a threshold of 367 (2026-10-25). Min 25, not 50: the amlogic
		// capture flips between GOOD and BAD, and in BAD all speech is RMS 20–60 (live case
		// 2026-10-26 18:33: with min 50 the turn closed after 0.9 s, cutting the
		// phrase); with 25 the threshold in the BAD phase lies on the noise floor (~30) and speech
		// crosses it; a healthy microphone does not care about the minimum.
		VADRatio: 2.5,
		VADMin:   25,
		// Speech must sound continuously this long to count: a single
		// peak does not arm the end silence (quiet room: floor ~40, threshold ~60,
		// random noise above it, and the turn died after 400 ms, 2026-10-26).
		SpeechRunMs: 120,
	}
}

// Threshold is the speech threshold above the noise floor.
func (c Config) Threshold(floor float64) float64 {
	return max(floor*c.VADRatio, c.VADMin)
}

// Detector says who closed the turn: keys of SpeechEnded.detector and AudioStats.turn_ends.
type Detector string

const (
	DetectorRMSVAD     Detector = "rms_vad"
	DetectorNeuralVAD  Detector = "neural_vad"
	DetectorIntonation Detector = "intonation"
	DetectorHub        Detector = "hub"
	DetectorMaxLength  Detector = "max_length"
	DetectorNoSpeech   Detector = "no_speech"
	DetectorCancelled  Detector = "cancelled"
	DetectorStopWord   Detector = "stop_word" // «Алиса, стоп»: the stop word closed the turn on the station
)

// DetectorFor is the detector of a turn closed from outside (button, mute, hub).
func DetectorFor(reason stationv1.EndReason) Detector {
	switch reason {
	case stationv1.EndReason_END_REASON_HUB_SILENCE:
		return DetectorHub
	case stationv1.EndReason_END_REASON_MAX_LENGTH:
		return DetectorMaxLength
	case stationv1.EndReason_END_REASON_NO_SPEECH:
		return DetectorNoSpeech
	case stationv1.EndReason_END_REASON_SILENCE:
		return DetectorRMSVAD
	default:
		return DetectorCancelled
	}
}
