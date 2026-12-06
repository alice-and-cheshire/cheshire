package alarm

import (
	"context"
	"log/slog"
	"sync"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/station/ringtone"
)

// Output is where the ring's sound goes: audiod (audioclient.Client). Methods are called under
// the controller's lock, so they must not block or call back into the controller
// (the audioclient queue works that way).
type Output interface {
	Play(*stationv1.PlayStream) error
	Frame(*stationv1.AudioFrame)
	Stop(*stationv1.StopStream)
}

// Config holds the controller's dependencies and settings; zeros mean the defaults.
type Config struct {
	Out Output
	// NextStream returns a new stream_id for the ring: each announcement gets its own, so the end
	// of an old stream is not taken for the end of the new one.
	NextStream func() uint32
	// OnStopped: the ring ended (stopped, snoozed, hit the ceiling, replaced by
	// another). Called without the controller's lock: it may call the controller's methods.
	OnStopped func(Ring, Outcome)
	Log       *slog.Logger

	Envelope Envelope
	// DuckGain is how many times quieter the ring is while the speaker listens or talks: the hub
	// may say the timer's label over it, a person may say «Алиса, отложи» ("Alice, snooze").
	DuckGain float64
	// Lead is how far ahead of real time the sound is sent: headroom against
	// hiccups, and also the delay with which ducking is heard.
	Lead time.Duration
	// FrameDur is the frame length and the tick of Run.
	FrameDur time.Duration
	// Cap is the duration ceiling by kind; nil means CapFor.
	Cap func(kind string) time.Duration
}

// Defaults.
const (
	defaultDuckGain  = 0.12
	defaultLead      = 240 * time.Millisecond
	defaultFrameDur  = 40 * time.Millisecond
	reannounceEvery  = time.Second
	streamOpenSilent = 80 * time.Millisecond // audiod's output opens from zero: do not lose the beginning
	// stallSkip: when further behind than this (the process was stalled), the sound for the missed time is not
	// caught up in a burst, it starts from "now".
	stallSkip = time.Second
)

var alertFormat = &stationv1.Format{Codec: stationv1.Codec_CODEC_PCM_S16LE, SampleRate: ringtone.Rate, Channels: 1}

// Controller handles one ring at a time. Goroutine-safe: firings come from
// timer goroutines, stops from the buttons, audiod and the hub.
type Controller struct {
	cfg Config

	mu     sync.Mutex
	cur    *ringing
	ducked bool
}

// ringing is the state of the current ring and its stream in audiod.
type ringing struct {
	Ring
	loop *ringtone.Loop
	cap  time.Duration

	stream    uint32
	announced bool
	triedAt   time.Time // last attempt to announce the stream
	openedAt  time.Time // when the stream was announced: what was sent counts from it
	sent      int       // samples sent to the stream
	seq       uint32
	gain      float64 // volume of the last frame: the next one starts from it
}

