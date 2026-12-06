package main

import (
	"context"
	"encoding/binary"
	"errors"
	"log/slog"
	"math"
	"sync"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/biotraits"
	"github.com/alice-and-cheshire/cheshire/internal/audio/ecapa"
	"github.com/alice-and-cheshire/cheshire/internal/audio/stats"
)

// fakeVoiceprint is ECAPA without a model: returns vec after delay, remembers what it heard.
type fakeVoiceprint struct {
	mu      sync.Mutex
	vec     []float32
	err     error
	delay   time.Duration
	calls   int
	samples int
}

func (f *fakeVoiceprint) Voiceprint(pcm []int16) ([]float32, error) {
	time.Sleep(f.delay)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.samples = len(pcm)
	return f.vec, f.err
}

func (f *fakeVoiceprint) seen() (calls, samples int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls, f.samples
}

// tone is speech for a turn: a sine with amplitude amp (1 is full scale), ms milliseconds @16 kHz.
func tone(ms int, amp float32) []float32 {
	out := make([]float32, 16*ms)
	for i := range out {
		out[i] = amp * float32(math.Sin(2*math.Pi*220*float64(i)/16000))
	}
	return out
}

// vpTurn returns an engine with voiceprints (and RNNT, if given) and a turn: silence, speechMs of speech, silence.
func vpTurn(t *testing.T, vp *fakeVoiceprint, timeout time.Duration, rnnt *fakeRNNT, speechMs int) (*engine, *stats.Collector) {
	t.Helper()
	m := engineModels{voiceprint: vp}
	if rnnt != nil {
		m.rnnt = rnnt
	}
	return vpTurnWith(t, m, timeout, speechMs, 0.1)
}

// vpTurnWith is the same with any set of models and speech amplitude.
func vpTurnWith(t *testing.T, m engineModels, timeout time.Duration, speechMs int, amp float32) (*engine, *stats.Collector) {
	t.Helper()
	return vpTurnOpts(t, engineOptions{Models: m, VoiceprintTimeout: timeout}, speechMs, amp)
}

// vpTurnOpts is the same with any engine settings.
func vpTurnOpts(t *testing.T, o engineOptions, speechMs int, amp float32) (*engine, *stats.Collector) {
	t.Helper()
	st := stats.New(time.Now())
	o.Stats = st
	e := testEngine(o)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go e.vp.run(ctx)
	if e.asr != nil {
		go e.asr.run(ctx)
	}
	e.openWake("alisa")
	for _, chunk := range [][]float32{make([]float32, 16*300), tone(speechMs, amp), make([]float32, 16*700)} {
		if _, _, err := e.turn.Period(chunk, 10, e.clock(), e.enc); err != nil {
			t.Fatal(err)
		}
	}
	return e, st
}

func unitVec() []float32 {
	v := make([]float32, 512)
	v[3] = 1
	return v
}

// The voiceprint goes into SpeechEnded: float32 LE, the silence at the turn's edges cut off.
func TestSpeechEndedCarriesVoiceprint(t *testing.T) {
	vp := &fakeVoiceprint{vec: unitVec(), delay: 10 * time.Millisecond}
	e, st := vpTurn(t, vp, time.Second, nil, 1500)
	began := time.Now()
	e.endTurn(stationv1.EndReason_END_REASON_SILENCE, "rms_vad")
	if time.Since(began) > 5*time.Millisecond {
		t.Fatal("the voiceprint is computed on the audio thread")
	}
	se := endings(waitFor(t, e.out, isSpeechEnded))[0]
	if len(se.Voiceprint) != 512*4 || math.Float32frombits(binary.LittleEndian.Uint32(se.Voiceprint[12:])) != 1 {
		t.Fatalf("voiceprint of %d bytes", len(se.Voiceprint))
	}
	if _, samples := vp.seen(); samples < 16*1400 || samples > 16*1600 {
		t.Fatalf("%d samples went to ECAPA, want ~1.5 s of speech without silence", samples)
	}
	if v := st.Voiceprints(); v.Computed != 1 || v.Failed != 0 {
		t.Fatalf("counters %+v", v)
	}
	if se.VoiceprintModel != ecapa.ModelVersion {
		t.Fatalf("voiceprint version %q", se.VoiceprintModel)
	}
}

