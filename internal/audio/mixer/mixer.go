// Package mixer is the software mixer of cheshire-audiod's audio streams (station,
// docs/design.md §4.4). Pure Go on the standard library: it builds and is
// tested everywhere, no build tag needed (§8), unlike its neighbour yevil.
//
// Streams come from the hub as Command.PlayStream (TTS phrases as 24 kHz PCM, earcons,
// media; docs/design.md §5.1) or are born locally (timers and alarms).
// A stream's channel is cheshire.station.v1.Channel (proto): ChanTTS (agent speech,
// ducks media), ChanEarcon, ChanMedia, ChanAlert (plays over everything).
// While at least one TTS or ALERT is playing, MEDIA and EARCON are ducked by the
// duck factor (DefaultDuckFactor, changed by SetDuckFactor, per stream by
// Stream.DuckTo); TTS and ALERT are never ducked. Several streams of one
// channel are simply summed.
//
// All streams share one format: interleaved int16, a whole number of
// frames. Rate and channel conversion is the job of the source/decoder; the mixer
// only sums.
//
// Each stream keeps its own ring of ~1 s of sound. Push never blocks
// for long: on overflow old data is dropped (realign), since this is
// live streaming, not file playback. The end of a stream is marked by
// EndOfStream (AudioFrame.last in the proto): once the ring has played out, the stream
// is removed by itself on the next Mix.
//
// Concurrency: Push/Add/Remove/RemoveChannel/SetVolume/SetDuckFactor/
// EndOfStream/Playing are called from the receiving goroutines (unix socket to cheshired),
// Mix from the ALSA audio thread. One mutex; the critical sections copy one
// period; Mix does not allocate on the hot path, out is reused from
// period to period (risk of GC pauses, design.md §10).
//
// A typical audiod loop:
//
//	m := mixer.New(mixer.Format{SampleRate: 24000, Channels: 1})
//	m.Add(mixer.Stream{ID: 202, Channel: mixer.ChanTTS})
//	m.Push(202, pcm)          // AudioFrame from the socket
//	m.EndOfStream(202)        // frame with last
//	// audio thread, every ALSA period:
//	if m.Mix(period, periodFrames) {
//		writeSpeakers(period)
//	} else {
//		closeSpeakers() // no active streams
//	}
package mixer

import (
	"errors"
	"sync"
)

// Stream channels are the values of cheshire.station.v1.Channel from
// proto/cheshire/station/v1/station.proto. They are repeated as numbers so that
// the package does not depend on generated code: the mixer is part of audiod, not
// of the protocol.
const (
	// ChanTTS is CHANNEL_TTS: agent speech; ducks MEDIA and EARCON.
	ChanTTS int32 = 1
	// ChanEarcon is CHANNEL_EARCON: short interface sounds;
	// ducked like media.
	ChanEarcon int32 = 2
	// ChanMedia is CHANNEL_MEDIA: music and announcements; ducked
	// during TTS and ALERT.
	ChanMedia int32 = 3
	// ChanAlert is CHANNEL_ALERT: alarms and timers; plays over
	// everything and ducks nothing itself.
	ChanAlert int32 = 4
)

// DefaultDuckFactor is how much MEDIA and EARCON are ducked while
// at least one TTS or ALERT is playing (design.md §5.1). Changed by SetDuckFactor.
const DefaultDuckFactor = 0.3

// Mixer errors.
var (
	// ErrUnknownStream: no stream with this ID (Push/Remove/SetVolume).
	ErrUnknownStream = errors.New("mixer: stream not found")
	// ErrDuplicateStream: Add with an ID already in use.
	ErrDuplicateStream = errors.New("mixer: a stream with this ID already exists")
	// ErrStreamEnded: Push after EndOfStream, no new data can come.
	ErrStreamEnded = errors.New("mixer: stream already closed by EndOfStream")
	// ErrBadFrame: the PCM length is not a multiple of the channel count (a torn frame).
	ErrBadFrame = errors.New("mixer: PCM length is not a multiple of the channel count")
)

// Format is the mixing format, shared by all streams. A frame is interleaved
// int16.
type Format struct {
	SampleRate int
	Channels   int // 1..2
}

