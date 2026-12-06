package alsa

import (
	"errors"
	"os"
	"testing"
)

// The pure part (Config validation, buffer size) works on any platform,
// including a dev Mac without libasound. Live tests run only on the station with
// CHESHIRE_ALSA_LIVE=1 (built with toolchain/Dockerfile.armhf).

func TestConfigValidate(t *testing.T) {
	good := Config{Device: "hw:0,2", Channels: 8, Rate: 96000, PeriodFrames: 3072}
	if err := good.validate(); err != nil {
		t.Fatalf("valid configuration rejected: %v", err)
	}
	for _, bad := range []Config{
		{}, // everything empty
		{Channels: 8, Rate: 96000, PeriodFrames: 3072},      // Device
		{Device: "hw:0,2", Rate: 96000, PeriodFrames: 3072}, // Channels
		{Device: "hw:0,2", Channels: 8, PeriodFrames: 3072}, // Rate
		{Device: "hw:0,2", Channels: 8, Rate: 96000},        // PeriodFrames
		{Device: "speakers", Channels: 2, Rate: 16000, PeriodFrames: 512, BufferFrames: -1},
		{Device: "hw:0,2", Channels: 8, Rate: 96000, PeriodFrames: 3072, BufferFrames: 1024}, // buffer < period
		{Device: "hw:0,2", Channels: -2, Rate: 96000, PeriodFrames: 3072},                    // negative channels
	} {
		if err := bad.validate(); err == nil {
			t.Errorf("configuration %+v must be rejected", bad)
		}
	}
}

func TestWantBufferFrames(t *testing.T) {
	c := Config{Device: "hw:0,2", Channels: 8, Rate: 96000, PeriodFrames: 3072}
	if got := c.wantBufferFrames(); got != StockPeriods*StockPeriod {
		t.Errorf("BufferFrames=0: buffer %d, want %d periods = %d (stock hw:0,2)",
			got, StockPeriods, StockPeriods*StockPeriod)
	}
	c.BufferFrames = 9216
	if got := c.wantBufferFrames(); got != 9216 {
		t.Errorf("explicit buffer: %d, want 9216", got)
	}
}

// NewCapture/NewPlayback must reject broken configs BEFORE touching the
// library; the check works on the stub and on a Mac without libasound.
func TestNewStreamValidation(t *testing.T) {
	var l *Library                                              // a nil receiver is fine: validation comes first
	bad := Config{Channels: 8, Rate: 96000, PeriodFrames: 3072} // empty Device
	if _, err := l.NewCapture(bad); err == nil || errors.Is(err, ErrUnavailable) {
		t.Errorf("NewCapture: want a validation error, got: %v", err)
	}
	if _, err := l.NewPlayback(bad); err == nil || errors.Is(err, ErrUnavailable) {
		t.Errorf("NewPlayback: want a validation error, got: %v", err)
	}
	// a valid config with a closed/missing library gives ErrUnavailable
	good := Config{Device: "hw:0,2", Channels: 8, Rate: 96000, PeriodFrames: 3072}
	if _, err := l.NewCapture(good); !errors.Is(err, ErrUnavailable) {
		t.Errorf("NewCapture with a nil Library: want ErrUnavailable, got: %v", err)
	}
	if _, err := l.NewPlayback(good); !errors.Is(err, ErrUnavailable) {
		t.Errorf("NewPlayback with a nil Library: want ErrUnavailable, got: %v", err)
	}
}

// Open on a machine without libasound (dev Mac, servers) returns a clear dlopen
// error; on the station the library is there, so the negative test is skipped.
func TestOpenWithoutLibasound(t *testing.T) {
	lib, err := Open()
	if err == nil {
		_ = lib.Close()
		t.Skip("libasound is available (the station?): the negative test does not apply")
	}
	if lib != nil {
		t.Fatal("Open returned a Library together with an error")
	}
}

