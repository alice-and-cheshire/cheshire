package turn

import (
	"errors"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

// fakeEncoder: packet = a counter, to see the order.
type fakeEncoder struct {
	n   int
	err error
}

func (f *fakeEncoder) Encode(pcm []int16) ([]byte, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.n++
	return []byte{byte(f.n), byte(f.n >> 8), 0xAA}, nil
}

// frameLog is the test's Sink.
type frameLog struct{ frames []*stationv1.AudioFrame }

func (l *frameLog) sink(f *stationv1.AudioFrame) { l.frames = append(l.frames, f) }

// constPeriod is a VQE period (512 samples) with this RMS in int16 units.
func constPeriod(rms float32) []float32 {
	p := make([]float32, 512)
	for i := range p {
		p[i] = rms / 32767
	}
	return p
}

// harness holds a turn and its time.
type harness struct {
	t     *Turn
	log   *frameLog
	floor float64
	at    time.Time
	enc   *fakeEncoder
}

// run plays this much time with this RMS (32 ms periods) until the turn closes.
func (h *harness) run(rms float32, d time.Duration) Verdict {
	p := constPeriod(rms)
	for end := h.at.Add(d); h.at.Before(end); {
		h.at = h.at.Add(32 * time.Millisecond)
		var v Verdict
		var err error
		h.floor, v, err = h.t.Period(p, h.floor, h.at, h.enc)
		if err != nil {
			panic(err)
		}
		if v.End {
			h.t.End(v.Reason, v.Detector, h.at)
			return v
		}
	}
	return Verdict{}
}

// wakeTurn is a turn after the wake word, as live: room silence and «Алиса» in the preroll.
func wakeTurn(t *testing.T) *harness {
	t.Helper()
	pre := Preroll{Max: 75}
	for i := range 75 {
		rms := uint32(6)
		if i >= 40 {
			rms = 350
		}
		pre.Push([]byte{1, 2, 3}, rms)
	}
	h := &harness{log: &frameLog{}, floor: 6, at: time.Date(2026, 10, 26, 17, 0, 0, 0, time.UTC), enc: &fakeEncoder{}}
	h.t = New(Params{ID: 1, StreamID: 1, Now: h.at, Config: DefaultConfig(), Floor: h.floor,
		Preroll: pre.Drain(), Sink: h.log.sink})
	if !h.t.HadSpeech() {
		t.Fatal("the wake word in the preroll did not arm the turn")
	}
	return h
}

// Live case: «Алиса» and a pause before the command. The turn closed 1.5 s after the word.
func TestPauseAfterWakeKeepsListening(t *testing.T) {
	h := wakeTurn(t)
	h.run(6, 2300*time.Millisecond)
	if h.t.Closed() {
		t.Fatal("closed during the pause after the word")
	}
	h.run(400, 640*time.Millisecond)
	h.run(6, 1400*time.Millisecond)
	if h.t.Closed() {
		t.Fatal("end silence shorter than it should be")
	}
	v := h.run(6, 200*time.Millisecond)
	if !h.t.Closed() || v.Reason != stationv1.EndReason_END_REASON_SILENCE || v.Detector != DetectorRMSVAD {
		t.Fatalf("closed=%v verdict=%+v, want SILENCE/rms_vad", h.t.Closed(), v)
	}
	if !h.t.CommandHeard() {
		t.Fatal("command after the pause heard")
	}
}

// Only «Алиса» was said: the turn closes after the pause and goes to the model instead of going dark.
func TestWakeWithoutCommandClosesAfterPause(t *testing.T) {
	h := wakeTurn(t)
	h.run(6, 2400*time.Millisecond)
	if h.t.Closed() {
		t.Fatal("closed before the pause after the word")
	}
	if v := h.run(6, 200*time.Millisecond); v.Reason != stationv1.EndReason_END_REASON_SILENCE {
		t.Fatalf("verdict %+v", v)
	}
	if h.t.CommandHeard() {
		t.Fatal("there was no command")
	}
}

// The end of the word itself, playing out after the confirmation, does not start a command.
func TestWakeTailDoesNotStartCommand(t *testing.T) {
	h := wakeTurn(t)
	h.run(300, 200*time.Millisecond)
	h.run(6, 2200*time.Millisecond)
	if h.t.Closed() {
		t.Fatal("the word's tail shortened the pause")
	}
}

// A command without a pause: the answer does not wait for the pause after the word, the end silence closes it.
func TestCommandRightAfterWakeClosesByEndSilence(t *testing.T) {
	h := wakeTurn(t)
	h.run(400, 500*time.Millisecond)
	h.run(6, 1600*time.Millisecond)
	if !h.t.Closed() {
		t.Fatal("a short command waits for the pause after the word")
	}
}

// A long phrase quieter than the wake word is heard in full.
func TestQuietPhraseAfterWakeIsHeard(t *testing.T) {
	h := wakeTurn(t)
	for range 12 { // 3 s of syllables
		h.run(90, 192*time.Millisecond)
		h.run(15, 64*time.Millisecond)
	}
	if h.t.Closed() {
		t.Fatal("closed mid-phrase")
	}
	h.run(6, 1400*time.Millisecond)
	if h.t.Closed() {
		t.Fatal("end silence after the phrase shorter than it should be")
	}
}

// Regression 2026-10-26: a single peak above the threshold armed hadSpeech, and 400 ms of silence
// closed the turn mid-phrase.
func TestVadBlipDoesNotEndTurn(t *testing.T) {
	at := time.Date(2026, 10, 26, 17, 11, 29, 0, time.UTC)
	h := &harness{log: &frameLog{}, floor: 200, at: at, enc: &fakeEncoder{}}
	h.t = New(Params{ID: 1, StreamID: 1, Now: at, Config: DefaultConfig(), Floor: 200, Sink: h.log.sink})
	h.run(3000, 32*time.Millisecond)
	h.run(20, 700*time.Millisecond)
	if h.t.Closed() || h.t.HadSpeech() {
		t.Fatalf("a blip must not close the turn: closed=%v hadSpeech=%v", h.t.Closed(), h.t.HadSpeech())
	}
	h.run(3000, 160*time.Millisecond)
	if !h.t.HadSpeech() {
		t.Fatal("continuous speech did not arm")
	}
	h.run(20, 700*time.Millisecond)
	if h.t.Closed() {
		t.Fatal("a 700 ms pause must not break the phrase")
	}
	if v := h.run(20, time.Second); !h.t.Closed() || v.Reason != stationv1.EndReason_END_REASON_SILENCE {
		t.Fatal("the turn did not close after 1500 ms of silence")
	}
}

// The whole phrase in the preroll: closes with SILENCE (the ring "thinks"), not NO_SPEECH.
func TestPrerollSpeechArmsTurn(t *testing.T) {
	pre := NewPreroll(DefaultPrerollMs)
	for i := 0; i < 40; i++ {
		pre.Push([]byte{1, 2, 3}, 3000)
	}
	at := time.Unix(0, 0)
	h := &harness{log: &frameLog{}, floor: 200, at: at, enc: &fakeEncoder{}}
	h.t = New(Params{ID: 1, StreamID: 1, Now: at, Config: DefaultConfig(), Floor: 200, Preroll: pre.Drain(), Sink: h.log.sink})
	if !h.t.HadSpeech() {
		t.Fatal("speech in the preroll did not arm the turn")
	}
	if v := h.run(0, 3*time.Second); v.Reason != stationv1.EndReason_END_REASON_SILENCE {
		t.Fatalf("verdict %+v, want SILENCE", v)
	}
}

// The follow-up window is not closed by the tail of our own answer.
func TestFollowupWindowIgnoresOwnTail(t *testing.T) {
	pre := Preroll{Max: 75}
	for range 40 {
		pre.Push([]byte{1, 2, 3}, 59)
	}
	const windowMs = 8000
	at := time.Unix(100, 0)
	h := &harness{log: &frameLog{}, floor: 9, at: at, enc: &fakeEncoder{}}
	h.t = New(Params{ID: 1 << 30, StreamID: 1 << 30, Now: at, Config: DefaultConfig(), Floor: 9,
		Preroll: ListenPreroll(pre.Drain()), Listen: true, WindowMs: windowMs, Sink: h.log.sink})
	if h.t.HadSpeech() {
		t.Fatal("the answer's tail in the preroll armed the VAD")
	}
	if h.t.Frames() != ListenPrerollFrames {
		t.Fatalf("%d preroll frames, want %d", h.t.Frames(), ListenPrerollFrames)
	}
	// The tail is still playing out of ALSA, loudly: it is recorded but does not count as speech.
	h.run(3000, h.t.VADFrom().Sub(at)-32*time.Millisecond)
	if h.t.HadSpeech() || h.t.aboveMs != 0 {
		t.Fatalf("the tail counted as speech: speech=%v above=%d", h.t.HadSpeech(), h.t.aboveMs)
	}
	for _, f := range h.log.frames {
		if f.VadRms != 0 {
			t.Fatalf("the hub's detector will see the tail: rms=%d", f.VadRms)
		}
	}
	h.run(5, at.Add(windowMs*time.Millisecond).Sub(h.at)-100*time.Millisecond)
	if h.t.Closed() {
		t.Fatal("the window closed too early")
	}
	if v := h.run(5, 300*time.Millisecond); v.Reason != stationv1.EndReason_END_REASON_NO_SPEECH || v.Detector != DetectorNoSpeech {
		t.Fatalf("verdict %+v, want NO_SPEECH", v)
	}
}

// The person answers in the window: both detectors see the speech, the end of the phrase closes the turn.
func TestFollowupWindowHearsAnswer(t *testing.T) {
	at := time.Unix(100, 0)
	h := &harness{log: &frameLog{}, floor: 9, at: at, enc: &fakeEncoder{}}
	h.t = New(Params{ID: 1 << 30, StreamID: 1 << 30, Now: at, Config: DefaultConfig(), Floor: 9,
		Listen: true, WindowMs: 8000, Sink: h.log.sink})
	h.at = h.t.VADFrom()
	h.run(400, 640*time.Millisecond)
	if !h.t.HadSpeech() || !h.t.CommandHeard() {
		t.Fatal("the person's answer not heard")
	}
	loud := false
	for _, f := range h.log.frames {
		loud = loud || f.VadRms >= 300
	}
	if !loud {
		t.Fatal("the phrase's frames went out without RMS: the hub's detector will not see it")
	}
	if v := h.run(5, 2*time.Second); v.Reason != stationv1.EndReason_END_REASON_SILENCE {
		t.Fatalf("verdict %+v", v)
	}
}

func TestMaxLength(t *testing.T) {
	at := time.Unix(0, 0)
	cfg := DefaultConfig()
	cfg.MaxMs = 1000
	h := &harness{log: &frameLog{}, floor: 9, at: at, enc: &fakeEncoder{}}
	h.t = New(Params{ID: 2, StreamID: 2, Now: at, Config: cfg, Floor: 9, Sink: h.log.sink})
	if v := h.run(3000, 2*time.Second); v.Reason != stationv1.EndReason_END_REASON_MAX_LENGTH || v.Detector != DetectorMaxLength {
		t.Fatalf("verdict %+v", v)
	}
}

// End: the Last marker, the result with the duration and PCM; a second End is empty.
func TestEndOnceWithResult(t *testing.T) {
	at := time.Unix(0, 0)
	log := &frameLog{}
	tr := New(Params{ID: 7, StreamID: 8, Now: at, Config: DefaultConfig(), KeepPCM: true, Sink: log.sink})
	if _, _, err := tr.Period(constPeriod(100)[:320], 0, at.Add(20*time.Millisecond), &fakeEncoder{}); err != nil {
		t.Fatal(err)
	}
	r, ok := tr.End(stationv1.EndReason_END_REASON_HUB_SILENCE, DetectorHub, at.Add(2*time.Second))
	if !ok || r.TurnID != 7 || r.StreamID != 8 || r.Frames != 1 || len(r.PCM) != 320 || r.Duration != 2*time.Second {
		t.Fatalf("result %+v", r)
	}
	last := log.frames[len(log.frames)-1]
	if !last.Last || last.StreamId != 8 || last.Seq != 1 {
		t.Fatalf("marker %+v", last)
	}
	if _, ok := tr.End(stationv1.EndReason_END_REASON_SILENCE, DetectorRMSVAD, at); ok {
		t.Fatal("second End")
	}
	if _, v, _ := tr.Period(constPeriod(100), 0, at, &fakeEncoder{}); v.End || len(log.frames) != 2 {
		t.Fatal("a closed turn does not take periods")
	}
	if tr.EndReason() != stationv1.EndReason_END_REASON_HUB_SILENCE {
		t.Fatal("EndReason")
	}
}

func TestCancelledTurnDropsPCMAndSupersede(t *testing.T) {
	tr := New(Params{Now: time.Unix(0, 0), Config: DefaultConfig(), KeepPCM: true})
	_, _, _ = tr.Period(constPeriod(100), 0, time.Unix(0, 0), &fakeEncoder{})
	if r, _ := tr.End(stationv1.EndReason_END_REASON_CANCELLED, DetectorCancelled, time.Unix(1, 0)); r.PCM != nil {
		t.Fatal("a cancelled turn needs no ASR")
	}
	tr2 := New(Params{Now: time.Unix(0, 0), Config: DefaultConfig()})
	tr2.Supersede()
	if _, ok := tr2.End(stationv1.EndReason_END_REASON_SILENCE, DetectorRMSVAD, time.Unix(0, 0)); ok {
		t.Fatal("a superseded turn does not close a second time")
	}
}

func TestEncodeErrorKeepsTurn(t *testing.T) {
	tr := New(Params{Now: time.Unix(0, 0), Config: DefaultConfig()})
	_, v, err := tr.Period(constPeriod(100), 0, time.Unix(0, 0), &fakeEncoder{err: errors.New("opus")})
	if err == nil || v.End {
		t.Fatalf("err=%v v=%+v", err, v)
	}
}

func TestCutterAndPreroll(t *testing.T) {
	var c Cutter
	enc := &fakeEncoder{}
	frames, err := c.Push(make([]float32, 700), nil, enc)
	if err != nil || len(frames) != 2 || len(c.pcm) != 60 {
		t.Fatalf("frames=%d rest=%d err=%v", len(frames), len(c.pcm), err)
	}
	p := NewPreroll(50)
	if p.Max != 2 {
		t.Fatalf("Max=%d", p.Max)
	}
	for i := range 5 {
		p.Push([]byte{byte(i)}, uint32(i))
	}
	got := p.Drain()
	if len(got) != 2 || got[0].Data[0] != 3 || p.Len() != 0 {
		t.Fatalf("FIFO: %v", got)
	}
	if NewPreroll(0).Max != 1 {
		t.Fatal("at least one frame")
	}
	pk := make([]Packet, 20)
	for i := range pk {
		pk[i].RMS = 100
	}
	lp := ListenPreroll(pk)
	if len(lp) != ListenPrerollFrames || lp[0].RMS != 0 {
		t.Fatalf("ListenPreroll: %d %d", len(lp), lp[0].RMS)
	}
}

func TestDetectorFor(t *testing.T) {
	for r, want := range map[stationv1.EndReason]Detector{
		stationv1.EndReason_END_REASON_HUB_SILENCE: DetectorHub,
		stationv1.EndReason_END_REASON_CANCELLED:   DetectorCancelled,
		stationv1.EndReason_END_REASON_UNSPECIFIED: DetectorCancelled,
		stationv1.EndReason_END_REASON_MAX_LENGTH:  DetectorMaxLength,
		stationv1.EndReason_END_REASON_NO_SPEECH:   DetectorNoSpeech,
		stationv1.EndReason_END_REASON_SILENCE:     DetectorRMSVAD,
	} {
		if DetectorFor(r) != want {
			t.Errorf("%v → %v", r, DetectorFor(r))
		}
	}
}

// pcmEncoder remembers what it encoded: shows the signal that went upstream.
type pcmEncoder struct{ peaks []int16 }

func (p *pcmEncoder) Encode(pcm []int16) ([]byte, error) {
	var peak int16
	for _, v := range pcm {
		peak = max(peak, v)
	}
	p.peaks = append(p.peaks, peak)
	return []byte{1}, nil
}

// uplink goes upstream, while the VAD, frame RMS and PCM for the models come from speech.
func TestPeriodUplinkEncodesUplinkOnly(t *testing.T) {
	at := time.Date(2026, 11, 29, 20, 0, 0, 0, time.UTC)
	log := &frameLog{}
	tr := New(Params{ID: 1, StreamID: 1, Now: at, Config: DefaultConfig(), Floor: 9, KeepPCM: true, Sink: log.sink})
	enc := &pcmEncoder{}
	speech, uplink := constPeriod(1000), constPeriod(5000)
	for i := range 20 {
		if _, _, err := tr.PeriodUplink(speech, uplink, 9, at.Add(time.Duration(i+1)*32*time.Millisecond), enc); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range enc.peaks {
		if p < 4990 || p > 5010 {
			t.Fatalf("encoded something other than uplink: peak %d", p)
		}
	}
	r, _ := tr.End(stationv1.EndReason_END_REASON_MAX_LENGTH, DetectorMaxLength, at.Add(time.Second))
	if len(r.PCM) == 0 || r.PCM[0] < 990 || r.PCM[0] > 1010 {
		t.Fatalf("PCM for the models not from speech: %v", r.PCM[:1])
	}
	for _, f := range log.frames {
		if f.VadRms > 0 && (f.VadRms < 990 || f.VadRms > 1010) {
			t.Fatalf("frame RMS %d is not from speech", f.VadRms)
		}
	}
	// without uplink: like Period
	enc2 := &pcmEncoder{}
	tr2 := New(Params{ID: 2, StreamID: 2, Now: at, Config: DefaultConfig(), Floor: 9, Sink: (&frameLog{}).sink})
	if _, _, err := tr2.PeriodUplink(speech, nil, 9, at.Add(32*time.Millisecond), enc2); err != nil || len(enc2.peaks) == 0 || enc2.peaks[0] > 1010 {
		t.Fatalf("nil uplink: %v %v", enc2.peaks, err)
	}
}

// The wake word from the preroll starts the turn's PCM; without KeepPCM nothing is accumulated.
func TestPrerollPCMStartsTurnPCM(t *testing.T) {
	now := time.Unix(10, 0)
	wake := []int16{100, 200, 300}
	tr := New(Params{ID: 1, StreamID: 1, Now: now, Config: DefaultConfig(), KeepPCM: true, PrerollPCM: wake})
	r, ok := tr.End(stationv1.EndReason_END_REASON_SILENCE, DetectorRMSVAD, now)
	if !ok || len(r.PCM) != 3 || r.PCM[0] != 100 || r.PCM[2] != 300 {
		t.Fatalf("turn PCM = %v, want %v", r.PCM, wake)
	}
	tr = New(Params{ID: 2, StreamID: 2, Now: now, Config: DefaultConfig(), PrerollPCM: wake})
	if r, _ := tr.End(stationv1.EndReason_END_REASON_SILENCE, DetectorRMSVAD, now); len(r.PCM) != 0 {
		t.Fatal("without KeepPCM no PCM is accumulated")
	}
}