// Stream is an active playing stream: it comes from the hub (TTS, earcon, media)
// or is a local timer alert. A zero Volume in Add means full volume
// (PlayStream carries no per-stream volume). Volume and DuckTo outside
// 0..1 are clamped; DuckTo <= 0 means the shared duck factor
// (DefaultDuckFactor / SetDuckFactor).
type Stream struct {
	ID      uint32
	Channel int32   // Chan* values (cheshire.station.v1.Channel)
	Volume  float64 // 0..1 of this stream
	DuckTo  float64 // 0..1: how much it is ducked during a simultaneous TTS/ALERT
	// Persistent: the stream lives forever and is not removed when it runs dry. The live
	// TTS channel: the hub writes to it whenever it wants (the "the stream always exists"
	// architecture, 2026-10-25). An empty persistent stream does not show up in Playing,
	// so the tts blocker does not see it.
	Persistent bool
}

// PlayingStream is a stream that has not finished (Playing). BufferedFrames is how many
// frames (samples per channel) wait in the ring.
type PlayingStream struct {
	ID             uint32
	Channel        int32
	BufferedFrames int
}

// mixStream is the internal stream state: parameters plus its own ring.
type mixStream struct {
	id         uint32
	channel    int32
	volume     float64
	duckTo     float64 // <=0 → the mixer's shared duck factor
	eos        bool    // EndOfStream: play out the ring and remove
	persistent bool    // live stream: NOT removed when it runs dry (Stream.Persistent)
	buf        []int16 // ring of len(buf) samples (~1 s)
	head       int     // index of the first data sample
	size       int     // samples in the ring, a multiple of the channel count
}

// Mixer mixes streams into one output. The zero value is not usable;
// create it with New.
type Mixer struct {
	mu      sync.Mutex
	ch      int     // channels (1..2)
	ringLen int     // samples in each stream's ring (~1 s)
	duck    float64 // shared duck factor
	// listening: a turn is active. MEDIA and EARCON are ducked as during
	// TTS so that the microphone/STT hear speech over music (VQE AEC
	// does not remove music completely: empty STT under a track, 2026-10-27;
	// the stock firmware ducks the same way).
	listening bool
	// listenDuck is the ducking depth during a turn: deeper than for TTS
	// (0.3), since whisper mangled speech through a third of the volume
	// («громкость 40» → «дробь из 40», 2026-10-27).
	listenDuck float64
	streams    []*mixStream
	byID       map[uint32]*mixStream
}

// New creates a mixer for one shared format. Each stream's ring is
// SampleRate*Channels samples (about a second). The format is normalised:
// Channels is brought into 1..2 (outside the range it becomes 1), SampleRate <= 0 is taken
// as 16000.
func New(f Format) *Mixer {
	if f.Channels < 1 || f.Channels > 2 {
		f.Channels = 1
	}
	if f.SampleRate <= 0 {
		f.SampleRate = 16000
	}
	return &Mixer{
		ch: f.Channels,
		// 30 s: the longest agent answer the prompt allows (400 characters ≈ 30 s
		// of speech). TTS on a 4090 synthesises ~4× faster than real time, so
		// the whole answer fits without a realign. Smaller rings cut off
		// the start of phrases (found 2026-10-25, after several iterations).
		ringLen:    f.SampleRate * f.Channels * 30,
		duck:       DefaultDuckFactor,
		listenDuck: 0.1,
		byID:       make(map[uint32]*mixStream),
	}
}

// Add registers a stream before the first Push. It fails only if the ID is taken
// (in the protocol the hub never reuses a stream_id, but socket races are better
// caught explicitly). A channel may repeat: streams of one channel are summed.
// A zero Volume means full volume (PlayStream in the protocol carries no per-stream
// volume); a stream can be muted from the start with SetVolume(0).
func (m *Mixer) Add(s Stream) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, dup := m.byID[s.ID]; dup {
		return ErrDuplicateStream
	}
	volume := s.Volume
	if volume <= 0 {
		volume = 1
	}
	ms := &mixStream{
		id:         s.ID,
		channel:    s.Channel,
		volume:     clampUnit(volume),
		duckTo:     clampUnit(s.DuckTo),
		persistent: s.Persistent,
		buf:        make([]int16, m.ringLen),
	}
	m.streams = append(m.streams, ms)
	m.byID[s.ID] = ms
	return nil
}

// Remove removes a stream at once; its ring is dropped (a 0 stream is silent).
// Matches StopStream with a stream_id. Fails if there is no such stream.
func (m *Mixer) Remove(id uint32) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ms := m.byID[id]
	if ms == nil {
		return ErrUnknownStream
	}
	m.removeLocked(ms)
	return nil
}