// Only the beginning of a long utterance goes into the voiceprint: SpeechEnded waits for ECAPA, and its time
// grows with the length of speech.
func TestVoiceprintSpeechCapped(t *testing.T) {
	vp := &fakeVoiceprint{vec: unitVec()}
	e, _ := vpTurnOpts(t, engineOptions{Models: engineModels{voiceprint: vp}, VoiceprintTimeout: time.Second,
		VoiceprintMaxSpeech: 2 * time.Second}, 5000, 0.1)
	e.endTurn(stationv1.EndReason_END_REASON_SILENCE, "rms_vad")
	if se := endings(waitFor(t, e.out, isSpeechEnded))[0]; len(se.Voiceprint) == 0 {
		t.Fatal("no voiceprint")
	}
	if _, samples := vp.seen(); samples != 2*16000 {
		t.Fatalf("%d samples went to ECAPA, want 2 s", samples)
	}
	// one window for both speakers: the profiles are shared
	if mini, midi := profile(platformMini), profile(platformMidi); mini.VoiceprintMaxSpeech != midi.VoiceprintMaxSpeech {
		t.Fatalf("window Mini %v, Midi %v", mini.VoiceprintMaxSpeech, midi.VoiceprintMaxSpeech)
	}
}

// Did not make it: SpeechEnded without a voiceprint, and on time.
func TestVoiceprintTimeout(t *testing.T) {
	vp := &fakeVoiceprint{vec: unitVec(), delay: 300 * time.Millisecond}
	e, st := vpTurn(t, vp, 30*time.Millisecond, nil, 1500)
	began := time.Now()
	e.endTurn(stationv1.EndReason_END_REASON_SILENCE, "rms_vad")
	se := endings(waitFor(t, e.out, isSpeechEnded))[0]
	if len(se.Voiceprint) != 0 || time.Since(began) > 250*time.Millisecond {
		t.Fatalf("timeout: %d bytes after %v", len(se.Voiceprint), time.Since(began))
	}
	if v := st.Voiceprints(); v.Failed != 1 || v.LastMs != 30 {
		t.Fatalf("counters %+v", v)
	}
}

// Less than a second of speech means no voiceprint and no model call; a model error also means none.
func TestVoiceprintTooShortAndError(t *testing.T) {
	vp := &fakeVoiceprint{vec: unitVec()}
	e, st := vpTurn(t, vp, time.Second, nil, 600)
	e.endTurn(stationv1.EndReason_END_REASON_SILENCE, "rms_vad")
	if se := endings(waitFor(t, e.out, isSpeechEnded))[0]; len(se.Voiceprint) != 0 {
		t.Fatal("a short utterance with a voiceprint")
	}
	if calls, _ := vp.seen(); calls != 0 || st.Voiceprints() != (stats.VoiceprintStats{}) {
		t.Fatal("a short utterance went to the model")
	}

	bad := &fakeVoiceprint{err: errors.New("tflite")}
	e, st = vpTurn(t, bad, time.Second, nil, 1500)
	e.endTurn(stationv1.EndReason_END_REASON_SILENCE, "rms_vad")
	if se := endings(waitFor(t, e.out, isSpeechEnded))[0]; len(se.Voiceprint) != 0 || st.Voiceprints().Failed != 1 {
		t.Fatal("model error")
	}
}

// RNNT and the voiceprint work in parallel: one SpeechEnded, with both, and no later than the slowest.
func TestVoiceprintAlongsideRNNT(t *testing.T) {
	vp := &fakeVoiceprint{vec: unitVec(), delay: 80 * time.Millisecond}
	asr := &fakeRNNT{flushed: "алиса стоп", delay: 80 * time.Millisecond}
	e, _ := vpTurn(t, vp, time.Second, asr, 1500)
	began := time.Now()
	e.endTurn(stationv1.EndReason_END_REASON_SILENCE, "rms_vad")
	msgs := waitFor(t, e.out, isSpeechEnded)
	took := time.Since(began)
	time.Sleep(20 * time.Millisecond)
	ends := endings(append(msgs, drain(e.out)...))
	if len(ends) != 1 || ends[0].Transcript != "алиса стоп" || len(ends[0].Voiceprint) == 0 {
		t.Fatalf("SpeechEnded %v", ends)
	}
	if took > 150*time.Millisecond {
		t.Fatalf("sequential, not parallel: %v", took)
	}
}

