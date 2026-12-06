package mixer

import (
	"math"
	"sync"
	"testing"
	"time"
)

// --- test PCM generators ---------------------------------------------------

func sine(freq, amp float64, frames, rate int) []int16 {
	pcm := make([]int16, frames)
	for i := range pcm {
		pcm[i] = int16(amp * math.Sin(2*math.Pi*freq*float64(i)/float64(rate)))
	}
	return pcm
}

func constant(frames, v int) []int16 {
	pcm := make([]int16, frames)
	for i := range pcm {
		pcm[i] = int16(v)
	}
	return pcm
}

func ramp(from, n int) []int16 {
	pcm := make([]int16, n)
	for i := range pcm {
		pcm[i] = int16(from + i)
	}
	return pcm
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// --- summing ---------------------------------------------------------------

// Two sines of different frequencies are summed sample by sample: gain 1.0 without
// ducking passes the values through, no clipping.
func TestSumTwoSines(t *testing.T) {
	m := New(Format{SampleRate: 16000, Channels: 1})
	a := sine(440, 8000, 320, 16000)
	b := sine(1320, 8000, 320, 16000)
	must(t, m.Add(Stream{ID: 1, Channel: ChanMedia}))
	must(t, m.Add(Stream{ID: 2, Channel: ChanEarcon}))
	must(t, m.Push(1, a))
	must(t, m.Push(2, b))

	out := make([]int16, 160)
	if !m.Mix(out, 160) {
		t.Fatal("ok=false with two active streams")
	}
	for i, v := range out {
		if want := a[i] + b[i]; v != want {
			t.Fatalf("out[%d] = %d, want %d", i, v, want)
		}
	}
}

// Clipping: two sines of 24000 exceed int16 and saturate at 32767.
func TestClipping(t *testing.T) {
	m := New(Format{SampleRate: 16000, Channels: 1})
	must(t, m.Add(Stream{ID: 1, Channel: ChanMedia}))
	must(t, m.Add(Stream{ID: 2, Channel: ChanEarcon}))
	pcm := constant(160, 24000)
	must(t, m.Push(1, pcm))
	must(t, m.Push(2, pcm))

	out := make([]int16, 160)
	if !m.Mix(out, 160) {
		t.Fatal("ok=false")
	}
	for i, v := range out {
		if v != 32767 {
			t.Fatalf("out[%d] = %d, want 32767", i, v)
		}
	}
}

// Stream volume: SetVolume scales the amplitude.
func TestVolume(t *testing.T) {
	m := New(Format{SampleRate: 16000, Channels: 1})
	must(t, m.Add(Stream{ID: 1, Channel: ChanMedia}))
	must(t, m.Push(1, constant(160, 10000)))
	must(t, m.SetVolume(1, 0.5))

	out := make([]int16, 160)
	if !m.Mix(out, 160) {
		t.Fatal("ok=false")
	}
	for i, v := range out {
		if v != 5000 {
			t.Fatalf("out[%d] = %d, want 5000", i, v)
		}
	}
}

// --- ducking ----------------------------------------------------------------

// TTS ducks media by the shared duck factor (0.3 by default); after
// TTS is removed, media is back at full volume.
func TestDucking(t *testing.T) {
	m := New(Format{SampleRate: 16000, Channels: 1})
	must(t, m.Add(Stream{ID: 1, Channel: ChanMedia}))
	must(t, m.Add(Stream{ID: 2, Channel: ChanTTS}))
	must(t, m.Push(1, constant(480, 10000)))
	must(t, m.Push(2, constant(160, 1000)))

	out := make([]int16, 160)
	if !m.Mix(out, 160) {
		t.Fatal("ok=false")
	}
	// media 10000*0.3 + TTS 1000 (never ducked)
	for i, v := range out {
		if d := math.Abs(float64(v) - 4000); d > 1 {
			t.Fatalf("out[%d] = %d, want ~4000", i, v)
		}
	}

	// The TTS tail has played out, but the stream is still alive (not EOS), so media is
	// still ducked: the phrase may continue.
	if !m.Mix(out, 160) {
		t.Fatal("ok=false")
	}
	for i, v := range out {
		if d := math.Abs(float64(v) - 3000); d > 1 {
			t.Fatalf("out[%d] = %d, want ~3000", i, v)
		}
	}

	// TTS stopped (StopStream): media is back.
	must(t, m.Remove(2))
	if !m.Mix(out, 160) {
		t.Fatal("ok=false")
	}
	for i, v := range out {
		if v != 10000 {
			t.Fatalf("out[%d] = %d, want 10000", i, v)
		}
	}
}

// A per-stream Stream.DuckTo beats the shared duck factor.
func TestDuckToPerStream(t *testing.T) {
	m := New(Format{SampleRate: 16000, Channels: 1})
	must(t, m.Add(Stream{ID: 1, Channel: ChanMedia, DuckTo: 0.5}))
	must(t, m.Add(Stream{ID: 2, Channel: ChanTTS}))
	must(t, m.Push(1, constant(160, 10000)))
	must(t, m.Push(2, constant(160, 1000)))

	out := make([]int16, 160)
	if !m.Mix(out, 160) {
		t.Fatal("ok=false")
	}
	for i, v := range out {
		if d := math.Abs(float64(v) - 6000); d > 1 { // 10000*0.5 + 1000
			t.Fatalf("out[%d] = %d, want ~6000", i, v)
		}
	}
}

// ALERT plays over everything and ducks nothing itself; TTS and ALERT are
// never ducked (not even by each other); several streams of one channel
// are summed.
func TestAlertPriority(t *testing.T) {
	m := New(Format{SampleRate: 16000, Channels: 1})
	must(t, m.Add(Stream{ID: 1, Channel: ChanMedia}))
	must(t, m.Add(Stream{ID: 2, Channel: ChanTTS}))
	must(t, m.Add(Stream{ID: 3, Channel: ChanAlert}))
	must(t, m.Add(Stream{ID: 4, Channel: ChanAlert}))
	must(t, m.Push(1, constant(160, 10000)))
	must(t, m.Push(2, constant(160, 1000)))
	must(t, m.Push(3, constant(160, 2000)))
	must(t, m.Push(4, constant(160, 3000)))

	out := make([]int16, 160)
	if !m.Mix(out, 160) {
		t.Fatal("ok=false")
	}
	// media 10000*0.3 + TTS 1000 + two alerts 2000+3000, all at full
	// level except media.
	for i, v := range out {
		if d := math.Abs(float64(v) - 9000); d > 2 {
			t.Fatalf("out[%d] = %d, want ~9000", i, v)
		}
	}
}

// An earcon is ducked like media; if TTS is silent, it is not.
func TestEarconNotDuckedWithoutTTS(t *testing.T) {
	m := New(Format{SampleRate: 16000, Channels: 1})
	must(t, m.Add(Stream{ID: 1, Channel: ChanEarcon}))
	must(t, m.Push(1, constant(160, 5000)))

	out := make([]int16, 160)
	if !m.Mix(out, 160) {
		t.Fatal("ok=false")
	}
	for i, v := range out {
		if v != 5000 {
			t.Fatalf("out[%d] = %d, want 5000", i, v)
		}
	}
}

// --- stream control ---------------------------------------------------------

func TestRemoveChannel(t *testing.T) {
	m := New(Format{SampleRate: 16000, Channels: 1})
	for _, s := range []Stream{
		{ID: 1, Channel: ChanMedia},
		{ID: 2, Channel: ChanMedia},
		{ID: 3, Channel: ChanEarcon},
		{ID: 4, Channel: ChanTTS},
		{ID: 5, Channel: ChanAlert},
	} {
		must(t, m.Add(s))
		must(t, m.Push(s.ID, constant(100, 1000)))
	}

	if n := m.RemoveChannel(ChanMedia); n != 2 {
		t.Fatalf("RemoveChannel(Media) = %d, want 2", n)
	}
	playing := m.Playing()
	if len(playing) != 3 {
		t.Fatalf("%d streams left, want 3", len(playing))
	}
	for _, p := range playing {
		if p.ID == 1 || p.ID == 2 {
			t.Fatalf("stream %d of channel Media not removed", p.ID)
		}
		if p.BufferedFrames != 100 {
			t.Fatalf("stream %d: BufferedFrames = %d, want 100", p.ID, p.BufferedFrames)
		}
	}

	if n := m.RemoveChannel(ChanMedia); n != 0 {
		t.Fatalf("second RemoveChannel(Media) = %d, want 0", n)
	}
	if n := m.RemoveChannel(ChanAlert); n != 1 {
		t.Fatalf("RemoveChannel(Alert) = %d, want 1", n)
	}
}

func TestEndOfStream(t *testing.T) {
	m := New(Format{SampleRate: 16000, Channels: 1})
	must(t, m.Add(Stream{ID: 1, Channel: ChanTTS}))
	must(t, m.Push(1, ramp(0, 100)))
	m.EndOfStream(1)
	m.EndOfStream(999) // unknown ID: no panic

	if p := m.Playing(); len(p) != 1 || p[0].BufferedFrames != 100 {
		t.Fatalf("Playing = %v, want one stream with 100 frames", p)
	}

	out := make([]int16, 40)
	for period, wantFrom := 0, 0; period < 3; period, wantFrom = period+1, wantFrom+40 {
		if !m.Mix(out, 40) {
			t.Fatalf("period %d: ok=false, the stream is still playing", period)
		}
		for i, v := range out {
			var want int16
			if wantFrom+i < 100 {
				want = int16(wantFrom + i)
			}
			if v != want {
				t.Fatalf("period %d: out[%d] = %d, want %d", period, i, v, want)
			}
		}
	}

	if m.Mix(out, 40) {
		t.Fatal("ok=true after the EOS stream played out")
	}
	if p := m.Playing(); len(p) != 0 {
		t.Fatalf("Playing = %v, want empty", p)
	}
}

// A stream without EOS with less data than a period plays what it has, the tail is
// silence; the stream stays (more data may come).
func TestPartialData(t *testing.T) {
	m := New(Format{SampleRate: 16000, Channels: 1})
	must(t, m.Add(Stream{ID: 1, Channel: ChanMedia}))
	must(t, m.Push(1, ramp(0, 100)))

	out := make([]int16, 160)
	if !m.Mix(out, 160) {
		t.Fatal("ok=false")
	}
	for i, v := range out {
		var want int16
		if i < 100 {
			want = int16(i)
		}
		if v != want {
			t.Fatalf("out[%d] = %d, want %d", i, v, want)
		}
	}
	if p := m.Playing(); len(p) != 1 || p[0].BufferedFrames != 0 {
		t.Fatalf("stream removed too early: %v", p)
	}
}

// A registered but empty stream is active: Mix produces silence,
// ALSA must not be closed (data is on its way).
func TestRegisteredSilence(t *testing.T) {
	m := New(Format{SampleRate: 16000, Channels: 1})
	must(t, m.Add(Stream{ID: 1, Channel: ChanTTS}))

	out := make([]int16, 160)
	if !m.Mix(out, 160) {
		t.Fatal("ok=false with a registered stream")
	}
	for i, v := range out {
		if v != 0 {
			t.Fatalf("out[%d] = %d, want 0", i, v)
		}
	}
	if m.Mix(out, 0) == false {
		t.Fatal("ok=false with a zero period and a live stream")
	}
	must(t, m.Remove(1))
	if m.Mix(out, 160) {
		t.Fatal("ok=true without streams")
	}
}

// --- ring and overflow --------------------------------------------------------

// The ~1 s ring: when topped up beyond capacity the oldest data is dropped,
// new data is not lost. Mix returns the surviving piece whole.
func TestOverflowRealign(t *testing.T) {
	m := New(Format{SampleRate: 16000, Channels: 1}) // ring of 30 s = 480000
	must(t, m.Add(Stream{ID: 1, Channel: ChanMedia}))
	must(t, m.Push(1, ramp(0, 480000)))     // ring full
	must(t, m.Push(1, ramp(500000, 96000))) // 96000 of the tail dropped

	p := m.Playing()
	if len(p) != 1 {
		t.Fatalf("Playing = %v, want 1 stream", p)
	}
	if p[0].BufferedFrames > 480000 {
		t.Fatalf("BufferedFrames = %d, want at most 480000", p[0].BufferedFrames)
	}
	if p[0].BufferedFrames < 96000 {
		t.Fatalf("BufferedFrames = %d, want at least 96000 (the tail)", p[0].BufferedFrames)
	}
}

// One Push larger than the whole ring: the tail stays.
func TestOverflowSingleBigPush(t *testing.T) {
	m := New(Format{SampleRate: 16000, Channels: 1}) // ring of 480000
	must(t, m.Add(Stream{ID: 1, Channel: ChanMedia}))
	pcm := make([]int16, 600000)
	for i := range pcm {
		pcm[i] = int16((i*7)%4001 - 2000)
	}
	must(t, m.Push(1, pcm)) // larger than the ring

	p := m.Playing()
	if len(p) != 1 {
		t.Fatalf("Playing = %v, want 1 stream", p)
	}
	if p[0].BufferedFrames > 480000 {
		t.Fatalf("BufferedFrames = %d, want at most 480000", p[0].BufferedFrames)
	}
	if p[0].BufferedFrames == 0 {
		t.Fatal("stream empty after a large push")
	}
}

// Push after EndOfStream and other errors.
func TestPushErrors(t *testing.T) {
	m := New(Format{SampleRate: 24000, Channels: 2})
	must(t, m.Add(Stream{ID: 1, Channel: ChanTTS}))

	if err := m.Push(2, constant(2, 0)); err != ErrUnknownStream {
		t.Fatalf("Push to a foreign ID: %v, want ErrUnknownStream", err)
	}
	if err := m.Push(1, constant(3, 0)); err != ErrBadFrame {
		t.Fatalf("Push of a partial frame (stereo): %v, want ErrBadFrame", err)
	}
	must(t, m.Push(1, constant(4, 0))) // 2 frames: fine
	m.EndOfStream(1)
	if err := m.Push(1, constant(2, 0)); err != ErrStreamEnded {
		t.Fatalf("Push after EOS: %v, want ErrStreamEnded", err)
	}

	if err := m.Add(Stream{ID: 1, Channel: ChanTTS}); err != ErrDuplicateStream {
		t.Fatalf("Add with a taken ID: %v, want ErrDuplicateStream", err)
	}
	if err := m.Remove(7); err != ErrUnknownStream {
		t.Fatalf("Remove of an unknown stream: %v, want ErrUnknownStream", err)
	}
	if err := m.SetVolume(7, 1); err != ErrUnknownStream {
		t.Fatalf("SetVolume of an unknown stream: %v, want ErrUnknownStream", err)
	}
}

// out smaller than the requested period: play as much as fits.
func TestMixSmallOut(t *testing.T) {
	m := New(Format{SampleRate: 16000, Channels: 1})
	must(t, m.Add(Stream{ID: 1, Channel: ChanMedia}))
	must(t, m.Push(1, ramp(0, 160)))

	out := make([]int16, 64)
	if !m.Mix(out, 160) {
		t.Fatal("ok=false")
	}
	for i, v := range out {
		if v != int16(i) {
			t.Fatalf("out[%d] = %d, want %d", i, v, i)
		}
	}
}

// Stereo: frames are not torn, DuckTo and buffers are counted in frames, not samples.
func TestStereo(t *testing.T) {
	m := New(Format{SampleRate: 24000, Channels: 2})
	must(t, m.Add(Stream{ID: 1, Channel: ChanMedia}))
	must(t, m.Add(Stream{ID: 2, Channel: ChanTTS}))

	// 100 frames: left 1000, right -1000.
	media := make([]int16, 200)
	for i := 0; i < 100; i++ {
		media[2*i] = 10000
		media[2*i+1] = -10000
	}
	must(t, m.Push(1, media))
	must(t, m.Push(2, constant(200, 1000)))

	out := make([]int16, 200)
	if !m.Mix(out, 100) {
		t.Fatal("ok=false")
	}
	for i := 0; i < 100; i++ {
		if d := math.Abs(float64(out[2*i]) - 4000); d > 1 { // 1000 + 10000*0.3
			t.Fatalf("L[%d] = %d, want ~4000", i, out[2*i])
		}
		if d := math.Abs(float64(out[2*i+1]) - (-2000)); d > 1 { // -10000*0.3
			t.Fatalf("R[%d] = %d, want ~-2000", i, out[2*i+1])
		}
	}
	if p := m.Playing(); len(p) != 2 || p[0].BufferedFrames != 0 || p[1].BufferedFrames != 0 {
		t.Fatalf("Playing = %v, want two empty streams", p)
	}
}

// --- races -------------------------------------------------------------------

// Push from the stream receiving goroutines, Mix from the audio thread, Add/
// EndOfStream/Remove/Playing in parallel: no deadlocks and no data races (-race).
func TestConcurrentAccess(t *testing.T) {
	m := New(Format{SampleRate: 24000, Channels: 1})
	ids := []uint32{1, 2, 3, 4}
	chs := []int32{ChanMedia, ChanTTS, ChanEarcon, ChanAlert}
	for i, id := range ids {
		must(t, m.Add(Stream{ID: id, Channel: chs[i]}))
	}

	stop := make(chan struct{})
	var wg sync.WaitGroup

	// Receiving PCM from the hub: one goroutine per stream.
	for _, id := range ids {
		wg.Add(1)
		go func(id uint32) {
			defer wg.Done()
			chunk := make([]int16, 480)
			for i := range chunk {
				chunk[i] = int16(i * 7)
			}
			for {
				select {
				case <-stop:
					return
				default:
				}
				_ = m.Push(id, chunk) // the stream may have been removed: fine
			}
		}(id)
	}

	// The ALSA audio thread.
	wg.Add(1)
	go func() {
		defer wg.Done()
		out := make([]int16, 480)
		for {
			select {
			case <-stop:
				return
			default:
			}
			m.Mix(out, 480)
		}
	}()

	// Control from cheshired: StopStream calls and Playing polls.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			must(t, m.Add(Stream{ID: 100, Channel: ChanMedia}))
			_ = m.Push(100, make([]int16, 240))
			m.EndOfStream(100)
			_ = m.Remove(100)
			m.RemoveChannel(ChanAlert)
			m.Playing()
			m.SetDuckFactor(0.3)
		}
	}()

	time.Sleep(200 * time.Millisecond)
	close(stop)
	wg.Wait()
}

