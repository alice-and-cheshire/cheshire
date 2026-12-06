// pump.go — the PCM pump: 48 kHz stereo S16LE from the FIFO → the speaker. Two goroutines: the
// reader ALWAYS drains the FIFO at real-time pace (pulse and soloist never block, even if the
// speaker died; otherwise the FIFO overflows and brings the whole chain down), and the loop sends.
// While one send is in flight, the loop takes no new frames: they wait in a queue of ~3 s, and
// network jitter does not cut the sound. Only when that is full too does the reader drop new ones.
//
// The stream to the speaker is a state machine (pumpState). Before, these were the flags sent,
// holdUntil and a shared seq that the warm-up goroutine incremented in parallel with the loop: after
// a reset on a stall two goroutines shared it.
package music

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

const (
	// frameBytes — 20 ms @ 48 kHz stereo S16LE. 960 samples per frame, NOT 480: half a frame is half
	// the real-time feed, "slow sound with crackling" (2026-10-27).
	frameBytes = 960 * 2 * 2
	frameTime  = 20 * time.Millisecond
	queueLen   = 150 // ~3 s of cushioning
	// primeFrames — the warm-up: 15 frames (300 ms) before PlayStream. Without it the speaker mixer's
	// ring lives at zero and breaks on any delivery jitter (2026-10-27); 25 frames lagged noticeably
	// behind the Spotify app.
	primeFrames = 15
	// idleReset — a music pause: the speaker takes the stream down after stuckAfter=15 s without
	// data, and frames into a taken-down stream would end in ErrUnknownStream. No frames for longer
	// means the next one opens a new stream.
	idleReset = 17 * time.Second
	// stallReset — a stuck send: TCP to the speaker can stall without errors (backpressure,
	// 2026-10-27: 450 frames read in 9 s, 0 sent). Longer means the stream is dead.
	stallReset = 3 * time.Second
	// holdAfterKick — after the stop word Soloist's pause takes ~300 ms to arrive, the FIFO still
	// flows, and the warm-up could open a NEW stream ("stop twice", 2026-10-27).
	holdAfterKick = 2 * time.Second
	// maxSendFails — the third error in a row: the session's write side is broken (a short write
	// does not heal), the session is killed and the speaker reconnects.
	maxSendFails = 3
	// cmdPlayMedia — the id of music's PlayStream command (echoed in CommandResult).
	cmdPlayMedia = 10
)

var errSendBroken = errors.New("music: station write keeps failing")

// pumpState — what is going on with the stream on the speaker.
type pumpState int

const (
	// statePrime — no stream: collecting the warm-up; a full warm-up opens the stream.
	statePrime pumpState = iota
	// stateHold — the speaker turned the stream off with the stop word: frames go to waste until holdUntil.
	stateHold
	// stateSent — the stream is open, frames are flowing.
	stateSent
)

func (s pumpState) String() string {
	return [...]string{"prime", "hold", "sent"}[s]
}

// pump — the state of one pump; only the run loop touches the fields. A station's bundle plays into
// its station, a personal one wherever the last request directed it (target).
type pump struct {
	s     *Spotify
	key   bundleKey
	name  string
	stats *streamStats

	state    pumpState
	streamID uint32
	// station — the station of the open stream (state sent).
	station   string
	seq       uint32 // the next seq of the current stream; from zero in each new one
	prime     [][]byte
	holdUntil time.Time
	lastFrame time.Time
	pending   chan error // the send in flight (nil — free)
	sentAt    time.Time  // when pending went out
	fails     int

	// now — the clock; a field for the tests.
	now func() time.Time
	// readN, sentN, sentNs — the pace for the log: the reader and the send goroutines write from their own threads.
	readN, sentN, sentNs atomic.Int64
	statLast             time.Time
}

func newPump(s *Spotify, key bundleKey, name string) *pump {
	return &pump{s: s, key: key, name: name, stats: s.stats(key), now: time.Now, statLast: time.Now()}
}

// target — where the bundle plays now; "" — nowhere (a personal bundle without a request).
func (p *pump) target() string {
	if !p.key.personal() {
		return p.key.station
	}
	return p.s.route(p.key.account)
}

// run — the reader and the loop until the FIFO's EOF or ctx is cancelled.
func (p *pump) run(ctx context.Context, r io.Reader) {
	frames := make(chan []byte, queueLen)
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		p.read(ctx, r, frames)
	}()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	kick := p.s.kickCh(p.key)
	p.lastFrame = p.now()
	for {
		p.logRate()
		// While a send is in flight, frames are left out of the select: the reader keeps filling the
		// queue (~3 s) rather than dropping frames on every network jerk.
		var incoming <-chan []byte
		if p.pending == nil {
			incoming = frames
		}
		select {
		case <-ctx.Done():
			return
		case <-readerDone:
			return // the FIFO closed (pulse died): spawn will rebuild the bundle
		case <-tick.C:
			p.onTick(ctx)
		case <-kick:
			p.onKick(ctx)
			drain(frames)
		case err := <-p.pending:
			p.onResult(ctx, err)
		case f := <-incoming:
			p.onFrame(ctx, f)
		}
	}
}

