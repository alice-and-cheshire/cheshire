// Package ringtone is the sounds the speaker makes by itself, without the hub and TTS:
// the ring of a timer, an alarm, a reminder, and a short "no connection" signal.
//
// There is not a single asset file: the sound is synthesized in Go from a description (Pattern), so
// it is the same on Midi and Mini, deterministic (tests compare PCM byte by byte)
// and does not depend on what is on the rootfs. The format is the same as the hub's speech:
// PCM S16LE 24 kHz mono, audiod upsamples it to its own 48 kHz stereo.
//
// The timbre is a "bell": the fundamental, the octave and an inharmonic third partial with
// exponential decay. A pure sine on a small speaker sounds like
// the beep of a test generator, while a bell has a soft attack and a tail that does not
// hurt the ear even at 7 in the morning.
package ringtone

import (
	"math"
	"time"
)

// Rate is the sample rate of all sounds of the package (as with the hub's TTS).
const Rate = 24000

// Note is one note of a pattern: where in the cycle it starts and how long it lasts.
type Note struct {
	Freq   float64       // Hz of the fundamental
	Start  time.Duration // from the start of the cycle
	Length time.Duration // including the decay tail
	Level  float64       // 0..1 relative to Peak; 0 means 1
}

// Pattern is a ring cycle: notes over silence. The cycle repeats until the ring
// is stopped; one-shot signals (Offline) play it once.
type Pattern struct {
	Name  string
	Cycle time.Duration
	Notes []Note
	// Peak is the sample peak at the ring's full volume, as a fraction of full scale. Below 1
	// so the sum of the notes and audiod's mixer do not clip.
	Peak float64
	// Decay is the bell's decay constant.
	Decay time.Duration
}

// Equal-tempered notes the patterns use.
const (
	noteD5  = 587.33
	noteE5  = 659.25
	noteF5  = 698.46
	noteG5  = 783.99
	noteA5  = 880.00
	noteC5  = 523.25
	noteC6  = 1046.50
	noteBb4 = 466.16
)

// Timer is a top-down "ding-dong": short and recognisable, a kitchen timer.
func Timer() Pattern {
	return Pattern{
		Name: "timer", Cycle: 1600 * time.Millisecond, Peak: 0.5, Decay: 350 * time.Millisecond,
		Notes: []Note{
			{Freq: noteA5, Start: 0, Length: 700 * time.Millisecond},
			{Freq: noteF5, Start: 350 * time.Millisecond, Length: 900 * time.Millisecond},
		},
	}
}

// Alarm is a rising C major arpeggio and a pause: it wakes without scaring.
func Alarm() Pattern {
	return Pattern{
		Name: "alarm", Cycle: 2400 * time.Millisecond, Peak: 0.5, Decay: 420 * time.Millisecond,
		Notes: []Note{
			{Freq: noteC5, Start: 0, Length: 600 * time.Millisecond},
			{Freq: noteE5, Start: 180 * time.Millisecond, Length: 600 * time.Millisecond},
			{Freq: noteG5, Start: 360 * time.Millisecond, Length: 700 * time.Millisecond},
			{Freq: noteC6, Start: 540 * time.Millisecond, Length: 1100 * time.Millisecond},
		},
	}
}

// Reminder is two soft equal strikes and a long silence: "something to do", not an alarm.
func Reminder() Pattern {
	return Pattern{
		Name: "reminder", Cycle: 3 * time.Second, Peak: 0.45, Decay: 300 * time.Millisecond,
		Notes: []Note{
			{Freq: noteG5, Start: 0, Length: 500 * time.Millisecond, Level: 0.8},
			{Freq: noteG5, Start: 260 * time.Millisecond, Length: 900 * time.Millisecond},
		},
	}
}

// Offline is "no connection": two notes down, short and quieter than the rings. Plays once
// when a person called the speaker and there is no hub.
func Offline() Pattern {
	return Pattern{
		Name: "offline", Cycle: 700 * time.Millisecond, Peak: 0.32, Decay: 180 * time.Millisecond,
		Notes: []Note{
			{Freq: noteG5, Start: 0, Length: 260 * time.Millisecond},
			{Freq: noteD5, Start: 170 * time.Millisecond, Length: 330 * time.Millisecond, Level: 0.9},
			{Freq: noteBb4, Start: 170 * time.Millisecond, Length: 330 * time.Millisecond, Level: 0.35},
		},
	}
}

// ForKind returns the ring pattern for a schedule kind (timer | alarm | reminder);
// an unknown kind rings like a timer.
func ForKind(kind string) Pattern {
	switch kind {
	case "alarm":
		return Alarm()
	case "reminder":
		return Reminder()
	default:
		return Timer()
	}
}

// Lengths of the note edges: an attack without a click and a short release at the end, so a cut
// decay tail does not click where it meets silence.
const (
	attack  = 6 * time.Millisecond
	release = 25 * time.Millisecond
)

// Bell partials: the octave and an inharmonic (non-integer) third; that one makes
// the sound "metallic" rather than organ-like.
var partials = []struct{ ratio, level, decay float64 }{
	{1, 1, 1},
	{2, 0.32, 0.6},
	{2.76, 0.12, 0.4},
}

// Render renders one pattern cycle to PCM. A pure function: the same pattern gives the same samples.
func (p Pattern) Render() []int16 {
	n := samples(p.Cycle)
	mix := make([]float64, n)
	for _, note := range p.Notes {
		renderNote(mix, note, p.Decay)
	}
	// Notes may overlap (the tail of one and the attack of another): normalise by the sum, not
	// by one note, so the cycle peak is exactly Peak.
	var peak float64
	for _, v := range mix {
		peak = math.Max(peak, math.Abs(v))
	}
	out := make([]int16, n)
	if peak == 0 {
		return out
	}
	k := p.Peak * 32767 / peak
	for i, v := range mix {
		out[i] = int16(math.Round(v * k))
	}
	return out
}

func renderNote(mix []float64, note Note, decay time.Duration) {
	start, length := samples(note.Start), samples(note.Length)
	level := note.Level
	if level <= 0 {
		level = 1
	}
	tau := decay.Seconds()
	if tau <= 0 {
		tau = 0.3
	}
	att, rel := samples(attack), samples(release)
	for i := 0; i < length && start+i < len(mix); i++ {
		t := float64(i) / Rate
		var v float64
		for _, h := range partials {
			v += h.level * math.Exp(-t/(tau*h.decay)) * math.Sin(2*math.Pi*note.Freq*h.ratio*t)
		}
		mix[start+i] += level * v * edge(i, length, att, rel)
	}
}

// edge is the envelope of the note edges: a raised cosine on the attack and on the release.
func edge(i, length, att, rel int) float64 {
	switch {
	case i < att:
		return 0.5 - 0.5*math.Cos(math.Pi*float64(i)/float64(att))
	case i >= length-rel:
		return 0.5 - 0.5*math.Cos(math.Pi*float64(length-i)/float64(rel))
	}
	return 1
}

// samples is a duration in samples at Rate.
func samples(d time.Duration) int { return int(d * Rate / time.Second) }
