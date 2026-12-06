// Package endspeech decides the end of a phrase on the hub (docs/plan.md, phase 5; the stock
// pattern: the speaker streams audio, the server decides the end of the utterance).
// The speaker sends the RMS of every frame (AudioFrame.vad_rms, the same int16 units as its VAD),
// the hub runs its own detector and closes the turn with a stop_listening command when the phrase
// has ended. In a quiet room the speaker closes the turn itself: its threshold is lower and it
// needs half as much silence. The hub guards against noise that holds the speaker's VAD open:
// speech must sound continuously (SpeechRunMs), so that single background peaks (a Mac's fan next
// to the speaker alternates loud/quiet every period) do not keep the turn open (a live case on
// 2026-10-26: the turn always ran to the 12 s ceiling, docs/mini1-led-registers.md), and must not
// be much quieter than this turn's voice (VoiceShare). The hub's turn receiver runs the detector
// (internal/hub, turnrx.go); settings are CHESHIRE_HUB_* (ConfigFrom).
package endspeech

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/audio/vad"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
)

// frameMs — the length of an uplink frame. Turn time is counted in frames, not by the hub's clock:
// the network brings them in bursts (the whole preroll at once, and after a Wi-Fi hiccup it also
// catches up), and by the clock such a hiccup would look like silence.
const frameMs = 20

// Config — the detector's parameters; stricter than the speaker's VAD (turn.go: Ratio 2.5, Min 25,
// dips in the middle of speech are forgiven) and more patient than it.
type Config struct {
	Ratio        float64 // speech = RMS > floor × Ratio
	Min          float64 // the threshold's minimum in int16 units
	VoiceShare   float64 // and no quieter than this share of the turn's loudest voice
	EndSilenceMs int     // silence after established speech = the end
	SpeechRunMs  int     // how many consecutive frames above the threshold count as speech
	FloorStart   float64 // the starting noise floor (int16 units, as in audiod)
}

// Defaults — the detector's parameters unless CHESHIRE_HUB_* changes them.
func Defaults() Config {
	return Config{
		Ratio: 3,
		Min:   60,
		// Background an order of magnitude quieter than the voice (a TV, a Mac) does not count as
		// speech, and words quieter than «Алиса» itself do: −12 dB from the word with a margin. By the
		// noise floor alone the background would count as speech: the floor lies in the dips between its words.
		VoiceShare: 0.25,
		// Longer than the speaker's pause after the word (engine.go defaultWakeGraceMs) and twice its
		// end silence: the hub must not fire before it while it hears speech. With both at 1500 and a
		// threshold above the speech, the hub closed the turn mid-phrase: 8 of its 9 closes in the
		// speaker logs of November 5-6 landed within 1.9 s of the word's confirmation.
		EndSilenceMs: 3000,
		SpeechRunMs:  120, // 6 frames × 20 ms: single background peaks are not speech
		FloorStart:   200,
	}
}

// Detector — the detector of one turn. Not thread-safe: it lives inside the hub's session loop,
// like the turn's muxer.
type Detector struct {
	cfg   Config
	floor float64
	voice float64 // the loudest frame of confirmed speech: this turn's voice

	above     int  // consecutive frames above the threshold
	hadSpeech bool // there has been speech (otherwise the turn is not closed: the speaker gives up with NO_SPEECH itself)
	silentMs  int  // sound time since the last confirmed speech
	closed    bool // fired: the decision no longer changes
	frames    int  // frames with RMS, for diagnostics
	env       envelope
}

// New — the detector of a new turn.
func New(cfg Config) *Detector {
	return &Detector{cfg: cfg, floor: cfg.FloorStart}
}

// Frame — one frame of the turn; rms=0 (a follow-up preroll, old audiod) counts as neither speech
// nor noise, but time passes. Returns true when the turn should be closed (once).
func (d *Detector) Frame(rms uint32) bool {
	d.env.add(rms)
	if d.closed {
		return false
	}
	d.silentMs += frameMs
	if rms > 0 {
		d.frames++
		d.listen(float64(rms))
	}
	if d.hadSpeech && d.silentMs > d.cfg.EndSilenceMs {
		d.closed = true
		return true
	}
	return false
}