// A cancelled turn does not compute a voiceprint.
func TestCancelledTurnSkipsVoiceprint(t *testing.T) {
	vp := &fakeVoiceprint{vec: unitVec()}
	e, _ := vpTurn(t, vp, time.Second, nil, 1500)
	e.endTurn(stationv1.EndReason_END_REASON_CANCELLED, "cancelled")
	if se := endings(drain(e.out)); len(se) != 1 || len(se[0].Voiceprint) != 0 {
		t.Fatalf("SpeechEnded %v", se)
	}
}

// fakeTraits is the classifiers without a model: they remember the voiceprint and return tr or err.
type fakeTraits struct {
	mu  sync.Mutex
	tr  biotraits.Traits
	err error
	got []float32
}

func (f *fakeTraits) Traits(vp []float32) (biotraits.Traits, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = vp
	return f.tr, f.err
}

// Sex and age are computed from the same voiceprint and go into SpeechEnded together with it.
func TestSpeechEndedCarriesTraits(t *testing.T) {
	tr := &fakeTraits{tr: biotraits.Traits{ChildScore: 0.01, FemaleScore: 0.97, Female: true, AdultConfident: true, ModelVersion: "a+g"}}
	e, st := vpTurnWith(t, engineModels{voiceprint: &fakeVoiceprint{vec: unitVec()}, traits: tr}, time.Second, 1500, 0.1)
	e.endTurn(stationv1.EndReason_END_REASON_SILENCE, "rms_vad")
	se := endings(waitFor(t, e.out, isSpeechEnded))[0]
	g := se.GetTraits()
	if len(se.Voiceprint) == 0 || g == nil || !g.Female || g.Child || !g.AdultConfident || g.FemaleScore != 0.97 || g.ModelVersion != "a+g" {
		t.Fatalf("traits %v", g)
	}
	tr.mu.Lock()
	got := tr.got
	tr.mu.Unlock()
	if len(got) != 512 || got[3] != 1 {
		t.Fatal("the classifier did not get the utterance's voiceprint")
	}
	if s := st.Snapshot(); s.SpeakerTraits != 1 || s.SpeakerTraitsFailures != 0 {
		t.Fatalf("counters %v/%v", s.SpeakerTraits, s.SpeakerTraitsFailures)
	}
}

// A classifier error does not touch the voiceprint.
func TestTraitsErrorKeepsVoiceprint(t *testing.T) {
	tr := &fakeTraits{err: biotraits.ErrNotNumber}
	e, st := vpTurnWith(t, engineModels{voiceprint: &fakeVoiceprint{vec: unitVec()}, traits: tr}, time.Second, 1500, 0.1)
	e.endTurn(stationv1.EndReason_END_REASON_SILENCE, "rms_vad")
	se := endings(waitFor(t, e.out, isSpeechEnded))[0]
	if len(se.Voiceprint) == 0 || se.Traits != nil {
		t.Fatalf("voiceprint of %d bytes, traits %v", len(se.Voiceprint), se.Traits)
	}
	if s := st.Snapshot(); s.SpeakerTraitsFailures != 1 || s.Voiceprints != 1 {
		t.Fatalf("counters %v/%v", s.SpeakerTraitsFailures, s.Voiceprints)
	}
}

// Speech hitting full scale gets no voiceprint: clipped sound shifts it more than the hub's margin.
func TestClippedSpeechSkipsVoiceprint(t *testing.T) {
	vp := &fakeVoiceprint{vec: unitVec()}
	e, st := vpTurnWith(t, engineModels{voiceprint: vp}, time.Second, 1500, 1.5)
	e.endTurn(stationv1.EndReason_END_REASON_SILENCE, "rms_vad")
	se := endings(waitFor(t, e.out, isSpeechEnded))[0]
	if calls, _ := vp.seen(); len(se.Voiceprint) != 0 || calls != 0 || st.Voiceprints().Failed != 1 {
		t.Fatalf("clipped speech: %d bytes, %d calls", len(se.Voiceprint), calls)
	}
	if clippedShare([]int16{32767, 0, -32768, 5}) != 0.5 || clippedShare(nil) != 0 {
		t.Fatal("share")
	}
}

