//go:build !(cgo && linux && arm)

// Stub for everything that is not the station: the whole package API is present but
// returns ErrUnavailable, so that `go vet ./...` and `go test ./...`
// build the rest of the project (the yevil/stub.go pattern). Config validation
// works here too: configuration errors do not depend on the platform.

package alsa

import "sync/atomic"

// No stream is ever opened here, so the types carry only the fields
// the shared methods in alsa.go read.
type (
	// Library: libasound is not loaded here.
	Library struct{}
	// Capture is a capture stream (never opened on this platform).
	Capture struct {
		cfg               Config
		params            Params
		wideRMS, wideMean []float64
		xruns             atomic.Uint64
	}
	// Playback is an output stream (never opened on this platform).
	Playback struct {
		params    Params
		underruns atomic.Uint64
	}
)

func Open() (*Library, error) { return nil, ErrUnavailable }

func (l *Library) Close() error { return nil }

func (l *Library) NewCapture(c Config) (*Capture, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	return nil, ErrUnavailable
}

func (l *Library) NewPlayback(c Config) (*Playback, error) {
	if err := c.validate(); err != nil {
		return nil, err
	}
	return nil, ErrUnavailable
}

func (c *Capture) Read(pcm []int16) error { return ErrUnavailable }
func (c *Capture) Close() error           { return nil }
func (c *Capture) Reopen() error          { return ErrUnavailable }

func (p *Playback) Write(pcm []int16) error { return ErrUnavailable }
func (p *Playback) Close() error            { return nil }
