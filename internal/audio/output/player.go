// Package output is the station's sound output: streams from the hub (TTS, earcon, media)
// → the priority mixer → ALSA "speakers" (plug → softvol → dmix → hw:0,0;
// only this path feeds the AEC loop, hardware.md).
//
// The package is split by reasons to change: streams.go is the stream registry and when
// to report streams finished; decode.go is the pure formats (S16LE, 24→48 kHz,
// Opus behind an interface); device.go is the life of the ALSA device (lazy open,
// close when idle, Mini hold-open) and the output thread; volume.go is the volume and
// keeping it between runs. Hardware and libopus are behind interfaces, everything
// is tested with fakes.
package output

import (
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/mixer"
	"github.com/alice-and-cheshire/cheshire/internal/audio/spectrum"
)

const (
	// Output format: 48 kHz stereo. MEDIA is Opus 48 kHz stereo
	// (Spotify, docs/spotify.md), TTS/earcon is PCM 24 kHz mono,
	// upscaled in Frame (sample → both channels ×2). The mixer has one format.
	Rate      = 48000
	Channels  = 2
	FrameSize = Rate / 50 // 20 ms = 960 @ 48 kHz

	// LiveStream is the permanent TTS channel: created at start, lives forever.
	// The hub writes to it whenever it wants (the "the stream always exists" architecture),
	// no announce needed. An EOS frame closes a phrase but not the stream; StopStream
	// with this id resets the buffer (barge-in/cancel), the stream stays.
	LiveStream = 1000

	// StuckAfter is how long a stream may live without data before the watchdog
	// removes it: the hub cut TTS off midway and never sent last, the mixer holds the output,
	// and the tts blocker mutes the spotter (happened live 2026-10-25).
	StuckAfter = 15 * time.Second

	idleCloseDelay = time.Second
)

// Writer is the real output (alsa.Playback on the station).
type Writer interface {
	Write(pcm []int16) error
	Close() error
}

// Opener opens the output lazily.
type Opener interface {
	Open() (Writer, error)
}

// underrunCounter is optional for a Writer: how many times ALSA reported a
// buffer underrun (-EPIPE), a stutter that is otherwise only audible.
type underrunCounter interface{ Underruns() uint64 }

// Options are the Player's dependencies. Zero Now/VolumeFile mean the real clock and
// volume without persistence.
type Options struct {
	Log    *slog.Logger
	Opener Opener
	// NewDecoder is the factory of MEDIA Opus decoders; nil means Opus is unavailable,
	// and such streams are rejected.
	NewDecoder NewDecoder
	// HoldOpen: do not close the output when idle. On the Mini, opening/closing
	// any amlogic AFE stream comes with "reset all modules": the PDM capture
	// is re-issued and randomly falls into the BAD phase (microphones ×10
	// quieter, the loop carrier dead, STT hears silence;
	// docs/mini1-led-registers.md). Every answer opened/closed the output, which
	// means after every answer the station went deaf with a probability of ~50%.
	HoldOpen bool
	// Volume is where the volume is kept between runs; "" means do not keep it.
	VolumeFile string
	Now        func() time.Time
}

// Stats are the output counters since the Player was created.
type Stats struct {
	Reaped    uint64 // the watchdog removed a stream without data
	Errors    uint64 // ALSA open/write errors
	Underruns uint64 // -EPIPE on write (if the Writer can count them)
	Active    int    // streams sounding right now
}