func TestBuildSpeakerTraitsStatuses(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	cfg := profile(platformMini)
	if cfg.SpeakerTraitsDir != "/system/vendor/quasar/bio_lingware" || !cfg.SpeakerTraits {
		t.Fatalf("profile %+v", cfg)
	}
	all := func(string) bool { return true }
	if f, st := buildSpeakerTraits(log, cfg, false, all, noTFLite); f != nil || st.State != stationv1.ModelState_MODEL_STATE_DISABLED ||
		st.Name != "speaker-traits" || st.Family != "voice-profile" {
		t.Fatalf("without a voiceprint: %v", st)
	}
	off := cfg
	off.SpeakerTraits = false
	if f, st := buildSpeakerTraits(log, off, true, all, noTFLite); f != nil || st.State != stationv1.ModelState_MODEL_STATE_DISABLED {
		t.Fatalf("off: %v", st)
	}
	if f, st := buildSpeakerTraits(log, cfg, true, noFiles, noTFLite); f != nil || st.State != stationv1.ModelState_MODEL_STATE_ABSENT {
		t.Fatalf("no files: %v", st)
	}
	if f, st := buildSpeakerTraits(log, cfg, true, all, noTFLite); f != nil || st.State != stationv1.ModelState_MODEL_STATE_FAILED {
		t.Fatalf("failed to load: %v", st)
	}
	env, _ := loadConfig(log, mapEnv(map[string]string{"CHESHIRE_SPEAKER_TRAITS": "0", "CHESHIRE_SPEAKER_TRAITS_DIR": "/x"}), noFiles)
	if env.SpeakerTraits || env.SpeakerTraitsDir != "/x" {
		t.Fatalf("env %+v", env)
	}
}

func TestSpeechSpan(t *testing.T) {
	pcm := make([]int16, 16000)
	for i := 3200; i < 9600; i++ {
		pcm[i] = 1000
	}
	if from, to := speechSpan(pcm, 10); from != 3200 || to != 9600 {
		t.Fatalf("speech %d…%d", from, to)
	}
	if from, to := speechSpan(pcm, 600); from != 0 || to != 0 {
		t.Fatalf("no speech under the noise: %d…%d", from, to)
	}
	if from, to := speechSpan(nil, 0); from != 0 || to != 0 {
		t.Fatal("empty")
	}
}

// Voiceprint: on for both the Midi and the Mini, env overrides; Ready statuses.
func TestVoiceprintConfigAndStatus(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	midi, err := loadConfig(log, mapEnv(map[string]string{"CHESHIRE_PLATFORM": "midi"}), noFiles)
	if err != nil || !midi.Voiceprint || midi.VoiceprintTimeout != voiceprintTimeout || midi.VoiceprintDir != defaultVoiceprintDir {
		t.Fatalf("Midi: %+v %v", midi, err)
	}
	mini, _ := loadConfig(log, mapEnv(map[string]string{"CHESHIRE_PLATFORM": "mini"}), noFiles)
	if !mini.Voiceprint {
		t.Fatal("Mini: on by default")
	}
	off, _ := loadConfig(log, mapEnv(map[string]string{"CHESHIRE_PLATFORM": "mini", "CHESHIRE_VOICEPRINT": "0",
		"CHESHIRE_VOICEPRINT_TIMEOUT_MS": "900", "CHESHIRE_VOICEPRINT_DIR": "/tmp/ecapa"}), noFiles)
	if off.Voiceprint || off.VoiceprintTimeout != 900*time.Millisecond || off.VoiceprintDir != "/tmp/ecapa" {
		t.Fatalf("env: %+v", off)
	}
	if v, st := buildVoiceprint(log, off, noFiles, noTFLite); v != nil || st.State != stationv1.ModelState_MODEL_STATE_DISABLED ||
		st.Name != "voiceprint" || st.Family != "voice-profile" {
		t.Fatalf("off: %v", st)
	}
	if v, st := buildVoiceprint(log, midi, noFiles, noTFLite); v != nil || st.State != stationv1.ModelState_MODEL_STATE_ABSENT {
		t.Fatalf("no model: %v", st)
	}
	// on a dev machine tflite is a stub: loading fails, the engine has no voiceprints
	if v, st := buildVoiceprint(log, midi, func(string) bool { return true }, noTFLite); v != nil || st.State != stationv1.ModelState_MODEL_STATE_FAILED {
		t.Fatalf("failed to load: %v", st)
	}
}
