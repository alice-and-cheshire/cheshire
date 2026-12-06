// endspeech_test.go — the hub's end-of-speech detector: a quiet room, background peaks (a fan), a
// preroll without RMS. Scenarios from live diagnostics on 2026-10-26 (docs/mini1-led-registers.md).
package endspeech

import (
	"testing"
)

func cfg() Config { return Defaults() }

// speechThenSilence — n frames of "speech" (RMS above the threshold), then silence.
func speechThenSilence(t *testing.T, d *Detector, loud, quiet uint32, speechFrames, silenceMs int) bool {
	t.Helper()
	for i := 0; i < speechFrames; i++ {
		if d.Frame(loud) {
			t.Fatalf("closed on speech, frame %d", i)
		}
	}
	for ms := 20; ms <= silenceMs; ms += 20 {
		if d.Frame(quiet) {
			return true
		}
	}
	return false
}

func TestQuietRoomClosesAfterSpeech(t *testing.T) {
	// Speech for 1 s (RMS 800), silence (RMS 100): closes EndSilenceMs after the last speech frame,
	// not earlier.
	if speechThenSilence(t, New(cfg()), 800, 100, 50, 2900) {
		t.Fatal("closed before EndSilenceMs")
	}
	if !speechThenSilence(t, New(cfg()), 800, 100, 50, 3100) {
		t.Fatal("the turn did not close after 3.1 s of silence")
	}
}

func TestNoSpeechNeverCloses(t *testing.T) {
	// Noise only: the detector does not close the turn; the speaker gives up with NO_SPEECH itself,
	// and the hub must not get ahead of it on the initial silence.
	d := New(cfg())
	for i := 0; i < 300; i++ { // 6 s of noise at RMS 300 against a floor of 200: above the threshold?
		if d.Frame(300) {
			t.Fatal("closed without established speech")
		}
	}
}

func TestFanSpikesDontHoldTurnOpen(t *testing.T) {
	// A Mac's fan: RMS alternates ~1000 every other period. There was speech (1 s in a row), then a
	// background "saw": the run requirement (SpeechRunMs) keeps single peaks from counting as speech,
	// so the turn closes on silence.
	d := New(cfg())
	for i := 0; i < 50; i++ { // 1 s of speech
		d.Frame(900)
	}
	for i := 0; i < 200; i++ { // 4 s of saw: 1000 every other frame over a background of 120
		loud := uint32(120)
		if i%2 == 0 {
			loud = 1000
		}
		if d.Frame(loud) {
			return // closed in the middle of the saw: what we want
		}
	}
	t.Fatal("the background saw kept the turn open for 4 s")
}

func TestPrerollZeroRmsSkipped(t *testing.T) {
	// The preroll (vad_rms=0) does not move the detector: neither the floor nor the close.
	d := New(cfg())
	for i := 0; i < 500; i++ {
		if d.Frame(0) {
			t.Fatal("zero RMS closed the turn")
		}
	}
	if d.frames != 0 {
		t.Fatalf("zero frames counted: %d", d.frames)
	}
}

func TestClosesOnlyOnce(t *testing.T) {
	d := New(cfg())
	if !speechThenSilence(t, d, 800, 100, 50, 3100) {
		t.Fatal("the first close did not happen")
	}
	if d.Frame(800) {
		t.Fatal("closed a second time")
	}
}

func TestShortBurstAfterSilenceDoesNotExtend(t *testing.T) {
	// After speech, silence, then a single peak (a door slam): it is shorter than SpeechRunMs and
	// must not extend the turn. We check that the close happened within the window from the last
	// real speech, not from the peak.
	d := New(cfg())
	for i := 0; i < 50; i++ { // 1 s of speech
		d.Frame(900)
	}
	for i := 0; i < 20; i++ { // 400 ms of silence
		d.Frame(100)
	}
	d.Frame(1500)              // a single peak: run count = 1
	for i := 0; i < 135; i++ { // 2.7 s of silence: 3 s from speech expire around frame 130
		if d.Frame(100) {
			return // closed counting from speech; the peak did not extend it
		}
	}
	t.Fatal("a single peak extended the turn")
}

