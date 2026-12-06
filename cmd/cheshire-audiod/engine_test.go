// engine_test.go: the engine pipeline on fakes: capture is replaced by a channel of
// periods, the clock is synthetic (32 ms steps), so the tests are deterministic and
// take milliseconds. The logic of the turn itself is in internal/audio/turn.
package main

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/stats"
	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

// --- fakes ---

type fakeCapture struct {
	periods chan []int16
	done    chan struct{}
}

func newFakeCapture() *fakeCapture {
	return &fakeCapture{periods: make(chan []int16, 64), done: make(chan struct{})}
}

// feed is one period: 8 channels × 512 frames. Speech is a ±3000 square wave (the polarity
// flips on every channel sample: the DC block would eat a constant in a channel).
func (f *fakeCapture) feed(speech bool) {
	period := make([]int16, 512*8)
	for i := range period {
		switch {
		case !speech:
			period[i] = 20
		case (i/8)%2 == 0:
			period[i] = 3000
		default:
			period[i] = -3000
		}
	}
	f.periods <- period
}

func (f *fakeCapture) Read(pcm []int16) error {
	select {
	case <-f.done:
		return errCaptureDone
	case p := <-f.periods:
		copy(pcm, p)
		return nil
	}
}

var errCaptureDone = errors.New("capture: end of test")

// fakeVQE: Process remembers the microphone level, Out returns it. once is
// like the real library: a second Out of the same channel within a period is empty.
type fakeVQE struct {
	mu  sync.Mutex
	lvl float32
	aec float32 // level of the AEC channel; 0 means there is no channel
	lb  float32 // level of the reference (loopback lbIdx); 0 means there is no channel
	// lbIdx is the only live loopback (Midi: 1 is ch5, Mini: 0 is ch6)
	lbIdx int
	omni  float32 // level of channel 9 (the noise reducer in call mode); 0 means there is no channel
	once  bool
	read  map[feedChan]int
	// communication mode: what was asked and what to answer
	modes   []yevil.CommMode
	modeErr error
}

func (f *fakeVQE) SetCommunicationMode(m yevil.CommMode) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.modes = append(f.modes, m)
	return f.modeErr
}

func (f *fakeVQE) commModes() []yevil.CommMode {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]yevil.CommMode(nil), f.modes...)
}

func (f *fakeVQE) Process(mics, spk []float32) error {
	f.mu.Lock()
	f.lvl = mics[0]
	f.read = nil
	f.mu.Unlock()
	return nil
}

var errNoChannel = errors.New("no such channel")

func (f *fakeVQE) Out(t yevil.OutputChannelType, index int) ([]float32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	lvl := f.lvl
	switch t {
	case yevil.OutputProcessedMic:
		if index != 0 && index != 3 {
			return nil, errNoChannel
		}
	case yevil.OutputMixed:
		if index != 0 {
			return nil, errNoChannel
		}
	case yevil.OutputAECSpeech:
		if f.aec == 0 {
			return nil, errNoChannel
		}
		lvl = f.aec
	case yevil.OutputLoopback:
		if f.lb == 0 || index != f.lbIdx {
			return nil, errNoChannel
		}
		lvl = f.lb
	case yevil.OutputOmniGain:
		if f.omni == 0 || index != 0 {
			return nil, errNoChannel
		}
		lvl = f.omni
	default:
		return nil, errNoChannel
	}
	if f.read == nil {
		f.read = map[feedChan]int{}
	}
	k := feedChan{t, index}
	f.read[k]++
	if f.once && f.read[k] > 1 {
		return nil, nil
	}
	out := make([]float32, 512)
	for i := range out {
		out[i] = lvl
	}
	return out, nil
}

// fakeSpotter is a queue of events. The engine reads from its thread, the test writes from its own.
type fakeSpotter struct {
	mu     sync.Mutex
	events []yevil.Event
	fed    int
	phrase int // PhraseID: -1 = "the library cannot"
	last   []int16
	err    error
}

func (f *fakeSpotter) PhraseID() (int, error) { return f.phrase, nil }

func (f *fakeSpotter) Submit(pcm []int16) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fed++
	f.last = append(f.last[:0], pcm...)
	return true, f.err
}

func (f *fakeSpotter) Next() (yevil.Event, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.events) == 0 {
		return 0, false, nil
	}
	ev := f.events[0]
	f.events = f.events[1:]
	return ev, true, nil
}

func (f *fakeSpotter) push(ev ...yevil.Event) {
	f.mu.Lock()
	f.events = append(f.events, ev...)
	f.mu.Unlock()
}

func (f *fakeSpotter) lastFed() []int16 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int16(nil), f.last...)
}

func (f *fakeSpotter) fedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fed
}

// fakeEncoder: a packet is a counter, to see the order.
type fakeEncoder struct{ n atomic.Int32 }

