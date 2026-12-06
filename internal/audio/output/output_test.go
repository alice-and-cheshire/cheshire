package output

import (
	"errors"
	"math"
	"path/filepath"
	"sync"
	"testing"
	"time"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/mixer"
)

// stubWriter is the ALSA write end in the test (int16 frames).
type stubWriter struct {
	mu        sync.Mutex
	samples   int
	closed    int
	underruns uint64
	err       error
}

func (w *stubWriter) Write(b []int16) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.samples += len(b)
	return w.err
}
func (w *stubWriter) Close() error      { w.closed++; return nil }
func (w *stubWriter) Underruns() uint64 { return w.underruns }

// stubOpener opens output without hardware.
type stubOpener struct {
	w   *stubWriter
	err error
}

func (o *stubOpener) Open() (Writer, error) {
	if o.err != nil {
		return nil, o.err
	}
	if o.w == nil {
		o.w = &stubWriter{}
	}
	return o.w, nil
}

// recorder holds everything the Player sent upstream.
type recorder struct {
	mu   sync.Mutex
	msgs []*devicev1.FromAudio
}

func (r *recorder) emit(m *devicev1.FromAudio) {
	r.mu.Lock()
	r.msgs = append(r.msgs, m)
	r.mu.Unlock()
}

func (r *recorder) finished() []*stationv1.PlaybackFinished {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*stationv1.PlaybackFinished
	for _, m := range r.msgs {
		if f := m.GetPlaybackFinished(); f != nil {
			out = append(out, f)
		}
	}
	return out
}

func newTestPlayer(t *testing.T, o Options) (*Player, *recorder) {
	t.Helper()
	if o.Opener == nil {
		o.Opener = &stubOpener{}
	}
	p := New(o)
	r := &recorder{}
	p.SetEmitter(r.emit)
	return p, r
}

func playing(p *Player, id uint32) bool {
	for _, s := range p.mix.Playing() {
		if s.ID == id {
			return true
		}
	}
	return false
}

// holdOpen: the output is not closed when idle (Mini: closing the output =
// reset-all AFE → a flip of the PDM capture).
func TestHoldOpenKeepsDevice(t *testing.T) {
	p, _ := newTestPlayer(t, Options{HoldOpen: true})
	if !p.ensureOpen() {
		t.Fatal("output did not open")
	}
	p.idleSince = time.Now().Add(-10 * time.Second)
	p.maybeClose()
	if p.w == nil {
		t.Fatal("holdOpen: output closed when idle, the PDM flip will come back")
	}
}

// Without hold-open (Midi) idling closes the output after a second.
func TestIdleCloseDefault(t *testing.T) {
	clock := time.Unix(1000, 0)
	p, _ := newTestPlayer(t, Options{Now: func() time.Time { return clock }})
	if !p.ensureOpen() {
		t.Fatal("output did not open")
	}
	p.maybeClose() // idling started
	if p.w == nil {
		t.Fatal("closed at once, without the delay")
	}
	clock = clock.Add(2 * time.Second)
	p.maybeClose()
	if p.w != nil {
		t.Fatal("without holdOpen idling must close the output (stock behaviour)")
	}
}

func TestOpenErrorCounted(t *testing.T) {
	p, _ := newTestPlayer(t, Options{Opener: &stubOpener{err: errors.New("EBUSY")}})
	if p.ensureOpen() || p.Stats().Errors != 1 {
		t.Fatalf("open error: %+v", p.Stats())
	}
}

func TestDecodeS16LEOdd(t *testing.T) {
	if _, err := DecodeS16LE([]byte{1}); !errors.Is(err, ErrOddLength) {
		t.Fatal("odd frame")
	}
	if _, err := (frameFormat{}).decode([]byte{1, 2, 3}, false); !errors.Is(err, ErrOddLength) {
		t.Fatal("odd 24 kHz frame")
	}
}

func TestScale(t *testing.T) {
	pcm := []int16{1000, -1000, 32767}
	Scale(pcm, 0.5)
	if pcm[0] != 500 || pcm[1] != -500 || pcm[2] != 16383 {
		t.Fatalf("%v", pcm)
	}
	Scale(pcm, 1)
	Scale(pcm, 3)
	if pcm[2] != 32767 {
		t.Fatalf("saturation: %v", pcm)
	}
}

// fakeDecoder is an "Opus" where a packet of n bytes = n samples per channel.
type fakeDecoder struct{ err error }

