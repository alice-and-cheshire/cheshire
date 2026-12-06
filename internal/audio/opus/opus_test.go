package opus

import (
	"errors"
	"math"
	"os"
	"testing"
)

// openLive opens libopus; if the machine does not have it, the test is skipped:
// `go test ./...` must be green without the library. CHESHIRE_OPUS_LIVE
// gives an explicit library path (then Open must succeed; "1" means search
// DefaultSearchPaths).
func openLive(t *testing.T) *Library {
	t.Helper()
	if p := os.Getenv("CHESHIRE_OPUS_LIVE"); p != "" && p != "1" {
		lib, err := Open(p)
		if err != nil {
			t.Fatalf("CHESHIRE_OPUS_LIVE=%s: %v", p, err)
		}
		return lib
	}
	lib, err := Open("")
	if err != nil {
		t.Skipf("libopus unavailable: %v", err)
	}
	return lib
}

func TestOpenExplicitPathFails(t *testing.T) {
	if _, err := Open("/nonexistent/libopus.so"); err == nil {
		t.Fatal("want an error for a nonexistent path")
	}
}

// The station's voice path (design.md §4.4): 16 kHz mono, 20 ms frames,
// 24 kbit/s, signal is speech.
func TestEncodeDecodeRoundTrip(t *testing.T) {
	lib := openLive(t)
	defer func() { _ = lib.Close() }()

	const (
		rate   = 16000
		frame  = 320 // 20 ms
		frames = 25  // 500 ms
	)

	enc, err := lib.NewEncoder(rate, 1, frame, AppVoip)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = enc.Close() }()
	for _, set := range []func() error{
		func() error { return enc.SetBitrate(24000) },
		func() error { return enc.SetComplexity(8) },
		func() error { return enc.SetSignal(SignalVoice) },
	} {
		if err := set(); err != nil {
			t.Fatal(err)
		}
	}

	dec, err := lib.NewDecoder(rate, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dec.Close() }()

	// 440 Hz sine, amplitude 0.3
	src := make([]int16, frames*frame)
	for i := range src {
		src[i] = int16(0.3 * 32767 * math.Sin(2*math.Pi*440*float64(i)/rate))
	}

	buf := make([]byte, 4000)
	var decoded []int16
	for f := 0; f < frames; f++ {
		n, err := enc.Encode(src[f*frame:(f+1)*frame], buf)
		if err != nil {
			t.Fatal(err)
		}
		if n <= 0 || n > len(buf) {
			t.Fatalf("frame %d: nbytes=%d", f, n)
		}
		pkt := buf[:n]

		if ns, err := lib.PacketSamples(pkt, rate); err != nil || ns != frame {
			t.Fatalf("frame %d: PacketSamples=%d err=%v (want %d)", f, ns, err, frame)
		}
		if nf, err := lib.PacketFrames(pkt); err != nil || nf != 1 {
			t.Fatalf("frame %d: PacketFrames=%d err=%v", f, nf, err)
		}

		out := make([]int16, frame)
		got, err := dec.Decode(pkt, out)
		if err != nil {
			t.Fatal(err)
		}
		if got != frame {
			t.Fatalf("frame %d: decoded %d samples, want %d", f, got, frame)
		}
		decoded = append(decoded, out...)
	}

	// The encode→decode path adds a constant delay (~13 ms for SILK), so
	// the signal is compared window by window rather than all at once: each source window
	// must be found in the decoded stream with a high correlation.
	const win = 640
	for start := 0; start+win <= len(src); start += win {
		var c float64
		for lag := 0; start+lag+win <= len(decoded) && lag <= 500; lag++ {
			if k := corr(decoded[start+lag:start+lag+win], src[start:start+win]); k > c {
				c = k
			}
		}
		if c < 0.9 {
			t.Fatalf("window %d: maximum correlation %.3f, the decoder returned the wrong signal", start/win, c)
		}
	}
}

// corr is the normalised correlation of two fragments.
func corr(a, b []int16) float64 {
	var dot, ea, eb float64
	for i := range b {
		x := float64(a[i])
		y := float64(b[i])
		dot += x * y
		ea += x * x
		eb += y * y
	}
	return dot / math.Sqrt(ea*eb)
}

func TestErrors(t *testing.T) {
	lib := openLive(t)
	defer func() { _ = lib.Close() }()

	var oe *OpusError

	// invalid rate
	if _, err := lib.NewEncoder(12345, 1, 320, AppVoip); !errors.As(err, &oe) || oe.Code >= 0 {
		t.Fatalf("NewEncoder rate=12345: err=%v, not an *OpusError with a negative code", err)
	}
	// channels can only be 1 or 2
	if _, err := lib.NewDecoder(16000, 3); !errors.As(err, &oe) || oe.Code >= 0 {
		t.Fatalf("NewDecoder 3 channels: err=%v, not an *OpusError with a negative code", err)
	}

	enc, err := lib.NewEncoder(16000, 1, 320, AppVoip)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = enc.Close() }()

	// invalid frame duration: 321 samples is not 2.5/5/10/20/40/60 ms
	if _, err := enc.Encode(make([]int16, 321), make([]byte, 4000)); !errors.As(err, &oe) || oe.Code >= 0 {
		t.Fatalf("Encode 321 samples: err=%v, not an *OpusError with a negative code", err)
	}
	// pcm not a multiple of the channels: our own error, caught before C
	if _, err := enc.Encode(make([]int16, 321), nil); err == nil {
		t.Fatal("Encode with a nil buffer must fail")
	}

	dec, err := lib.NewDecoder(16000, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dec.Close() }()

	// corrupted packet: TOC byte 0xff is an invalid coding configuration
	if _, err := dec.Decode([]byte{0xff, 0xff, 0xff}, make([]int16, 320)); !errors.As(err, &oe) || oe.Code >= 0 {
		t.Fatalf("Decode of a corrupted packet: err=%v, not an *OpusError with a negative code", err)
	}
	if _, err := lib.PacketSamples([]byte{0xff, 0xff, 0xff}, 16000); !errors.As(err, &oe) || oe.Code >= 0 {
		t.Fatalf("PacketSamples of a corrupted packet: err=%v, not an *OpusError with a negative code", err)
	}
}