// read — the FIFO into the queue at real-time pace. The pipe-sink has NO clock: with a fast reader
// it drains the FIFO at 1.1 GB/s, emptying soloist in milliseconds. We read no faster than 20 ms
// per frame: the FIFO (64 kB = 340 ms) fills up, pulse blocks, soloist holds back its feed. The
// ticks are absolute (next += 20 ms): "20 ms + the loop's ε" drifts ~0.5% slower than the speaker.
// If we fell behind (a track pause), we do not catch up: it is a live stream, and catching up pulled
// soloist's buffer out in a burst ("it ran at a huge speed", 2026-10-27).
func (p *pump) read(ctx context.Context, r io.Reader, frames chan<- []byte) {
	var buf [frameBytes]byte
	var dropped uint64
	lastDrop := time.Now()
	var next time.Time
	for {
		if ctx.Err() != nil {
			return
		}
		if now := time.Now(); now.Before(next) {
			select {
			case <-ctx.Done():
				return
			case <-time.After(next.Sub(now)):
			}
			continue
		} else if next.IsZero() || now.Sub(next) > frameTime {
			next = now
		}
		if _, err := io.ReadFull(r, buf[:]); err != nil {
			if ctx.Err() == nil {
				p.s.log.Info("spotify: end of PCM", "station", p.name, "err", err.Error())
			}
			return
		}
		next = next.Add(frameTime)
		p.readN.Add(1)
		p.s.metrics.Spotify().AddSpotifyFrames(ctx, p.name, "read", 1)
		select {
		case frames <- append([]byte(nil), buf[:]...):
		default:
			// the speaker is not taking frames: skip the frame; better to swallow some sound than to
			// freeze pulse/soloist and bring the whole bundle down
			dropped++
			p.stats.dropped.Add(1)
			p.s.metrics.Spotify().AddSpotifyFrames(ctx, p.name, "dropped", 1)
			if time.Since(lastDrop) >= 10*time.Second {
				p.s.log.Warn("spotify: station is behind, dropping frames", "station", p.name, "dropped", dropped)
				lastDrop = time.Now()
			}
		}
	}
}

// reset — there is no stream on the speaker any more: the next full warm-up opens a new one.
func (p *pump) reset(ctx context.Context, reason string) {
	p.state = statePrime
	p.prime = nil
	p.stats.restarts.Add(1)
	p.s.metrics.Spotify().AddSpotifyRestart(ctx, p.name, reason)
}

// onTick — once a second: an idle or stuck send.
func (p *pump) onTick(ctx context.Context) {
	now := p.now()
	if p.state == stateSent && p.pending == nil && now.Sub(p.lastFrame) > idleReset {
		p.reset(ctx, "idle")
		p.s.log.Info("spotify: stream idle longer than stuckAfter, restart on resume", "station", p.name)
	}
	if p.pending != nil && now.Sub(p.sentAt) > stallReset {
		// The goroutine finishes by itself on the session's error; its result goes to its own channel, bypassing us.
		p.pending = nil
		p.reset(ctx, "stalled")
		p.s.log.Warn("spotify: send stalled, stream is dead, restart when possible", "station", p.name)
	}
}

// onKick — the speaker turned MEDIA off (the stop word): the stream is dead, the start is frozen.
func (p *pump) onKick(ctx context.Context) {
	if p.state != stateSent {
		return
	}
	p.reset(ctx, "kick")
	p.state = stateHold
	p.holdUntil = p.now().Add(holdAfterKick)
	p.s.log.Info("spotify: MEDIA killed by station, stream reset, start held", "station", p.name, "hold", holdAfterKick.String())
}

// onResult — the send in flight finished.
func (p *pump) onResult(ctx context.Context, err error) {
	p.pending = nil
	if err == nil {
		p.fails = 0
		return
	}
	if ctx.Err() != nil {
		return
	}
	// The session died, but it is not the end: the speaker comes back with another session, and PlayStream goes out again.
	p.fails++
	p.s.log.Warn("spotify: frame not sent, waiting for station", "station", p.name, "err", err.Error())
	if p.state == stateSent {
		p.reset(ctx, "send_error")
	}
	if p.fails >= maxSendFails {
		if st := p.s.stations.Online(p.station); st != nil {
			p.s.log.Warn("spotify: session is faulty, killing it, station will reconnect",
				"station", p.name, "errors", p.fails)
			st.Kill(errSendBroken)
		}
		p.fails = 0
	}
}

