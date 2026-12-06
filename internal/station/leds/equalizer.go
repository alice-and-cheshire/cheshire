package leds

import (
	"math"
	"sync"
	"time"
)

// spectrumStale: this long without new levels means the music ended or was paused. Levels come every
// 40 ms, with headroom for an IPC hiccup.
const spectrumStale = 300 * time.Millisecond

// Spectrum holds the latest spectrum bands from audiod. The IPC receiver writes, the renderer reads.
type Spectrum struct {
	mu    sync.Mutex
	bands []byte
	at    time.Time
	now   func() time.Time
}

// NewSpectrum returns an empty source: while there are no levels, there is no equalizer.
func NewSpectrum() *Spectrum { return &Spectrum{now: time.Now} }

// Set remembers a frame of bands; the slice is copied.
func (s *Spectrum) Set(bands []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bands = append(s.bands[:0], bands...)
	s.at = s.now()
}

// fresh returns a copy of the bands if they are still current.
func (s *Spectrum) fresh() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.bands) == 0 || s.now().Sub(s.at) > spectrumStale {
		return nil
	}
	return append([]byte(nil), s.bands...)
}

// equalizerScene is a mirrored equalizer: from the start of the ring, bands from low to
// high go both ways. The symmetry reads as one picture, and on the Mini the pixels merge in pairs anyway.
type equalizerScene struct {
	src  *Spectrum
	rest Scene
}

// NewEqualizerScene: while levels come, an equalizer; otherwise the rest scene (ordinary idle).
func NewEqualizerScene(src *Spectrum, rest Scene) Scene {
	return equalizerScene{src: src, rest: rest}
}

func (s equalizerScene) Frame(t time.Duration) ([]RGB, bool) {
	bands := s.src.fresh()
	if bands == nil {
		frame, _ := s.rest.Frame(t)
		return frame, false
	}
	out := make([]RGB, RingPixels)
	half := RingPixels / 2
	for i := range half {
		b := i * len(bands) / half
		// The power: the eye sees brightness almost logarithmically, without it quiet bands shine almost like loud ones.
		v := math.Pow(float64(bands[b])/255, 1.8)
		c := hsv(0.78*float64(b)/float64(max(len(bands)-1, 1)), 1, v) // from red to violet
		out[i], out[RingPixels-1-i] = c, c
	}
	return out, false
}