func (f *fakeEncoder) Encode(pcm []int16) ([]byte, error) {
	n := f.n.Add(1)
	return []byte{byte(n), byte(n >> 8), 0xAA}, nil
}

// fakePlaying: on means speech (TTS) is playing.
type fakePlaying struct{ on bool }

func (f *fakePlaying) Sounding() (bool, bool) { return f.on, f.on }
func (f *fakePlaying) SetListening(bool)      {}

// fakeMediaPlaying: only MEDIA plays: wake must be audible.
type fakeMediaPlaying struct{}

func (fakeMediaPlaying) Sounding() (bool, bool) { return true, false }
func (fakeMediaPlaying) SetListening(bool)      {}

// fakeStopper counts stops; playing is what to answer to "was there anything to interrupt".
type fakeStopper struct {
	all, speech atomic.Int32
	playing     bool
}

func (f *fakeStopper) StopSpeechAndMedia() bool { f.all.Add(1); return f.playing }
func (f *fakeStopper) StopSpeech() bool         { f.speech.Add(1); return f.playing }

// --- helpers ---

// testEngine returns an engine on fakes with the Midi's stock geometry (512 frames × 8 channels).
func testEngine(o engineOptions) *engine {
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.Capture == nil {
		o.Capture = newFakeCapture()
	}
	if o.VQE == nil {
		o.VQE = &fakeVQE{}
	}
	if o.Spotter == nil {
		o.Spotter = &fakeSpotter{}
	}
	if o.Encoder == nil {
		o.Encoder = &fakeEncoder{}
	}
	if o.Playing == nil {
		o.Playing = &fakePlaying{}
	}
	if o.Chunk == 0 {
		o.Chunk, o.MicsN, o.SpkN, o.CapChans = 512, 4, 4, 8
	}
	return newEngine(o)
}

// syntheticClock advances 32 ms per call.
func syntheticClock(e *engine) {
	var mu sync.Mutex
	clock := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	e.now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		clock = clock.Add(32 * time.Millisecond)
		return clock
	}
}

// start runs the audio thread; it stops on cleanup.
func start(t *testing.T, e *engine) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); e.run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if c, ok := e.cap.(*fakeCapture); ok {
			select {
			case <-c.done:
			default:
				close(c.done)
			}
		}
		<-done
	})
}

// drain collects everything the engine sent.
func drain(ch chan *devicev1.FromAudio) []*devicev1.FromAudio {
	var out []*devicev1.FromAudio
	for {
		select {
		case m := <-ch:
			out = append(out, m)
		default:
			return out
		}
	}
}