// onFrame — a frame from the queue.
func (p *pump) onFrame(ctx context.Context, f []byte) {
	now := p.now()
	p.lastFrame = now
	p.stats.lastAudio.Store(now.UnixNano())
	station := p.target()
	if p.state == stateSent && station != p.station {
		p.yield(ctx, "moved") // the personal bundle was asked for in another room
	}
	if station == "" {
		p.prime = nil
		return
	}
	// The station is busy with another account's music: this sound is not for it.
	if !p.s.claim(station, p.key.account, now) {
		if p.state == stateSent {
			p.yield(ctx, "taken")
		}
		p.prime = nil
		return
	}
	switch p.state {
	case stateHold:
		if now.Before(p.holdUntil) {
			return
		}
		p.state = statePrime
		fallthrough
	case statePrime:
		// The last needed frame both lands in the batch and triggers the send.
		p.prime = append(p.prime, f)
		if len(p.prime) < primeFrames {
			return
		}
		st := p.s.stations.Online(station)
		if st == nil {
			// the warm-up is full, waiting for the speaker: keep the freshest primeFrames frames
			p.prime = p.prime[len(p.prime)-primeFrames+1:]
			return
		}
		p.start(ctx, station, st)
	case stateSent:
		st := p.s.stations.Online(station)
		if st == nil {
			p.reset(ctx, "offline")
			return
		}
		p.dispatch(ctx, st, []*stationv1.Downlink{p.audio(f)}, true)
	}
}

// start — PlayStream + the warm-up batch in one send. A new streamID: the speaker's watchdog takes the
// old stream down, a duplicate is impossible. seq starts at zero, the loop hands out the numbers.
func (p *pump) start(ctx context.Context, station string, st Station) {
	p.streamID = newStreamID()
	p.seq = 0
	p.station = station
	p.s.setMediaStream(station, p.streamID, p.key)
	msgs := []*stationv1.Downlink{{Msg: &stationv1.Downlink_Command{Command: &stationv1.Command{
		CommandId: cmdPlayMedia,
		Kind: &stationv1.Command_Play{Play: &stationv1.PlayStream{
			StreamId: p.streamID,
			Format:   &stationv1.Format{Codec: stationv1.Codec_CODEC_PCM_S16LE, SampleRate: 48000, Channels: 2, FrameMs: 20},
			Channel:  stationv1.Channel_CHANNEL_MEDIA,
		}},
	}}}}
	for _, fr := range p.prime {
		msgs = append(msgs, p.audio(fr))
	}
	p.s.log.Info("spotify: stream started", "station", p.name, "prime_frames", len(p.prime))
	p.prime = nil
	p.state = stateSent
	p.dispatch(ctx, st, msgs, false)
}

// yield — the stream on the station is no longer ours (another account or another room): close it
// on the speaker at once rather than through its watchdog (15 s without data), and collect the warm-up again.
func (p *pump) yield(ctx context.Context, reason string) {
	if p.state != stateSent {
		return
	}
	station, id := p.station, p.streamID
	p.reset(ctx, reason)
	p.s.dropMediaStream(station, id)
	p.s.log.Info("spotify: stream handed over", "device", p.name, "station", p.s.DeviceName(station), "reason", reason)
	if st := p.s.stations.Online(station); st != nil {
		p.dispatch(ctx, st, []*stationv1.Downlink{{Msg: &stationv1.Downlink_Command{Command: &stationv1.Command{
			Kind: &stationv1.Command_Stop{Stop: &stationv1.StopStream{StreamId: id}},
		}}}}, false)
	}
}

// audio — a frame of the current stream with the next seq.
func (p *pump) audio(f []byte) *stationv1.Downlink {
	seq := p.seq
	p.seq++
	return &stationv1.Downlink{Msg: &stationv1.Downlink_Audio{Audio: &stationv1.AudioFrame{
		StreamId: p.streamID, Seq: seq, Data: f,
	}}}
}

// dispatch — a send past the loop: an inline send would block it on a stuck speaker. Only frames
// that actually went out count as sent.
func (p *pump) dispatch(ctx context.Context, st Station, msgs []*stationv1.Downlink, timed bool) {
	done := make(chan error, 1)
	p.pending = done
	p.sentAt = p.now()
	go func() {
		var err error
		for _, m := range msgs {
			t0 := time.Now()
			if err = st.Send(m); err != nil {
				break
			}
			if m.GetAudio() == nil {
				continue
			}
			elapsed := time.Since(t0)
			p.sentN.Add(1)
			p.sentNs.Add(int64(elapsed))
			p.stats.sent.Add(1)
			p.s.metrics.Spotify().AddSpotifyFrames(ctx, p.name, "sent", 1)
			if timed {
				p.s.metrics.Spotify().RecordSpotifySend(ctx, p.name, elapsed)
			}
		}
		done <- err
	}()
}

// logRate — the pace once every ~10 s: real time = 50 frames/s; a sender below the reader means the
// speaker will starve. In silence there is nothing to write.
func (p *pump) logRate() {
	el := time.Since(p.statLast).Seconds()
	if el < 9 {
		return
	}
	rN, sN, ns := p.readN.Swap(0), p.sentN.Swap(0), p.sentNs.Swap(0)
	p.statLast = time.Now()
	if rN == 0 && sN == 0 {
		return
	}
	avg := time.Duration(0)
	if sN > 0 {
		avg = time.Duration(ns / sN)
	}
	p.s.log.Debug("spotify: rate", "station", p.name, "read", rN, "sent", sN, "send", avg.String(), "seconds", int(el))
}

func drain(ch <-chan []byte) {
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

func newStreamID() uint32 { return uint32(3000 + time.Now().UnixMilli()%10000) }