// RemoveChannel removes every stream of a channel: StopStream with a channel
// (stream_id=0 in the proto). Returns the number removed.
func (m *Mixer) RemoveChannel(ch int32) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for i := 0; i < len(m.streams); {
		if m.streams[i].channel == ch {
			m.removeLocked(m.streams[i])
			n++
			continue // the tail element moved into this slot
		}
		i++
	}
	return n
}

// SetVolume changes a stream's volume (0..1, clamped outside the range).
// Fails if there is no such stream.
func (m *Mixer) SetVolume(id uint32, v float64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ms := m.byID[id]
	if ms == nil {
		return ErrUnknownStream
	}
	ms.volume = clampUnit(v)
	return nil
}

// SetDuckFactor sets the shared duck factor: how much MEDIA and EARCON
// are ducked during a simultaneous TTS/ALERT (clamped outside 0..1).
// A per-stream Stream.DuckTo takes precedence.
// SetListening: a turn is active (the station is listening). MEDIA and EARCON
// are ducked by the duck factor as during TTS: the microphone and STT need
// speech, not music at full volume (AEC does not remove it completely,
// 2026-10-27: empty STT under a track). audiod calls it when a turn opens/
// closes.
func (m *Mixer) SetListening(on bool) {
	m.mu.Lock()
	m.listening = on
	m.mu.Unlock()
}

func (m *Mixer) SetDuckFactor(f float64) {
	m.mu.Lock()
	m.duck = clampUnit(f)
	m.mu.Unlock()
}

// EndOfStream marks a stream finished (AudioFrame.last): no new data
// will come, and further Push calls fail. When the ring has played out, Mix removes the stream
// itself. An unknown ID is silently ignored (the stream may have been removed by StopStream
// earlier).
func (m *Mixer) EndOfStream(id uint32) {
	m.mu.Lock()
	if ms := m.byID[id]; ms != nil {
		ms.eos = true
	}
	m.mu.Unlock()
}

// Push feeds a stream's PCM (int16, interleaved, a whole number of frames).
// It does not block: the ring holds ~1 s, on overflow old data is dropped
// (realign), because live streaming matters more than a perfect queue. Errors: unknown
// ID, Push after EndOfStream, length not a multiple of the channel count.
func (m *Mixer) Push(id uint32, pcm []int16) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ms := m.byID[id]
	if ms == nil {
		return ErrUnknownStream
	}
	if ms.eos {
		return ErrStreamEnded
	}
	n := len(pcm)
	if n == 0 {
		return nil
	}
	if n%m.ch != 0 {
		return ErrBadFrame
	}
	if n > len(ms.buf) {
		// Larger than the whole ring: the tail stays, the start is hopelessly
		// stale.
		pcm = pcm[n-len(ms.buf):]
		n = len(ms.buf)
	}
	if free := len(ms.buf) - ms.size; n > free {
		// Not enough room: drop the oldest data.
		drop := n - free
		ms.head = (ms.head + drop) % len(ms.buf)
		ms.size -= drop
	}
	pos := (ms.head + ms.size) % len(ms.buf)
	first := min(n, len(ms.buf)-pos)
	copy(ms.buf[pos:pos+first], pcm[:first])
	if rest := n - first; rest > 0 {
		copy(ms.buf[:rest], pcm[first:])
	}
	ms.size += n
	return nil
}