// waitFor polls the queue until cond finds the wanted message.
func waitFor(t *testing.T, ch chan *devicev1.FromAudio, cond func(*devicev1.FromAudio) bool) []*devicev1.FromAudio {
	t.Helper()
	var all []*devicev1.FromAudio
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		got := drain(ch)
		all = append(all, got...)
		for _, m := range got {
			if cond(m) {
				return all
			}
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("timed out waiting for the message")
	return nil
}

func isSpeechEnded(m *devicev1.FromAudio) bool { return m.GetSpeechEnded() != nil }

// --- tests ---

func TestTurnLifecycle(t *testing.T) {
	cap := newFakeCapture()
	sp := &fakeSpotter{}
	st := stats.New(time.Now())
	e := testEngine(engineOptions{Capture: cap, Spotter: sp, Stats: st})
	syntheticClock(e)
	e.cfg.EndSilenceMs = 700
	start(t, e)

	for i := 0; i < 10; i++ { // the preroll accumulates
		cap.feed(false)
	}
	sp.push(yevil.EventConfirmationNPU)
	for i := 0; i < 4; i++ {
		cap.feed(false)
	}
	for i := 0; i < 10; i++ {
		cap.feed(true)
	}
	for i := 0; i < 30; i++ {
		cap.feed(false)
	}
	msgs := waitFor(t, e.out, isSpeechEnded)
	var (
		wake   *stationv1.WakeDetected
		frames []*stationv1.AudioFrame
		end    *stationv1.SpeechEnded
	)
	for _, m := range msgs {
		switch {
		case m.GetWake() != nil:
			wake = m.GetWake()
		case m.GetFrame() != nil:
			frames = append(frames, m.GetFrame())
		case m.GetSpeechEnded() != nil:
			end = m.GetSpeechEnded()
		}
	}
	if wake == nil || wake.TurnId != 1 || wake.StreamId != 1 || wake.WakeWord != "alisa" {
		t.Fatalf("wake: %v", wake)
	}
	if end.Reason != stationv1.EndReason_END_REASON_SILENCE || end.Detector != "rms_vad" {
		t.Fatalf("end %v", end)
	}
	if len(frames) < 15 || frames[0].Seq != 0 || !frames[len(frames)-1].Last {
		t.Fatalf("%d frames, first seq %d", len(frames), frames[0].Seq)
	}
	if end.Frames != uint32(len(frames)-1) || end.Duration.AsDuration() <= 0 {
		t.Fatalf("frames=%d (%d sent), duration=%v", end.Frames, len(frames)-1, end.Duration.AsDuration())
	}
	snap := st.Snapshot()
	if snap.Wakes["alisa"] != 1 || snap.TurnEnds["rms_vad"] != 1 || snap.SpotterSubmitted == 0 {
		t.Fatalf("telemetry %v", snap)
	}
}

func TestTTSBlocker(t *testing.T) {
	cap := newFakeCapture()
	sp := &fakeSpotter{}
	e := testEngine(engineOptions{Capture: cap, Spotter: sp, Playing: &fakePlaying{on: true}})
	start(t, e)
	for i := 0; i < 5; i++ {
		cap.feed(false)
	}
	time.Sleep(50 * time.Millisecond)
	if n := sp.fedCount(); n != 0 {
		t.Fatalf("the spotter was fed %d times under the tts blocker", n)
	}
}

// 2026-10-27: "the command was not heard" under music: wake is muted only by speech.
func TestWakeHearsDuringMedia(t *testing.T) {
	cap := newFakeCapture()
	sp := &fakeSpotter{}
	e := testEngine(engineOptions{Capture: cap, Spotter: sp, Playing: fakeMediaPlaying{}})
	start(t, e)
	for i := 0; i < 5; i++ {
		cap.feed(false)
	}
	deadline := time.Now().Add(2 * time.Second)
	for sp.fedCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if sp.fedCount() == 0 {
		t.Fatal("during music the wake spotter was not fed: the speaker is deaf")
	}
}

func TestStopWordInterruptsAnswer(t *testing.T) {
	cap := newFakeCapture()
	sp, stp := &fakeSpotter{}, &fakeSpotter{phrase: -1}
	stopper := &fakeStopper{playing: true}
	st := stats.New(time.Now())
	e := testEngine(engineOptions{Capture: cap, Spotter: sp, Playing: &fakePlaying{on: true},
		Stopper: stopper, Models: engineModels{stopword: stp}, Stats: st})
	stp.push(yevil.EventConfirmationFirstStage)
	start(t, e)
	for i := 0; i < 5; i++ {
		cap.feed(false)
	}
	deadline := time.Now().Add(2 * time.Second)
	for stopper.all.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if stopper.all.Load() == 0 {
		t.Fatal("the stop word did not interrupt the answer")
	}
	if n := sp.fedCount(); n != 0 {
		t.Fatalf("the activation spotter was fed %d times under the blocker", n)
	}
	if s := st.Snapshot(); s.Interruptions != 1 || s.VoiceCommands["stop"] != 1 || s.StopwordSubmitted == 0 {
		t.Fatalf("telemetry %v", s)
	}
}

// stopFeedDuringTTS returns what the command model got over several periods of our own speech.
func stopFeedDuringTTS(t *testing.T, vqe *fakeVQE) []int16 {
	t.Helper()
	cap := newFakeCapture()
	stp := &fakeSpotter{}
	e := testEngine(engineOptions{Capture: cap, VQE: vqe, Playing: &fakePlaying{on: true},
		Stopper: &fakeStopper{}, Models: engineModels{stopword: stp}})
	start(t, e)
	for i := 0; i < 6; i++ {
		cap.feed(false)
	}
	deadline := time.Now().Add(2 * time.Second)
	for stp.fedCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	return stp.lastFed()
}

// The live case of 2026-11-06: the command model listened to outputs where our own voice was louder than
// the person. Now it is one AEC channel with gain, like STT.
func TestStopWordHearsEchoFreeChannel(t *testing.T) {
	pcm := stopFeedDuringTTS(t, &fakeVQE{aec: 100.0 / 32767})
	if len(pcm) != 512 {
		t.Fatalf("%d samples, want 512: one channel, not three", len(pcm))
	}
	if pcm[0] < 495 || pcm[0] > 505 {
		t.Fatalf("level %d, want the AEC channel ×5 = 500", pcm[0])
	}
}

func TestStopWordWithoutAECChannel(t *testing.T) {
	if pcm := stopFeedDuringTTS(t, &fakeVQE{}); len(pcm) != 512 {
		t.Fatalf("%d samples, want 512", len(pcm))
	}
}

// Regression B4: aec0 in the spotter feed was read a second time per period: empty, and the spotter went deaf
// silently. The library returns a channel once, and so does the fake.
func TestSpotterFeedWithAECReadsEachChannelOnce(t *testing.T) {
	cap := newFakeCapture()
	sp := &fakeSpotter{}
	vqe := &fakeVQE{aec: 0.01, once: true}
	st := stats.New(time.Now())
	e := testEngine(engineOptions{Capture: cap, VQE: vqe, Spotter: sp, Stats: st,
		SpotterFeed: []feedChan{{yevil.OutputProcessedMic, 0}, {yevil.OutputAECSpeech, 0}}})
	start(t, e)
	for i := 0; i < 6; i++ {
		cap.feed(false)
	}
	deadline := time.Now().Add(2 * time.Second)
	for sp.fedCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	got := sp.lastFed()
	if len(got) != 1024 || got[1] != 327 {
		t.Fatalf("feed of %d samples, aec=%v: the AEC channel must reach the spotter", len(got), got[1:2])
	}
	if f := st.Snapshot().Faults["spotter feed"]; f != 0 {
		t.Fatalf("%d feed failures", f)
	}
}

// An empty feed channel is a failure, not silent deafness.
func TestEmptySpotterFeedIsAFault(t *testing.T) {
	st := stats.New(time.Now())
	vqe := &fakeVQE{once: true}
	e := testEngine(engineOptions{VQE: vqe, Stats: st})
	b := e.newTickBuffers()
	_ = vqe.Process(make([]float32, 4), nil)
	b.out.reset(vqe)
	_, _ = vqe.Out(yevil.OutputMixed, 0) // someone read the channel past the cache
	e.feedWakeSpotter(b)
	if st.Snapshot().Faults["spotter feed"] != 1 {
		t.Fatalf("failures %v", st.Snapshot().Faults)
	}
	if f := drain(e.out); len(f) != 1 || f[0].GetFault().GetComponent() != "spotter feed" {
		t.Fatalf("messages %v", f)
	}
}

// brokenCapture is microphones that cannot be read at all.
type brokenCapture struct{ reads atomic.Int64 }

func (c *brokenCapture) Read([]int16) error {
	c.reads.Add(1)
	return errors.New("snd_pcm_readi: no device")
}

// Capture failed for good: one failure to the hub, not a flood; the loop does not spin the core; a long series
// ends with a process restart.
func TestBrokenCaptureDoesNotSpin(t *testing.T) {
	capt := &brokenCapture{}
	e := testEngine(engineOptions{Capture: capt, Chunk: 3072, MicsN: 4, SpkN: 4, CapChans: 8})
	e.captureRetry = time.Millisecond
	exited := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.exitFn = func() {
		close(exited)
		cancel()
	}
	// commands are executed even with dead capture
	e.StartListening(stationv1.ListenReason_LISTEN_REASON_BUTTON, listenIDBase, listenIDBase, 0)
	done := make(chan struct{})
	go func() { defer close(done); e.run(ctx) }()
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		t.Fatal("a long series of failures did not lead to a restart")
	}
	<-done
	if got := capt.reads.Load(); got != captureMaxFails {
		t.Fatalf("%d reads, want %d", got, captureMaxFails)
	}
	var faults, fatal, listening int
	for _, m := range drain(e.out) {
		if f := m.GetFault(); f != nil {
			faults++
			if f.Fatal {
				fatal++
			}
		}
		if m.GetListening() != nil {
			listening++
		}
	}
	if faults != 2 || fatal != 1 || listening != 1 {
		t.Fatalf("%d failures (%d fatal), listening %d", faults, fatal, listening)
	}
}

