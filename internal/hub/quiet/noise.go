// noise.go — sleep noise: white, pink, brown. The hub generates it and sends it the same way as
// music: a MEDIA stream of 48 kHz stereo PCM in 20 ms frames at real-time pace, with a warm-up before
// PlayStream (music/pump.go). It is stopped by "stop" (StopStream for everything, the echo is this
// stream's PlaybackFinished), the sleep timer (sleep.go), new noise and the end of the session.
// Music on the station stops before the noise: two MEDIA streams on the speaker are pointless.
package quiet

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
)

const (
	noiseRate        = 48000
	noiseFrame       = noiseRate / 50 // 20 ms
	noiseFrameTime   = 20 * time.Millisecond
	noisePrimeFrames = 15              // as for music: the speaker mixer's ring does not live on zero
	noiseLevel       = 0.2             // of full scale: background, no louder than speech
	noiseFadeIn      = 2 * time.Second // a start without a click or a fright
	noiseMaxLength   = 12 * time.Hour  // the ceiling, in case someone forgets to turn it off
	cmdPlayNoise     = 11              // the echo of the noise PlayStream in CommandResult
	noiseStreamBase  = 7000            // noise stream ids: do not overlap with TTS (1000) and music (3000+)
)

var errNoiseColor = errors.New("шум: white | pink | brown") // Russian: the UI shows it verbatim

// noiseGen — a noise source of one colour (mono; the channels are two independent ones).
type noiseGen struct {
	color string
	rng   *rand.Rand
	// pink: Paul Kellet's filter; brown: a leaky integrator.
	b [7]float64
}

func newNoiseGen(color string, seed uint64) (*noiseGen, error) {
	switch color {
	case "white", "pink", "brown":
	default:
		return nil, errNoiseColor
	}
	return &noiseGen{color: color, rng: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))}, nil
}

// sample — the next sample, roughly in [-1, 1].
func (g *noiseGen) sample() float64 {
	w := g.rng.Float64()*2 - 1
	b := &g.b
	switch g.color {
	case "pink":
		b[0] = 0.99886*b[0] + w*0.0555179
		b[1] = 0.99332*b[1] + w*0.0750759
		b[2] = 0.96900*b[2] + w*0.1538520
		b[3] = 0.86650*b[3] + w*0.3104856
		b[4] = 0.55000*b[4] + w*0.5329522
		b[5] = -0.7616*b[5] - w*0.0168980
		out := b[0] + b[1] + b[2] + b[3] + b[4] + b[5] + b[6] + w*0.5362
		b[6] = w * 0.115926
		return out * 0.25 // Kellet gives ±1 at 0.11; louder, to match white by ear
	case "brown":
		b[0] = (b[0] + 0.02*w) / 1.02
		return b[0] * 8 // the same for brown
	}
	return w
}

// noisePlayer — noise playing on a station.
type noisePlayer struct {
	color    string
	streamID uint32
	cancel   context.CancelFunc
	done     chan struct{}
	// gain — the noise volume multiplier (×1000): the sleep timer fades it out too.
	gain atomic.Int64
}

// media — noise and sleep timers per station.
type media struct {
	mu    sync.Mutex
	noise map[string]*noisePlayer
	sleep map[string]*sleepTimer
	seq   uint32
}

// StartNoise — noise on station st, frames go into its session through send; the previous noise and
// music stop.
func (q *Quiet) StartNoise(ctx context.Context, st *stations.Station, send func(*stationv1.Downlink) error, color string) error {
	gen, err := newNoiseGen(color, uint64(time.Now().UnixNano()))
	if err != nil {
		return err
	}
	device := st.DeviceID
	q.StopNoise(device, true)
	// Stop the music: its PlaybackFinished pauses Soloist (OnMediaStopped).
	if err := send(&stationv1.Downlink{Msg: &stationv1.Downlink_Command{Command: &stationv1.Command{
		Kind: &stationv1.Command_Stop{Stop: &stationv1.StopStream{Channel: stationv1.Channel_CHANNEL_MEDIA}},
	}}}); err != nil {
		return err
	}
	runCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), noiseMaxLength)
	q.media.mu.Lock()
	q.media.seq++
	p := &noisePlayer{color: color, streamID: noiseStreamBase + q.media.seq%1000, cancel: cancel, done: make(chan struct{})}
	p.gain.Store(1000)
	if q.media.noise == nil {
		q.media.noise = map[string]*noisePlayer{}
	}
	q.media.noise[device] = p
	q.media.mu.Unlock()
	q.metrics.Features().AddNoise(ctx, st.Name, color)
	q.log.InfoContext(ctx, "noise started", "device", device, "color", color, "stream", p.streamID)
	go func() {
		defer close(p.done)
		defer cancel()
		err := q.pumpNoise(runCtx, send, gen, p)
		q.media.mu.Lock()
		if q.media.noise[device] == p {
			delete(q.media.noise, device)
		}
		q.media.mu.Unlock()
		q.log.Info("noise stopped", "device", device, "color", color, "err", errString(err))
	}()
	return nil
}