func (d fakeDecoder) Decode(packet []byte, pcm []int16) (int, error) {
	if d.err != nil {
		return 0, d.err
	}
	for i := 0; i < len(packet)*Channels; i++ {
		pcm[i] = 7
	}
	return len(packet), nil
}

func TestFormats(t *testing.T) {
	p, _ := newTestPlayer(t, Options{NewDecoder: func(rate, chans int) (Decoder, error) {
		if rate != Rate || chans != Channels {
			t.Fatalf("decoder %d/%d", rate, chans)
		}
		return fakeDecoder{}, nil
	}})
	opus := &stationv1.Format{Codec: stationv1.Codec_CODEC_OPUS, SampleRate: Rate, Channels: Channels}
	pcm48 := &stationv1.Format{SampleRate: Rate, Channels: Channels}
	for id, f := range map[uint32]*stationv1.Format{3000: opus, 3001: pcm48, 3002: nil} {
		if err := p.Add(&stationv1.PlayStream{StreamId: id, Channel: stationv1.Channel_CHANNEL_MEDIA, Format: f}); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []uint32{3000, 3001, 3002} {
		if err := p.Frame(&stationv1.AudioFrame{StreamId: id, Data: make([]byte, 100)}); err != nil {
			t.Fatal(id, err)
		}
	}
	frames := map[uint32]int{}
	for _, s := range p.mix.Playing() {
		frames[s.ID] = s.BufferedFrames
	}
	// opus: 100 "samples per channel"; pcm48: 50 samples = 25 frames; 24k mono: 50 → 100 frames
	if frames[3000] != 100 || frames[3001] != 25 || frames[3002] != 100 {
		t.Fatalf("frames %v", frames)
	}
	if err := p.Add(&stationv1.PlayStream{StreamId: 3003, Format: &stationv1.Format{
		Codec: stationv1.Codec_CODEC_OPUS, SampleRate: 16000, Channels: 1}}); err == nil {
		t.Fatal("Opus at 16 kHz must be rejected")
	}
	if err := p.Add(&stationv1.PlayStream{StreamId: 3000}); err == nil {
		t.Fatal("repeated id")
	}
	if _, ok := p.meta[3000]; !ok {
		t.Fatal("a repeated Add must not remove a live stream")
	}
}

func TestOpusUnavailableOrBroken(t *testing.T) {
	p, _ := newTestPlayer(t, Options{})
	opus := &stationv1.Format{Codec: stationv1.Codec_CODEC_OPUS, SampleRate: Rate, Channels: Channels}
	if err := p.Add(&stationv1.PlayStream{StreamId: 1, Format: opus}); err == nil {
		t.Fatal("without a decoder Opus is unavailable")
	}
	p, _ = newTestPlayer(t, Options{NewDecoder: func(int, int) (Decoder, error) { return nil, errors.New("no") }})
	if err := p.Add(&stationv1.PlayStream{StreamId: 1, Format: opus}); err == nil {
		t.Fatal("factory error")
	}
	p, _ = newTestPlayer(t, Options{NewDecoder: func(int, int) (Decoder, error) { return fakeDecoder{err: errors.New("bad")}, nil }})
	if err := p.Add(&stationv1.PlayStream{StreamId: 1, Format: opus}); err != nil {
		t.Fatal(err)
	}
	if err := p.Frame(&stationv1.AudioFrame{StreamId: 1, Data: []byte{1}}); err == nil {
		t.Fatal("the decode error must come through")
	}
}

// Live stream: the phrase played out, PlaybackFinished without an interruption, once.
func TestLivePhraseFinishes(t *testing.T) {
	p, r := newTestPlayer(t, Options{})
	if err := p.Frame(&stationv1.AudioFrame{StreamId: LiveStream, Data: make([]byte, 96)}); err != nil {
		t.Fatal(err)
	}
	if !p.PlayingTTS() {
		t.Fatal("speech in the live stream is invisible to the tts blocker")
	}
	if err := p.Frame(&stationv1.AudioFrame{StreamId: LiveStream, Last: true}); err != nil {
		t.Fatal(err)
	}
	buf := make([]int16, FrameSize*Channels)
	for range 5 {
		p.tick(buf)
	}
	f := r.finished()
	if len(f) != 1 || f[0].StreamId != LiveStream || f[0].Interrupted {
		t.Fatalf("PlaybackFinished: %v", f)
	}
	// Add of the live stream is a reset, not a new stream
	if err := p.Add(&stationv1.PlayStream{StreamId: LiveStream}); err != nil {
		t.Fatal(err)
	}
}

// An announced stream with EOS: played out, finished, no interruption.
func TestAnnouncedStreamFinishes(t *testing.T) {
	p, r := newTestPlayer(t, Options{})
	if err := p.Add(&stationv1.PlayStream{StreamId: 5, Channel: stationv1.Channel_CHANNEL_EARCON}); err != nil {
		t.Fatal(err)
	}
	if err := p.Frame(&stationv1.AudioFrame{StreamId: 5, Data: make([]byte, 96), Last: true}); err != nil {
		t.Fatal(err)
	}
	buf := make([]int16, FrameSize*Channels)
	for range 5 {
		p.tick(buf)
	}
	if f := r.finished(); len(f) != 1 || f[0].StreamId != 5 || f[0].Interrupted {
		t.Fatalf("PlaybackFinished: %v", f)
	}
	if p.Stats().Active != 0 {
		t.Fatal("a stream that played out is still active")
	}
}

// StopStream without a stream and channel stops everything: a double press and the HA button send this.
// A live stream that never sounded is not reported as interrupted.
func TestStopAllStopsEverything(t *testing.T) {
	p, r := newTestPlayer(t, Options{})
	if err := p.Add(&stationv1.PlayStream{StreamId: 3000, Channel: stationv1.Channel_CHANNEL_MEDIA}); err != nil {
		t.Fatal(err)
	}
	if err := p.Frame(&stationv1.AudioFrame{StreamId: 3000, Data: make([]byte, 960)}); err != nil {
		t.Fatal(err)
	}
	if !p.Stop(&stationv1.StopStream{}) {
		t.Fatal("music was playing: Stop must report the interruption")
	}
	if playing(p, 3000) {
		t.Fatal("music plays after stopping everything")
	}
	p.trackFinished(p.mix.Playing())
	f := r.finished()
	if len(f) != 1 || f[0].StreamId != 3000 || !f[0].Interrupted {
		t.Fatalf("PlaybackFinished: %v", f)
	}
}

// Regression B10: StopStream(TTS channel) also stops announced speech streams, not only the live one.
func TestStopTTSChannelStopsAnnouncedSpeech(t *testing.T) {
	p, r := newTestPlayer(t, Options{})
	for _, ps := range []*stationv1.PlayStream{
		{StreamId: 2001, Channel: stationv1.Channel_CHANNEL_TTS},
		{StreamId: 3000, Channel: stationv1.Channel_CHANNEL_MEDIA},
	} {
		if err := p.Add(ps); err != nil {
			t.Fatal(err)
		}
		if err := p.Frame(&stationv1.AudioFrame{StreamId: ps.StreamId, Data: make([]byte, 960)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.Frame(&stationv1.AudioFrame{StreamId: LiveStream, Data: make([]byte, 960)}); err != nil {
		t.Fatal(err)
	}
	if !p.Stop(&stationv1.StopStream{Channel: stationv1.Channel_CHANNEL_TTS}) {
		t.Fatal("speech was playing")
	}
	if playing(p, 2001) || !playing(p, 3000) {
		t.Fatal("TTS channel: announced speech must stop, music must play on")
	}
	if err := p.Frame(&stationv1.AudioFrame{StreamId: LiveStream, Data: make([]byte, 96)}); err != nil {
		t.Fatal("live stream recreated and accepting frames:", err)
	}
	p.trackFinished(p.mix.Playing())
	got := map[uint32]bool{}
	for _, f := range r.finished() {
		got[f.StreamId] = f.Interrupted
	}
	if !got[LiveStream] || !got[2001] || len(got) != 2 {
		t.Fatalf("PlaybackFinished: %v", got)
	}
}

// Regression B10: a stop during silence reports nothing, so the hub does not think something was interrupted.
func TestStopWhenSilentEmitsNothing(t *testing.T) {
	p, r := newTestPlayer(t, Options{})
	if p.StopSpeechAndMedia() || p.StopSpeech() || p.Stop(&stationv1.StopStream{StreamId: LiveStream}) {
		t.Fatal("there was nothing to stop")
	}
	if f := r.finished(); len(f) != 0 {
		t.Fatalf("PlaybackFinished during silence: %v", f)
	}
}

// A person's intonation interrupts only speech; the stop word stops speech and music.
func TestStopSpeechKeepsMusic(t *testing.T) {
	p, _ := newTestPlayer(t, Options{})
	if err := p.Add(&stationv1.PlayStream{StreamId: 3000, Channel: stationv1.Channel_CHANNEL_MEDIA}); err != nil {
		t.Fatal(err)
	}
	if err := p.Frame(&stationv1.AudioFrame{StreamId: 3000, Data: make([]byte, 960)}); err != nil {
		t.Fatal(err)
	}
	if err := p.Frame(&stationv1.AudioFrame{StreamId: LiveStream, Data: make([]byte, 960)}); err != nil {
		t.Fatal(err)
	}
	if !p.StopSpeech() || !playing(p, 3000) || p.PlayingTTS() {
		t.Fatal("StopSpeech: speech stopped, music plays")
	}
	if !p.StopSpeechAndMedia() || p.Playing() {
		t.Fatal("the stop word stops the music too")
	}
}

// Stop by id: the interrupted stream is marked, an unknown one has no effect.
func TestStopByID(t *testing.T) {
	p, r := newTestPlayer(t, Options{})
	if err := p.Add(&stationv1.PlayStream{StreamId: 9, Channel: stationv1.Channel_CHANNEL_ALERT}); err != nil {
		t.Fatal(err)
	}
	if p.Stop(&stationv1.StopStream{StreamId: 77}) {
		t.Fatal("unknown stream")
	}
	if !p.Stop(&stationv1.StopStream{StreamId: 9}) {
		t.Fatal("announced stream removed")
	}
	p.trackFinished(nil)
	if f := r.finished(); len(f) != 1 || !f[0].Interrupted {
		t.Fatalf("%v", f)
	}
}

// The watchdog removed music without sound: the hub must know that the person stopped nothing.
func TestReapedStreamIsStarved(t *testing.T) {
	p, r := newTestPlayer(t, Options{})
	for _, id := range []uint32{3000, 3001} {
		if err := p.Add(&stationv1.PlayStream{StreamId: id, Channel: stationv1.Channel_CHANNEL_MEDIA}); err != nil {
			t.Fatal(err)
		}
		if err := p.Frame(&stationv1.AudioFrame{StreamId: id, Data: make([]byte, 960)}); err != nil {
			t.Fatal(err)
		}
	}
	p.trackFinished(p.mix.Playing())
	p.Stop(&stationv1.StopStream{StreamId: 3001}) // this one was stopped by the person
	p.reapStuck(time.Now().Add(StuckAfter + time.Second))
	p.trackFinished(p.mix.Playing())
	byID := map[uint32]*stationv1.PlaybackFinished{}
	for _, f := range r.finished() {
		byID[f.StreamId] = f
	}
	if f := byID[3000]; f == nil || !f.Interrupted || !f.Starved {
		t.Fatalf("stuck stream: %v", f)
	}
	if f := byID[3001]; f == nil || !f.Interrupted || f.Starved {
		t.Fatalf("stopped stream: %v", f)
	}
	if p.Stats().Reaped != 1 {
		t.Fatalf("reaped = %d", p.Stats().Reaped)
	}
}

// Regression B1: Frame read the stream registry without the lock while the output thread was cleaning it:
// concurrent map read/write. Run under -race.
func TestFrameRacesWithFinishTracking(t *testing.T) {
	p, _ := newTestPlayer(t, Options{})
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		buf := make([]int16, FrameSize*Channels)
		for {
			select {
			case <-stop:
				return
			default:
				p.tick(buf)
			}
		}
	}()
	for i := uint32(1); i <= 300; i++ {
		_ = p.Add(&stationv1.PlayStream{StreamId: i, Channel: stationv1.Channel_CHANNEL_EARCON})
		_ = p.Frame(&stationv1.AudioFrame{StreamId: i, Data: make([]byte, 8), Last: true})
		_ = p.Frame(&stationv1.AudioFrame{StreamId: i - 1, Data: make([]byte, 8)})
	}
	close(stop)
	wg.Wait()
}

func TestRunWritesAndCountsUnderruns(t *testing.T) {
	w := &stubWriter{underruns: 3, err: errors.New("EPIPE")}
	p, _ := newTestPlayer(t, Options{Opener: &stubOpener{w: w}})
	if err := p.Frame(&stationv1.AudioFrame{StreamId: LiveStream, Data: make([]byte, 960)}); err != nil {
		t.Fatal(err)
	}
	buf := make([]int16, FrameSize*Channels)
	p.tick(buf)
	st := p.Stats()
	if w.samples == 0 || st.Errors != 1 || st.Underruns != 3 {
		t.Fatalf("samples=%d stats=%+v", w.samples, st)
	}
	p.closeDevice()
	if w.closed != 1 || p.Stats().Underruns != 3 {
		t.Fatalf("after close: %+v", p.Stats())
	}
}

func TestVolumeStepAndPersist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "volume.json")
	p, r := newTestPlayer(t, Options{VolumeFile: path})
	if p.Volume() != DefaultVolume {
		t.Fatalf("without the file %d", p.Volume())
	}
	p.VolStep(+60)
	if p.Volume() != 100 {
		t.Fatalf("ceiling: %d", p.Volume())
	}
	p.VolStep(-130)
	if p.Volume() != 0 {
		t.Fatalf("floor: %d", p.Volume())
	}
	p.SetVolume(250)
	if p.Volume() != 100 {
		t.Fatalf("SetVolume is clamped: %d", p.Volume())
	}
	p.SetVolume(37)
	var levels []uint32
	for _, m := range r.msgs {
		if v := m.GetVolumeChanged(); v != nil {
			levels = append(levels, v.Level)
		}
	}
	if len(levels) != 4 || levels[3] != 37 {
		t.Fatalf("VolumeChanged: %v", levels)
	}
	again, _ := newTestPlayer(t, Options{VolumeFile: path})
	if again.Volume() != 37 {
		t.Fatalf("volume did not survive the restart: %d", again.Volume())
	}
	if (VolumeStore{Path: filepath.Join(t.TempDir(), "nope")}).Load() != DefaultVolume {
		t.Fatal("no file: the default")
	}
}

func spectrumLevels(t *testing.T, p *Player, r *recorder, streams []mixer.PlayingStream) int {
	t.Helper()
	buf := make([]int16, FrameSize*Channels)
	for i := range buf {
		buf[i] = int16(10000 * math.Sin(float64(i/2)*2*math.Pi*1000/Rate))
	}
	for range 100 {
		p.feedSpectrum(buf, streams)
	}
	levels := 0
	for _, m := range r.msgs {
		if m.GetLevels() != nil {
			levels++
		}
	}
	return levels
}

// The equaliser needs only music: levels flow while MEDIA plays.
func TestSpectrumOnlyForMusic(t *testing.T) {
	p, r := newTestPlayer(t, Options{})
	media := []mixer.PlayingStream{{ID: 3000, Channel: int32(stationv1.Channel_CHANNEL_MEDIA)}}
	if n := spectrumLevels(t, p, r, media); n < 40 {
		t.Fatalf("%d levels for 2 s of music", n)
	}
	p, r = newTestPlayer(t, Options{})
	speech := []mixer.PlayingStream{{ID: LiveStream, Channel: int32(stationv1.Channel_CHANNEL_TTS)}}
	if n := spectrumLevels(t, p, r, speech); n != 0 {
		t.Fatalf("levels from speech: %d", n)
	}
}

func TestSounding(t *testing.T) {
	p, _ := newTestPlayer(t, Options{})
	if anyOn, tts := p.Sounding(); anyOn || tts {
		t.Fatal("silence")
	}
	if err := p.Add(&stationv1.PlayStream{StreamId: 3, Channel: stationv1.Channel_CHANNEL_MEDIA}); err != nil {
		t.Fatal(err)
	}
	if anyOn, tts := p.Sounding(); !anyOn || tts || p.PlayingTTS() || !p.Playing() {
		t.Fatal("music is not speech")
	}
	p.SetListening(true) // ducking is the mixer's job; here it is only wiring
}

// The station's ring (ALERT) is visible separately: during it the stop word stops the ring.
func TestAlerting(t *testing.T) {
	p, _ := newTestPlayer(t, Options{})
	if p.Alerting() {
		t.Fatal("silence")
	}
	if err := p.Add(&stationv1.PlayStream{StreamId: 7, Channel: stationv1.Channel_CHANNEL_ALERT}); err != nil {
		t.Fatal(err)
	}
	if err := p.Frame(&stationv1.AudioFrame{StreamId: 7, Data: make([]byte, 960)}); err != nil {
		t.Fatal(err)
	}
	if !p.Alerting() || p.PlayingTTS() {
		t.Fatal("a ring is not speech, but it is a ring")
	}
}