// The diagnostics window: AudioStats with capture, levels and output, ~10 s at any tick.
func TestDiagnosticsWindowEmitsStats(t *testing.T) {
	if e := testEngine(engineOptions{Period: 16 * time.Millisecond}); e.diagEvery != 625 {
		t.Fatalf("Mini: a window of %d ticks", e.diagEvery)
	}
	st := stats.New(time.Unix(1000, 0))
	e := testEngine(engineOptions{Stats: st, VQE: &diagnosticVQE{health: []float32{1, 0.9}}})
	e.healLim = nil
	e.diagEvery = 3
	b := e.newTickBuffers()
	e.healLimiter().Path = t.TempDir() + "/heals"
	for range 6 {
		b.chunks++
		e.tick(b)
	}
	var snaps []*stationv1.AudioStats
	for _, m := range drain(e.out) {
		if s := m.GetStats(); s != nil {
			snaps = append(snaps, s)
		}
	}
	if len(snaps) != 2 {
		t.Fatalf("%d snapshots, want 2", len(snaps))
	}
	s := snaps[1]
	if s.StartedAt.AsTime().Unix() != 1000 || s.ChunksPerSec <= 0 || s.TickAvgMs < 0 ||
		len(s.MicHealth) != 2 || s.NoiseFloor <= 0 || s.SpotterSubmitted == 0 {
		t.Fatalf("snapshot %v", s)
	}
}