func (d *Detector) listen(rms float64) {
	if rms > d.threshold() {
		d.above++
		if d.above >= d.cfg.SpeechRunMs/frameMs {
			d.hadSpeech = true
			d.silentMs = 0
			d.voice = max(d.voice, rms)
		}
	} else {
		d.above = 0
	}
	d.floor = vad.NextFloor(d.floor, rms, frameMs*time.Millisecond)
}

// Level — the voice loudness in the turn (envelope.level): the UI overview shows it.
func (d *Detector) Level() uint32 { return d.env.level() }

// Floor — the turn's noise floor (the end-of-turn journal).
func (d *Detector) Floor() float64 { return d.floor }

// Voice — the loudest frame of the turn's confirmed speech.
func (d *Detector) Voice() float64 { return d.voice }

// Envelope — the turn's loudness in 100 ms steps, space-separated (the end-of-turn journal).
func (d *Detector) Envelope() string { return d.env.String() }

func (d *Detector) threshold() float64 {
	return max(d.floor*d.cfg.Ratio, d.cfg.Min, d.voice*d.cfg.VoiceShare)
}

// envelope — the turn's loudness for the journal: the RMS maximum for every 100 ms. Without it the
// thresholds were tuned blind: the speaker writes one RMS per half second. Speech itself does not get here.
type envelope struct {
	steps []uint32
	peak  uint32
	n     int
	top   [envLevelSteps]uint32 // the loudest steps, descending
}

const (
	envStepFrames = 5
	envMaxSteps   = 300 // the turn's ceiling is 12 s, with a margin for someone else's audiod
	envLevelSteps = 3   // 0.3 s of voice: «Алиса» itself lasts about 0.5 s
)

func (e *envelope) add(rms uint32) {
	e.peak = max(e.peak, rms)
	if e.n++; e.n < envStepFrames {
		return
	}
	if len(e.steps) < envMaxSteps {
		e.steps = append(e.steps, e.peak)
	}
	v := e.peak
	for i := range e.top {
		if v > e.top[i] {
			e.top[i], v = v, e.top[i]
		}
	}
	e.peak, e.n = 0, 0
}

// level — the voice loudness in the turn: the mean of the loudest steps. A single click does not define it.
func (e *envelope) level() uint32 {
	var sum uint32
	for _, v := range e.top {
		sum += v
	}
	return sum / envLevelSteps
}

func (e *envelope) String() string {
	var b strings.Builder
	for i, v := range e.steps {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(strconv.FormatUint(uint64(v), 10))
	}
	return b.String()
}

// ConfigFrom — the defaults overridden from settings (tuning the hub is one pod deploy, without
// flashing the speakers): CHESHIRE_HUB_VAD_RATIO, CHESHIRE_HUB_VAD_MIN, CHESHIRE_HUB_VOICE_SHARE,
// CHESHIRE_HUB_END_SILENCE_MS, CHESHIRE_HUB_SPEECH_RUN_MS. Garbage and non-positive values are an
// error: zero here is not "off" but a broken detector that closes the turn on the very first frame.
func ConfigFrom(src settings.Source) (Config, error) {
	cfg := Defaults()
	var errs []error
	floats := []struct {
		key string
		dst *float64
	}{
		{"CHESHIRE_HUB_VAD_RATIO", &cfg.Ratio},
		{"CHESHIRE_HUB_VAD_MIN", &cfg.Min},
		{"CHESHIRE_HUB_VOICE_SHARE", &cfg.VoiceShare},
	}
	for _, f := range floats {
		v, err := settings.Float(src, f.key, *f.dst)
		if err == nil && v <= 0 {
			err = fmt.Errorf("%s must be positive, got %v", f.key, v)
		}
		errs = append(errs, err)
		if err == nil {
			*f.dst = v
		}
	}
	ints := []struct {
		key string
		dst *int
	}{
		{"CHESHIRE_HUB_END_SILENCE_MS", &cfg.EndSilenceMs},
		{"CHESHIRE_HUB_SPEECH_RUN_MS", &cfg.SpeechRunMs},
	}
	for _, f := range ints {
		v, err := settings.Int(src, f.key, *f.dst)
		if err == nil && v <= 0 {
			err = fmt.Errorf("%s must be positive, got %v", f.key, v)
		}
		errs = append(errs, err)
		if err == nil {
			*f.dst = v
		}
	}
	return cfg, errors.Join(errs...)
}