// feeder — the turn's frames, 20 ms each. At the start of the turn: room silence and the wake word,
// as the preroll brings them.
type feeder struct {
	t *testing.T
	d *Detector
}

func wakeTurn(t *testing.T, wakeRMS uint32) *feeder {
	t.Helper()
	f := &feeder{t: t, d: New(cfg())}
	f.frames(6, 40)
	f.frames(wakeRMS, 35)
	return f
}

// frames — n frames of this RMS; true if the detector closed the turn on them.
func (f *feeder) frames(rms uint32, n int) bool {
	f.t.Helper()
	for range n {
		if f.d.Frame(rms) {
			return true
		}
	}
	return false
}

// syllables — speech with syllables: loud frames and dips between them.
func (f *feeder) syllables(rms uint32, seconds float64) bool {
	f.t.Helper()
	for range int(seconds * 50 / 12) {
		if f.frames(rms, 9) || f.frames(30, 3) {
			return true
		}
	}
	return false
}

// A live case on 2026-11-02: «Алиса, как мормоны нашли золотые скрижали» was cut off at
// «нашлизала» 1.5 s after the wake word. The speech was steadier and quieter than «Алиса» itself,
// and the noise floor raised by that word kept the threshold above it. 8 of 9 hub closes in the logs
// of November 5-6 landed within 1.9 s of the confirmation.
func TestPhraseAfterWakeIsHeardOut(t *testing.T) {
	f := wakeTurn(t, 350)
	if f.syllables(140, 3) {
		t.Fatalf("closed mid-phrase, %d frames from the start", f.d.frames)
	}
	if f.frames(8, 2900/20) {
		t.Fatal("closed before the end silence after the phrase")
	}
	if !f.frames(8, 200/20) {
		t.Fatal("did not close after the end silence")
	}
}

// A pause between «Алиса» and the command: the person waits for the ring and thinks.
func TestPauseAfterWakeKeepsTurnOpen(t *testing.T) {
	f := wakeTurn(t, 350)
	if f.frames(8, 2700/20) {
		t.Fatal("closed in the pause after the wake word")
	}
	if f.syllables(140, 1) {
		t.Fatal("closed on the command")
	}
	if !f.frames(8, 3100/20) {
		t.Fatal("did not close after the command")
	}
}

// A loud voice, the background much quieter and with dips (a Mac, a TV): the lower envelope is low,
// and by it alone the background would count as speech and hold the turn to the 12 s ceiling.
func TestBackgroundBelowVoiceDoesNotHoldTurn(t *testing.T) {
	f := wakeTurn(t, 700)
	if f.syllables(600, 1) {
		t.Fatal("closed on the command")
	}
	if !f.syllables(120, 3.3) {
		t.Fatal("background an order of magnitude quieter than the voice keeps the turn open")
	}
}

// The envelope for the journal: the RMS maximum for every 5 frames, an incomplete tail not shown.
func TestEnvelopeSteps(t *testing.T) {
	d := New(cfg())
	for _, rms := range []uint32{1, 9, 2, 3, 4, 7, 7, 7, 7, 8, 5} {
		d.Frame(rms)
	}
	if got := d.env.String(); got != "9 8" {
		t.Fatalf("envelope %q, want %q", got, "9 8")
	}
}

// A single click does not define the word's level.
func TestEnvelopeLevelIgnoresSingleSpike(t *testing.T) {
	var e envelope
	feed := func(rms uint32, steps int) {
		for range steps * envStepFrames {
			e.add(rms)
		}
	}
	feed(30, 9)
	if got := e.level(); got != 30 {
		t.Fatalf("noise: level %d", got)
	}
	feed(3000, 1)
	if got := e.level(); got != (3000+30+30)/3 {
		t.Fatalf("click: level %d", got)
	}
	feed(600, 5)
	if got := e.level(); got != (3000+600+600)/3 {
		t.Fatalf("voice: level %d", got)
	}
}