// Mix produces the next period: outputFrames frames per channel. out must
// hold outputFrames*Channels samples (the excess is left alone; if it holds
// less, as much as fits is played). All streams are summed with their
// volume and ducking, saturating at int16 (saturating add). A stream with
// less data than requested plays what it has, the rest of the period is silence;
// streams without data are simply skipped. EndOfStream streams that have played out
// are removed right here. ok=false means there are no active streams at all, and the ALSA output
// can be closed.
//
// Hot path without allocations: out is reused from period to period.
func (m *Mixer) Mix(out []int16, outputFrames int) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Cleanup: EOS streams with an empty ring are finished (audiod sees
	// them vanish from Playing and sends PlaybackFinished).
	for i := 0; i < len(m.streams); {
		if s := m.streams[i]; s.eos && s.size == 0 && !s.persistent {
			m.removeLocked(s)
			continue // the tail element moved into this slot
		}
		i++
	}
	if len(m.streams) == 0 {
		return false
	}

	frames := outputFrames
	if max := len(out) / m.ch; frames > max {
		frames = max
	}
	if frames <= 0 {
		return true
	}
	n := frames * m.ch
	for i := 0; i < n; i++ {
		out[i] = 0
	}

	// Ducking: while at least one TTS or ALERT is playing, MEDIA and EARCON
	// drop to the duck factor. TTS and ALERT are never ducked.
	// "Playing" = has data, OR a non-persistent stream with an empty ring
	// (the announce has gone out, the phrase is on its way from TTS: too early to unduck media).
	// An empty persistent stream (the live TTS channel between phrases) does NOT
	// duck the music, otherwise it would always be drowned (2026-10-25).
	// An active turn (SetListening) ducks the same way: the station is listening,
	// the microphone needs speech without music at full volume.
	ducked := m.listening
	for _, s := range m.streams {
		if s.channel == ChanTTS || s.channel == ChanAlert {
			if s.size > 0 || !s.persistent {
				ducked = true
				break
			}
		}
	}

	for _, s := range m.streams {
		gain := float32(s.volume)
		if ducked && (s.channel == ChanMedia || s.channel == ChanEarcon) {
			d := s.duckTo
			if d <= 0 {
				d = m.duck
				if m.listening {
					d = m.listenDuck // turn: deeper than for TTS
				}
			}
			gain *= float32(d)
		}
		if gain == 0 || s.size == 0 {
			continue
		}
		take := n
		if s.size < take {
			take = s.size
		}
		// The ring is read in two segments (up to the end and from the start).
		first := min(take, len(s.buf)-s.head)
		addInto(out, s.buf[s.head:s.head+first], gain)
		if rest := take - first; rest > 0 {
			addInto(out[first:], s.buf[:rest], gain)
		}
		s.head = (s.head + take) % len(s.buf)
		s.size -= take
	}
	return true
}

// Playing returns the streams that have not finished: audiod calls it for the tts blocker
// (the spotter must not listen during our own TTS, design.md §4.4) and for
// PlaybackFinished. Streams with EndOfStream and an empty ring are not included;
// the next Mix removes them.
func (m *Mixer) Playing() []PlayingStream {
	m.mu.Lock()
	defer m.mu.Unlock()
	res := make([]PlayingStream, 0, len(m.streams))
	for _, s := range m.streams {
		// an empty persistent stream is not "playing": the tts blocker on the station
		// must release the spotter between phrases based on Playing()
		if (s.eos || s.persistent) && s.size == 0 {
			continue
		}
		res = append(res, PlayingStream{
			ID:             s.id,
			Channel:        s.channel,
			BufferedFrames: s.size / m.ch,
		})
	}
	return res
}

// Activity is a summary of Playing without allocations: the audio thread asks "is
// anything playing, and is it speech" every tick, while Playing allocates a slice per call.
type Activity struct {
	Streams  int    // unfinished streams, like len(Playing())
	channels uint64 // one bit per channel (ChanTTS…), channels > 63 are not told apart
}

// Has reports whether a stream of channel ch is playing.
func (a Activity) Has(ch int32) bool {
	return ch >= 0 && ch < 64 && a.channels&(1<<uint(ch)) != 0
}

// Activity uses the same "playing" rule as Playing.
func (m *Mixer) Activity() Activity {
	m.mu.Lock()
	defer m.mu.Unlock()
	var a Activity
	for _, s := range m.streams {
		if (s.eos || s.persistent) && s.size == 0 {
			continue
		}
		a.Streams++
		if s.channel >= 0 && s.channel < 64 {
			a.channels |= 1 << uint(s.channel)
		}
	}
	return a
}

// removeLocked removes a stream (swap-delete, no allocations); call with m.mu held.
func (m *Mixer) removeLocked(ms *mixStream) {
	for i, s := range m.streams {
		if s == ms {
			last := len(m.streams) - 1
			m.streams[i] = m.streams[last]
			m.streams[last] = nil
			m.streams = m.streams[:last]
			break
		}
	}
	delete(m.byID, ms.id)
}

// addInto adds src*gain to dst with int16 saturation, rounding
// to nearest. The Mix hot path; dst and src have the same length.
func addInto(dst, src []int16, gain float32) {
	for i := range src {
		v := float32(src[i]) * gain
		if v > 0 {
			v += 0.5
		} else if v < 0 {
			v -= 0.5
		}
		d := int32(dst[i]) + int32(v)
		if d > 32767 {
			d = 32767
		} else if d < -32768 {
			d = -32768
		}
		dst[i] = int16(d)
	}
}

// clampUnit clamps a factor to 0..1.
func clampUnit(v float64) float64 {
	switch {
	case v < 0:
		return 0
	case v > 1:
		return 1
	default:
		return v
	}
}