// --- integration part: the station, CHESHIRE_ALSA_LIVE=1 ---

func liveLib(t *testing.T) *Library {
	t.Helper()
	if os.Getenv("CHESHIRE_ALSA_LIVE") != "1" {
		t.Skip("integration tests: CHESHIRE_ALSA_LIVE=1 on the station")
	}
	lib, err := Open()
	if err != nil {
		t.Skipf("libasound did not load: %v", err)
	}
	return lib
}

// Stock capture: hw:0,2, 8 channels S16_LE 96 kHz, period 3072 (the VQE chunk),
// buffer 4 periods (docs/hardware.md "Audio").
func TestLiveCaptureHW02(t *testing.T) {
	lib := liveLib(t)
	defer func() { _ = lib.Close() }()
	cp, err := lib.NewCapture(Config{
		Device:       CaptureDevice,
		Channels:     StockChannels,
		Rate:         StockRate,
		PeriodFrames: StockPeriod,
	})
	if err != nil {
		t.Fatalf("NewCapture: %v", err)
	}
	defer func() { _ = cp.Close() }()

	p := cp.Params()
	if p.Rate != StockRate {
		t.Errorf("rate %d, want %d", p.Rate, StockRate)
	}
	if p.PeriodFrames != StockPeriod {
		t.Errorf("period %d, want %d (the VQE chunk)", p.PeriodFrames, StockPeriod)
	}
	if p.BufferFrames != StockPeriods*StockPeriod {
		t.Errorf("buffer %d, want %d periods = %d", p.BufferFrames, StockPeriods, StockPeriods*StockPeriod)
	}

	buf := make([]int16, int(p.PeriodFrames)*StockChannels)
	for i := 0; i < 2; i++ {
		if err := cp.Read(buf); err != nil {
			t.Fatalf("Read #%d: %v", i+1, err)
		}
	}
	// The microphones hear the room (RMS ~30–90 in silence, hardware.md); zeros
	// mean: check that the Yandex daemons are stopped and hw:0,2 is free.
	var sum float64
	for _, s := range buf {
		sum += float64(s) * float64(s)
	}
	t.Logf("second period: RMS %.1f over all 8 channels (expect ~30–90 in a quiet room)",
		sum/float64(len(buf)))
}

// Output: "speakers" (plug → softvol → dmix → hw:0,0) at 16 kHz/2 channels,
// plug converts. Write silence and close CLEANLY (drop + close);
// SIGKILL of a process with open output jams dmix until a reboot.
func TestLivePlaybackSpeakers(t *testing.T) {
	lib := liveLib(t)
	defer func() { _ = lib.Close() }()
	pb, err := lib.NewPlayback(Config{
		Device:       PlaybackDevice,
		Channels:     2,
		Rate:         16000,
		PeriodFrames: 512,
	})
	if err != nil {
		t.Fatalf("NewPlayback: %v", err)
	}
	p := pb.Params()
	t.Logf("speakers: period %d, buffer %d, rate %d", p.PeriodFrames, p.BufferFrames, p.Rate)

	silence := make([]int16, int(p.PeriodFrames)*2)
	for i := 0; i < 8; i++ {
		if err := pb.Write(silence); err != nil {
			t.Fatalf("Write #%d: %v", i+1, err)
		}
	}
	if err := pb.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// The loss counters can be read where there is no stream: the stub, an output never opened.
func TestCountersWithoutStream(t *testing.T) {
	var nilPlayback *Playback
	if got := nilPlayback.Underruns(); got != 0 {
		t.Errorf("Underruns of nil: %d, want 0", got)
	}
	var p Playback
	if got := p.Underruns(); got != 0 {
		t.Errorf("Underruns of an output never opened: %d, want 0", got)
	}
	var c Capture
	if got := c.Xruns(); got != 0 {
		t.Errorf("Xruns of a capture never opened: %d, want 0", got)
	}
}
