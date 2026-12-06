package output

import (
	"context"
	"slices"
	"time"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/mixer"
	"github.com/alice-and-cheshire/cheshire/internal/logging"
)

// Run is the output thread: it mixes 20 ms periods, opens ALSA lazily and
// closes it when idle (when idle the output is closed and dmix is free). Stopping is
// clean only (Close = drop+close); SIGKILL of a playing client jams dmix until a
// reboot (hardware.md), which is why audiod is shut down last.
func (p *Player) Run(ctx context.Context) {
	buf := make([]int16, FrameSize*Channels)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			p.closeDevice()
			return
		case <-tick.C:
		}
		p.tick(buf)
	}
}

// tick is one output period.
func (p *Player) tick(buf []int16) {
	p.tickN++
	if p.lastTick != nil {
		p.lastTick.Store(p.now().Unix())
	}
	playing := p.mix.Playing()
	p.liveTick(playing)
	p.reapStuck(p.now())
	p.trackFinished(playing)
	if len(playing) == 0 {
		p.maybeClose()
		return
	}
	if !p.ensureOpen() {
		return // the open error is logged in ensureOpen
	}
	if !p.mix.Mix(buf, FrameSize) {
		p.log.Debug("output: mixer empty, closing ALSA")
		p.maybeClose()
		return
	}
	if p.tickN%10 == 0 && p.log.Enabled(context.Background(), logging.LevelTrace) {
		var bufd int
		for _, st := range playing {
			bufd += st.BufferedFrames
		}
		p.log.Log(context.Background(), logging.LevelTrace, "output: writing", "streams", len(playing), "buffered_frames", bufd)
	}
	p.feedSpectrum(buf, playing) // before the volume: quiet music blinks the same
	Scale(buf, float64(p.volume.Load())/100.0)
	if err := p.w.Write(buf); err != nil {
		p.errs.Add(1)
		p.log.Warn("alsa write", "err", err)
	}
	p.countUnderruns()
	p.idleSince = time.Time{}
}

// feedSpectrum provides levels for the ring while music plays. They are computed from what goes to ALSA, not
// from incoming frames: the hub and the station have their own buffers, and the light would run ahead of the sound. The
// equaliser does not need speech: while the station speaks, the ring shows the answer.
func (p *Player) feedSpectrum(buf []int16, playing []mixer.PlayingStream) {
	media := slices.ContainsFunc(playing, func(s mixer.PlayingStream) bool {
		return s.Channel == int32(stationv1.Channel_CHANNEL_MEDIA)
	})
	if !media {
		if p.specRun {
			p.specRun = false
			p.spec.Reset()
		}
		return
	}
	p.specRun = true
	if bands := p.spec.Feed(buf); bands != nil {
		p.emit(&devicev1.FromAudio{Msg: &devicev1.FromAudio_Levels{Levels: &devicev1.Levels{Bands: bands}}})
	}
}

func (p *Player) ensureOpen() bool {
	if p.w != nil {
		return true
	}
	w, err := p.open.Open()
	if err != nil {
		p.errs.Add(1)
		p.log.Error("alsa: failed to open output", "err", err)
		return false
	}
	p.w = w
	p.idleSince = time.Time{}
	p.log.Info("alsa: output opened")
	return true
}

func (p *Player) maybeClose() {
	if p.w == nil {
		return
	}
	if p.holdOpen {
		// keep the output open (see Options.HoldOpen): a close = reset-all AFE =
		// a flip of the Mini PDM capture. A clean close happens only on stop.
		return
	}
	if p.idleSince.IsZero() {
		p.idleSince = p.now()
		return
	}
	if p.now().Sub(p.idleSince) > idleCloseDelay {
		p.closeDevice()
	}
}

func (p *Player) closeDevice() {
	if p.w == nil {
		return
	}
	p.countUnderruns()
	if c, ok := p.w.(underrunCounter); ok {
		p.underrunBase += c.Underruns()
	}
	if err := p.w.Close(); err != nil {
		p.log.Warn("alsa close", "err", err)
	}
	p.w = nil
}

// countUnderruns: underruns over the Player's life, closed Writers plus the current one.
func (p *Player) countUnderruns() {
	if c, ok := p.w.(underrunCounter); ok {
		p.underruns.Store(p.underrunBase + c.Underruns())
	}
}