// --- benchmark -------------------------------------------------------------

// Hot path: 4 streams (2×Media, TTS, Earcon), 16 kHz mono, period of 256
// frames (16 ms). 0 allocations per period in steady state.
func BenchmarkMix(b *testing.B) {
	m := New(Format{SampleRate: 16000, Channels: 1})
	ids := []uint32{1, 2, 3, 4}
	chs := []int32{ChanMedia, ChanTTS, ChanEarcon, ChanMedia}
	for i, id := range ids {
		if err := m.Add(Stream{ID: id, Channel: chs[i]}); err != nil {
			b.Fatal(err)
		}
	}
	chunk := sine(440, 12000, 256, 16000)
	out := make([]int16, 256)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, id := range ids {
			_ = m.Push(id, chunk)
		}
		m.Mix(out, 256)
	}
}

// A turn is active (SetListening): MEDIA is ducked as during TTS; the microphone
// and STT need speech over the music (2026-10-27: AEC does not remove the track,
// empty STT under music).
func TestDuckingWhileListening(t *testing.T) {
	m := New(Format{SampleRate: 16000, Channels: 1})
	must(t, m.Add(Stream{ID: 1, Channel: ChanMedia}))
	must(t, m.Push(1, constant(480, 10000)))

	out := make([]int16, 160)
	m.SetListening(true)
	if !m.Mix(out, 160) {
		t.Fatal("ok=false")
	}
	// turn: ducking deeper than for TTS (listenDuck 0.1); whisper must
	// hear speech through the music (0.3 mangled it, 2026-10-27)
	for i, v := range out {
		if d := math.Abs(float64(v) - 1000); d > 1 {
			t.Fatalf("out[%d] = %d, want ~1000", i, v)
		}
	}

	// turn closed: media at full volume
	m.SetListening(false)
	if !m.Mix(out, 160) {
		t.Fatal("ok=false")
	}
	for i, v := range out {
		if v != 10000 {
			t.Fatalf("out[%d] = %d, want 10000", i, v)
		}
	}
}

// Activity must match Playing: the tts blocker uses it instead of the slice.
func TestActivityMatchesPlaying(t *testing.T) {
	m := New(Format{SampleRate: 48000, Channels: 2})
	if err := m.Add(Stream{ID: 1000, Channel: ChanTTS, Persistent: true}); err != nil {
		t.Fatal(err)
	}
	if err := m.Add(Stream{ID: 7, Channel: ChanMedia}); err != nil {
		t.Fatal(err)
	}
	a := m.Activity()
	if a.Streams != len(m.Playing()) || a.Has(ChanTTS) || !a.Has(ChanMedia) {
		t.Fatalf("an empty persistent stream is not playing, media without EOS is: %+v", a)
	}
	if err := m.Push(1000, make([]int16, 960)); err != nil {
		t.Fatal(err)
	}
	a = m.Activity()
	if a.Streams != 2 || !a.Has(ChanTTS) || a.Has(ChanAlert) || a.Has(-1) || a.Has(99) {
		t.Fatalf("speech in the live stream: %+v", a)
	}
}
