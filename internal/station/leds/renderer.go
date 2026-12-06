package leds

import (
	"context"
	"errors"
	"log"
	"sync"
	"sync/atomic"
	"time"
)

// DefaultFPS is the default render rate. design.md §4.3 says
// "30–60 fps"; 30 is enough for "breathing" and waves, a frame costs 72 bytes,
// and the fb trigger pushes out only the last written frame anyway.
const DefaultFPS = 30

// Shower is where the renderer outputs a frame: 24 colours 0xRRGGBB. Implementations:
// Ring (Midi, /dev/fb0) and bct3236.Ring (Mini, the I2C BCT3236 clone,
// downsampling 24 virtual pixels into 12 physical diodes).
// The interface is the same flexibility point as Framebuffer, but at the level
// of human colours: the driver knows its own byte order.
type Shower interface {
	Show(colors []RGB) error
}

// Renderer is a render loop with a fixed FPS: once per tick it asks the
// scene for a frame, applies the brightness multiplier and writes it to the ring. Switching
// scenes is instant, the new scene's time starts from zero. Brightness is
// a common 0..1 multiplier for all output; it belongs to AutoBrightness.
type Renderer struct {
	ring Shower
	fps  int

	mu         sync.Mutex
	scene      Scene
	sceneStart time.Time
	brightness float64
	sceneDone  bool
	doneColors []RGB // the last frame of a finished scene, without brightness

	started atomic.Bool
	// lastErr is only touched by the loop goroutine: log the first write error,
	// then stay silent until it is fixed (30 errors a second is spam).
	lastErr error
}

// NewRenderer returns a ring renderer. fps <= 0 is replaced with DefaultFPS.
// The ring is any Shower implementation (the Midi fb ring or the Mini BCT3236).
func NewRenderer(ring Shower, fps int) *Renderer {
	if fps <= 0 {
		fps = DefaultFPS
	}
	return &Renderer{ring: ring, fps: fps, brightness: 1}
}

// SetScene switches the scene instantly: the next tick already draws it,
// with t = 0. nil turns the ring off (Off).
func (r *Renderer) SetScene(s Scene) {
	if s == nil {
		s = NewOffScene()
	}
	r.mu.Lock()
	r.scene = s
	r.sceneStart = time.Now()
	r.sceneDone = false
	r.doneColors = nil
	r.mu.Unlock()
}

// SetBrightness sets the 0..1 multiplier for all output (out of range is
// clamped). The usual source is AutoBrightness.
func (r *Renderer) SetBrightness(b float64) {
	if b < 0 {
		b = 0
	}
	if b > 1 {
		b = 1
	}
	r.mu.Lock()
	r.brightness = b
	r.mu.Unlock()
}

// Start starts the render goroutine; it ends when ctx is cancelled.
// Before the first SetScene the ring is dark (Off). A second Start before ctx is cancelled is
// an error; after cancellation the renderer can be started again.
func (r *Renderer) Start(ctx context.Context) error {
	if r.ring == nil {
		return errors.New("leds: NewRenderer(nil): the renderer needs a ring")
	}
	if !r.started.CompareAndSwap(false, true) {
		return errors.New("leds: renderer already started")
	}
	r.mu.Lock()
	if r.scene == nil {
		r.scene = NewOffScene()
	}
	r.sceneStart = time.Now() // the scene's t counts from the renderer start
	r.mu.Unlock()
	go r.loop(ctx)
	return nil
}

func (r *Renderer) loop(ctx context.Context) {
	defer r.started.Store(false)
	ticker := time.NewTicker(time.Second / time.Duration(r.fps))
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.tick()
		}
	}
}

// tick is one frame: ask the scene (or take the last frame of a finished one),
// multiply by brightness, write. The scene's frame is not mutated: doneColors
// is kept unscaled, otherwise brightness would be applied to it twice.
func (r *Renderer) tick() {
	r.mu.Lock()
	var raw []RGB
	if r.sceneDone {
		raw = r.doneColors
	} else {
		var done bool
		raw, done = r.scene.Frame(time.Since(r.sceneStart))
		if done {
			r.sceneDone = true
			r.doneColors = raw
		}
	}
	b := r.brightness
	r.mu.Unlock()

	out := make([]RGB, len(raw))
	for i, c := range raw {
		out[i] = c.Scale(b)
	}
	if err := r.ring.Show(out); err != nil {
		if r.lastErr == nil {
			log.Printf("leds: failed to write ring frame: %v (further errors suppressed until recovery)", err)
		}
		r.lastErr = err
		return
	}
	r.lastErr = nil
}