// Player is the output of one audiod session. The Add/Frame/Stop/volume methods
// are called from the IPC thread, Run is its own thread; stream state is under mu.
type Player struct {
	log  *slog.Logger
	mix  *mixer.Mixer
	open Opener
	nd   NewDecoder
	now  func() time.Time

	holdOpen bool

	emit func(m *devicev1.FromAudio)

	// spec is the music spectrum for the light equaliser; it lives only in the output thread.
	spec    *spectrum.Analyzer
	specRun bool

	mu sync.Mutex
	// meta is what we know about live streams (for playback_finished).
	meta map[uint32]*streamMeta
	// prev is the id set of the previous cycle, to catch disappearances.
	prev map[uint32]struct{}
	// liveEOS/liveHad: end of a phrase on the live stream. PlaybackFinished
	// goes out when the buffer has played out (not at the moment of the frame). liveHad: since the last
	// phrase end or reset at least one frame has come into the live stream; only then
	// is there something to report as interrupted.
	liveEOS bool
	liveHad bool
	// liveUp is the live stream's interpolator (24 → 48 kHz); a new one on every reset.
	liveUp *upsampler

	// output thread
	w            Writer
	idleSince    time.Time
	tickN        int
	lastTick     *atomic.Int64 // for the stuck-write watchdog
	underrunBase uint64        // underruns of closed Writers

	volume atomic.Int64 // 0..100
	store  VolumeStore

	reaped, errs, underruns atomic.Uint64
}

// New returns a Player with the live TTS stream and the volume of the previous run.
func New(o Options) *Player {
	p := &Player{
		log:      o.Log,
		mix:      mixer.New(mixer.Format{SampleRate: Rate, Channels: Channels}),
		spec:     spectrum.New(Rate),
		open:     o.Opener,
		nd:       o.NewDecoder,
		now:      o.Now,
		holdOpen: o.HoldOpen,
		meta:     map[uint32]*streamMeta{},
		prev:     map[uint32]struct{}{},
		liveUp:   newUpsampler(),
		store:    VolumeStore{Path: o.VolumeFile},
		emit:     func(*devicev1.FromAudio) {},
	}
	if p.log == nil {
		p.log = slog.New(slog.DiscardHandler)
	}
	if p.now == nil {
		p.now = time.Now
	}
	// the live stream right away; an empty persistent stream neither ducks media nor
	// holds the tts blocker (see mixer)
	_ = p.mix.Add(mixer.Stream{ID: LiveStream, Channel: mixer.ChanTTS, Persistent: true})
	// the volume of the previous run (persistent: Welcome no longer
	// resets it; every hub reconnect used to bring back DefaultVolume 50,
	// "after a volume change it showed 50", 2026-10-27)
	p.volume.Store(p.store.Load())
	return p
}

// SetEmitter sets where PlaybackFinished/VolumeChanged/Levels go; set before
// the threads start (the engine owns the queue).
func (p *Player) SetEmitter(f func(m *devicev1.FromAudio)) { p.emit = f }

// SetTickCounter sets where the output thread writes the time of every tick (watchdog).
func (p *Player) SetTickCounter(c *atomic.Int64) { p.lastTick = c }

// Playing is for the tts blocker: the station itself is making sound.
func (p *Player) Playing() bool { return p.mix.Activity().Streams > 0 }

// PlayingTTS reports whether it is SPEECH specifically (the TTS channel). Music (MEDIA) does not
// count: AEC removes it from the spotter feed, and wake works during music.
func (p *Player) PlayingTTS() bool { return p.mix.Activity().Has(mixer.ChanTTS) }

// Sounding gives both flags with one look at the mixer: the audio thread asks for
// them once per tick.
func (p *Player) Sounding() (any, tts bool) {
	a := p.mix.Activity()
	return a.Streams > 0, a.Has(mixer.ChanTTS)
}

// Alerting reports whether the station's ring is sounding (the ALERT channel): during it the stop word stops the ring.
func (p *Player) Alerting() bool { return p.mix.Activity().Has(mixer.ChanAlert) }

// SetListening: a turn is active, so MEDIA (music) is ducked; the microphone
// and STT need speech on top, and AEC does not remove the track completely (2026-10-27).
func (p *Player) SetListening(on bool) { p.mix.SetListening(on) }

// Stats returns a snapshot of the counters.
func (p *Player) Stats() Stats {
	return Stats{
		Reaped:    p.reaped.Load(),
		Errors:    p.errs.Load(),
		Underruns: p.underruns.Load(),
		Active:    p.mix.Activity().Streams,
	}
}