// pumpNoise — the warm-up and a frame on every 20 ms tick. The ticker skips ticks while send is
// stuck: the lag is not caught up in a burst, as with music.
func (q *Quiet) pumpNoise(ctx context.Context, send func(*stationv1.Downlink) error, gen *noiseGen, p *noisePlayer) error {
	start := time.Now()
	var seq uint32
	frame := func() *stationv1.Downlink {
		fade := min(1, float64(time.Since(start))/float64(noiseFadeIn))
		data := renderNoiseFrame(gen, noiseLevel*fade*float64(p.gain.Load())/1000)
		dn := &stationv1.Downlink{Msg: &stationv1.Downlink_Audio{Audio: &stationv1.AudioFrame{StreamId: p.streamID, Seq: seq, Data: data}}}
		seq++
		return dn
	}
	if err := send(&stationv1.Downlink{Msg: &stationv1.Downlink_Command{Command: &stationv1.Command{
		CommandId: cmdPlayNoise,
		Kind: &stationv1.Command_Play{Play: &stationv1.PlayStream{
			StreamId: p.streamID,
			Format:   &stationv1.Format{Codec: stationv1.Codec_CODEC_PCM_S16LE, SampleRate: noiseRate, Channels: 2, FrameMs: 20},
			Channel:  stationv1.Channel_CHANNEL_MEDIA,
		}},
	}}}); err != nil {
		return err
	}
	for range noisePrimeFrames {
		if err := send(frame()); err != nil {
			return err
		}
	}
	t := time.NewTicker(noiseFrameTime)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			if err := send(frame()); err != nil {
				return err
			}
		}
	}
}

// renderNoiseFrame — 20 ms of stereo S16LE, two independent channels.
func renderNoiseFrame(gen *noiseGen, level float64) []byte {
	out := make([]byte, noiseFrame*4)
	for i := range noiseFrame {
		for ch := range 2 {
			v := max(-1, min(1, gen.sample()*level))
			binary.LittleEndian.PutUint16(out[4*i+2*ch:], uint16(int16(v*math.MaxInt16)))
		}
	}
	return out
}

// StopNoise — stops the station's noise; tell — also take the stream down on the speaker (otherwise
// it plays out the buffer and the speaker's watchdog takes it down after 15 s of silence). false
// means no noise was playing.
func (q *Quiet) StopNoise(device string, tell bool) bool {
	q.media.mu.Lock()
	p := q.media.noise[device]
	delete(q.media.noise, device)
	q.media.mu.Unlock()
	if p == nil {
		return false
	}
	p.cancel()
	<-p.done
	if tell {
		// A station that is not connected has nothing to take down: the send would fail.
		_ = q.host.Send(device, &stationv1.Downlink{Msg: &stationv1.Downlink_Command{Command: &stationv1.Command{
			Kind: &stationv1.Command_Stop{Stop: &stationv1.StopStream{StreamId: p.streamID}},
		}}})
	}
	return true
}

// NoiseFinished — the speaker took the stream down (the stop word, StopStream): the noise is over.
func (q *Quiet) NoiseFinished(device string, streamID uint32) {
	q.media.mu.Lock()
	p := q.media.noise[device]
	q.media.mu.Unlock()
	if p != nil && p.streamID == streamID {
		go q.StopNoise(device, false)
	}
}

// NoiseColor — what noise plays on the station; "" — none.
func (q *Quiet) NoiseColor(device string) string {
	q.media.mu.Lock()
	defer q.media.mu.Unlock()
	if p := q.media.noise[device]; p != nil {
		return p.color
	}
	return ""
}

// setNoiseGain — the station's noise volume, 0..1 (the sleep timer's fade).
func (q *Quiet) setNoiseGain(device string, g float64) {
	q.media.mu.Lock()
	p := q.media.noise[device]
	q.media.mu.Unlock()
	if p != nil {
		p.gain.Store(int64(max(0, min(1, g)) * 1000))
	}
}

// errString — the error for the log; nil gives "end of stream".
func errString(err error) string {
	if err == nil {
		return "end of stream"
	}
	return err.Error()
}