// New returns a controller with no ring.
func New(cfg Config) *Controller {
	if cfg.Envelope == (Envelope{}) {
		cfg.Envelope = DefaultEnvelope
	}
	if cfg.DuckGain <= 0 {
		cfg.DuckGain = defaultDuckGain
	}
	if cfg.Lead <= 0 {
		cfg.Lead = defaultLead
	}
	if cfg.FrameDur <= 0 {
		cfg.FrameDur = defaultFrameDur
	}
	if cfg.Cap == nil {
		cfg.Cap = CapFor
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	if cfg.NextStream == nil {
		var n uint32
		cfg.NextStream = func() uint32 { n++; return n }
	}
	return &Controller{cfg: cfg}
}

// Start rings r from the moment now. A ring in progress gives way to the new one: two rings at once
// cannot be told apart by ear, and a person wants to stop both with one "stop".
func (c *Controller) Start(r Ring, now time.Time) {
	if r.Started.IsZero() {
		r.Started = now
	}
	c.mu.Lock()
	prev := c.detach()
	c.cur = &ringing{Ring: r, loop: ringtone.NewLoop(ringtone.ForKind(r.Rec.Kind)), cap: c.cfg.Cap(r.Rec.Kind)}
	c.cfg.Log.Info("alarm: ringing", "id", r.Rec.ID, "kind", r.Rec.Kind, "snoozed", r.Snoozed, "cap", c.cur.cap)
	c.pumpLocked(now)
	c.mu.Unlock()
	if prev != nil {
		c.finished(prev.Ring, Outcome{By: ByTimeout})
	}
}

// Stop stops ring id ("" means the one ringing). false if it is not ringing.
func (c *Controller) Stop(id string, by By) bool {
	return c.end(id, Outcome{By: by})
}

// Snooze postpones ring id ("" means the current one) by d (0 means DefaultSnooze).
func (c *Controller) Snooze(id string, by By, d time.Duration) bool {
	if d <= 0 {
		d = DefaultSnooze
	}
	return c.end(id, Outcome{By: by, Snooze: d})
}

func (c *Controller) end(id string, o Outcome) bool {
	c.mu.Lock()
	if c.cur == nil || (id != "" && c.cur.Rec.ID != id) {
		c.mu.Unlock()
		return false
	}
	r := c.detach()
	c.mu.Unlock()
	c.finished(r.Ring, o)
	return true
}

// detach removes the current ring and its stream; under the lock.
func (c *Controller) detach() *ringing {
	r := c.cur
	if r == nil {
		return nil
	}
	c.cur = nil
	if r.announced {
		c.cfg.Out.Stop(&stationv1.StopStream{StreamId: r.stream, Channel: stationv1.Channel_CHANNEL_ALERT})
	}
	return r
}

func (c *Controller) finished(r Ring, o Outcome) {
	c.cfg.Log.Info("alarm: stopped", "id", r.Rec.ID, "kind", r.Rec.Kind, "by", string(o.By), "snooze", o.Snooze)
	if c.cfg.OnStopped != nil {
		c.cfg.OnStopped(r, o)
	}
}

// Current is what is ringing now.
func (c *Controller) Current() (Ring, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cur == nil {
		return Ring{}, false
	}
	return c.cur.Ring, true
}

// Ringing reports whether anything is ringing.
func (c *Controller) Ringing() bool {
	_, ok := c.Current()
	return ok
}

// SetDucked ducks the ring (the speaker listens or talks) or restores the volume.
func (c *Controller) SetDucked(on bool) {
	c.mu.Lock()
	c.ducked = on
	c.mu.Unlock()
}

// Reconnected: audiod reconnected: it no longer has the old stream, so the ring
// is announced again with a new stream.
func (c *Controller) Reconnected() {
	c.mu.Lock()
	if c.cur != nil {
		c.cur.announced, c.cur.triedAt = false, time.Time{}
	}
	c.mu.Unlock()
}

// StreamFinished: audiod reported the end of stream. A stream removed by someone else
// (the hub's StopStream on the channel, or "stop everything" from HA) means the hub stopped the ring;
// one removed by the watchdog for lack of data means re-announcing. true means a ring stream (current or
// former), there is no need to report it to the hub.
func (c *Controller) StreamFinished(stream uint32, interrupted, starved bool) bool {
	c.mu.Lock()
	r := c.cur
	if r == nil || !r.announced || r.stream != stream {
		c.mu.Unlock()
		return false
	}
	if starved || !interrupted {
		r.announced, r.triedAt = false, time.Time{}
		c.mu.Unlock()
		return true
	}
	c.cur = nil // the stream is already gone: no StopStream of our own needed
	c.mu.Unlock()
	c.finished(r.Ring, Outcome{By: ByHub})
	return true
}

// Run ticks the ring until ctx is cancelled: frames and the ceiling by the system clock.
func (c *Controller) Run(ctx context.Context) {
	t := time.NewTicker(c.cfg.FrameDur)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			c.Pump(now)
		}
	}
}

// Pump sends sound up to now+Lead and checks the ceiling.
func (c *Controller) Pump(now time.Time) {
	c.mu.Lock()
	r := c.cur
	if r != nil && now.Sub(r.Started) >= r.cap {
		c.detach()
		c.mu.Unlock()
		c.finished(r.Ring, Outcome{By: ByTimeout})
		return
	}
	c.pumpLocked(now)
	c.mu.Unlock()
}

func (c *Controller) pumpLocked(now time.Time) {
	r := c.cur
	if r == nil {
		return
	}
	if !r.announced && !c.announce(r, now) {
		return
	}
	rate := time.Duration(ringtone.Rate)
	target := int((now.Sub(r.openedAt) + c.cfg.Lead) * rate / time.Second)
	if behind := target - r.sent; behind > int((c.cfg.Lead+stallSkip)*rate/time.Second) {
		r.sent = target - int(c.cfg.Lead*rate/time.Second)
	}
	frame := int(c.cfg.FrameDur * rate / time.Second)
	for r.sent < target {
		// the volume is for the moment the frame will sound
		plays := r.openedAt.Add(time.Duration(r.sent+frame) * time.Second / rate)
		gain := c.cfg.Envelope.Gain(plays.Sub(r.Started))
		if c.ducked {
			gain *= c.cfg.DuckGain
		}
		pcm := make([]int16, frame)
		r.loop.Read(pcm, r.gain, gain)
		r.gain = gain
		c.send(r, pcm)
		r.sent += frame
	}
}

// announce announces the ring's stream; false if audiod did not accept it, retried at most
// once a second.
func (c *Controller) announce(r *ringing, now time.Time) bool {
	if !r.triedAt.IsZero() && now.Sub(r.triedAt) < reannounceEvery {
		return false
	}
	r.triedAt = now
	stream := c.cfg.NextStream()
	if err := c.cfg.Out.Play(&stationv1.PlayStream{StreamId: stream, Format: alertFormat, Channel: stationv1.Channel_CHANNEL_ALERT}); err != nil {
		c.cfg.Log.Warn("alarm: audiod did not take the ring stream, retrying", "err", err)
		return false
	}
	r.stream, r.announced, r.openedAt, r.seq = stream, true, now, 0
	silent := int(streamOpenSilent * time.Duration(ringtone.Rate) / time.Second)
	c.send(r, make([]int16, silent))
	r.sent = 0 // the opening silence is on top of the schedule, it only shifts the sound
	if r.gain == 0 {
		r.gain = c.cfg.Envelope.Gain(now.Sub(r.Started))
	}
	return true
}

func (c *Controller) send(r *ringing, pcm []int16) {
	c.cfg.Out.Frame(&stationv1.AudioFrame{StreamId: r.stream, Seq: r.seq, Data: ringtone.Bytes(pcm)})
	r.seq++
}
