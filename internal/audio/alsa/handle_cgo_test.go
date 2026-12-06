//go:build cgo && linux && arm

package alsa

import (
	"errors"
	"testing"
	"unsafe"
)

// A closed or never opened stream must not reach C: after a failed
// Reopen the handle is cleared, and Read must answer ErrClosed instead of
// reading a freed snd_pcm_t. No library is needed here, only the guard
// conditions are checked.
func TestClosedStreamGuards(t *testing.T) {
	var c Capture
	if err := c.Read(make([]int16, 8)); !errors.Is(err, ErrClosed) {
		t.Errorf("Read without a handle: %v, want ErrClosed", err)
	}
	if err := c.Close(); err != nil {
		t.Errorf("Close without a handle: %v, want nil", err)
	}
	if err := c.Reopen(); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Reopen without a library: %v, want ErrUnavailable", err)
	}
	var p Playback
	if err := p.Write(make([]int16, 2)); !errors.Is(err, ErrClosed) {
		t.Errorf("Write without a handle: %v, want ErrClosed", err)
	}
	if err := p.Close(); err != nil {
		t.Errorf("Close of output without a handle: %v, want nil", err)
	}
}

// The stream outlived its library (Library.Close before the stream): the
// unloaded symbols must not be called, hence ErrUnavailable, and Close also
// forgets the handle so that a second call is a no-op.
func TestStreamOutlivesLibrary(t *testing.T) {
	var dummy byte
	lib := &Library{}
	c := &Capture{lib: lib, h: unsafe.Pointer(&dummy), cfg: Config{Channels: 1}}
	if err := c.Read(make([]int16, 4)); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Read after the library was unloaded: %v, want ErrUnavailable", err)
	}
	if err := c.Close(); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Close after the library was unloaded: %v, want ErrUnavailable", err)
	}
	if err := c.Read(make([]int16, 4)); !errors.Is(err, ErrClosed) {
		t.Errorf("Read after Close: %v, want ErrClosed", err)
	}
	p := &Playback{lib: lib, h: unsafe.Pointer(&dummy), channels: 1}
	if err := p.Write(make([]int16, 4)); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Write after the library was unloaded: %v, want ErrUnavailable", err)
	}
	if err := p.Close(); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Close of output after the library was unloaded: %v, want ErrUnavailable", err)
	}
	if err := p.Close(); err != nil {
		t.Errorf("second Close of output: %v, want nil", err)
	}
}
