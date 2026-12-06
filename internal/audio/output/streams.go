package output

import (
	"fmt"
	"time"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/mixer"
)

// streamMeta is what we know about a live announced stream (for PlaybackFinished).
type streamMeta struct {
	channel     int32
	sawEOS      bool
	interrupted bool      // removed by StopStream rather than played out
	starved     bool      // removed by the watchdog: data stopped coming
	lastData    time.Time // watchdog: a stream without data for longer than StuckAfter
	format      frameFormat
}

// Add handles PlayStream from the hub (via cheshired). For the live stream it is a reset
// (a race at the seam when the hub reconnects): the buffer is cleared, the stream lives.
// Format: PCM S16LE 24 kHz mono (TTS/earcon, the default), PCM 48 kHz stereo or
// Opus 48 kHz stereo (MEDIA, Spotify, docs/spotify.md).
func (p *Player) Add(ps *stationv1.PlayStream) error {
	if ps.StreamId == LiveStream {
		p.log.Info("play: live stream, resetting buffer")
		p.resetLive()
		return nil
	}
	format, err := p.formatOf(ps.GetFormat())
	if err != nil {
		return err
	}
	// The mixer first: it rejects a repeated id, so the registry entry of a live stream with the same
	// id is not overwritten (it used to be overwritten and removed right away).
	if err := p.mix.Add(mixer.Stream{ID: ps.StreamId, Channel: int32(ps.Channel)}); err != nil {
		return err
	}
	p.mu.Lock()
	p.meta[ps.StreamId] = &streamMeta{channel: int32(ps.Channel), lastData: p.now(), format: format}
	p.mu.Unlock()
	p.log.Info("play: stream added", "stream", ps.StreamId, "channel", ps.Channel,
		"codec", ps.GetFormat().GetCodec().String())
	return nil
}

// Frame is a frame of a downstream stream. The stream format is read under the same lock
// as the data mark: both the output thread (trackFinished) and IPC
// (Add) change the registry, and reading the map without the lock crashed the process (concurrent map read/write).
func (p *Player) Frame(f *stationv1.AudioFrame) error {
	format := frameFormat{}
	p.mu.Lock()
	if m, ok := p.meta[f.StreamId]; ok {
		m.lastData = p.now()
		if f.Last {
			m.sawEOS = true
		}
		format = m.format
	}
	if f.StreamId == LiveStream {
		p.liveEOS = f.Last
		p.liveHad = true
		format.up = p.liveUp
	}
	p.mu.Unlock()

	pcm, err := format.decode(f.Data, f.Last)
	if err != nil {
		return err
	}
	if err := p.mix.Push(f.StreamId, pcm); err != nil {
		// the stream may have been removed by StopStream before the last frame
		return err
	}
	if f.Last && f.StreamId != LiveStream {
		p.mix.EndOfStream(f.StreamId)
	}
	return nil
}

// allChannels is what a StopStream without a stream and channel stops.
var allChannels = []stationv1.Channel{
	stationv1.Channel_CHANNEL_TTS, stationv1.Channel_CHANNEL_EARCON,
	stationv1.Channel_CHANNEL_MEDIA, stationv1.Channel_CHANNEL_ALERT,
}

// Stop handles the hub's StopStream. Rules:
//   - id=0 and no channel: everything that sounds (a double button press, "Stop"
//     in HA; such a command used to remove the empty channel 0, i.e. nothing);
//   - id=LiveStream: reset of the live stream;
//   - id=0, channel TTS: the live stream AND all announced speech streams (only
//     the live one used to be removed, the announced ones played out);
//   - otherwise: the stream by id or all streams of the channel.
//
// PlaybackFinished{interrupted} goes out only for what actually
// sounded or was waiting to sound: for the live stream if frames came into it since
// the end of the previous phrase, for announced ones through trackFinished.
// Returns whether there was anything to interrupt.
func (p *Player) Stop(s *stationv1.StopStream) bool {
	if s.StreamId == 0 && s.Channel == stationv1.Channel_CHANNEL_UNSPECIFIED {
		stopped := false
		for _, ch := range allChannels {
			stopped = p.stopChannel(int32(ch)) || stopped
		}
		return stopped
	}
	if s.StreamId == LiveStream {
		return p.interruptLive()
	}
	if s.StreamId != 0 {
		p.mu.Lock()
		m, ok := p.meta[s.StreamId]
		if ok {
			m.interrupted = true
		}
		p.mu.Unlock()
		return p.mix.Remove(s.StreamId) == nil && ok
	}
	return p.stopChannel(int32(s.Channel))
}

// StopSpeech: the answer was interrupted (a person's intonation over the speech): only the
// TTS channel, music keeps playing.
func (p *Player) StopSpeech() bool {
	return p.stopChannel(int32(stationv1.Channel_CHANNEL_TTS))
}

// StopSpeechAndMedia: the stop word («стоп», «хватит», «пауза») stops both the answer
// and the music, as the stock firmware does.
func (p *Player) StopSpeechAndMedia() bool {
	tts := p.StopSpeech()
	media := p.stopChannel(int32(stationv1.Channel_CHANNEL_MEDIA))
	return tts || media
}

// stopChannel removes all announced streams of a channel (and for TTS also resets
// the live stream). true means there was something.
func (p *Player) stopChannel(ch int32) bool {
	p.mu.Lock()
	marked := false
	for _, m := range p.meta {
		if m.channel == ch {
			m.interrupted = true
			marked = true
		}
	}
	p.mu.Unlock()
	if ch == mixer.ChanTTS {
		live := p.interruptLive()
		// RemoveChannel would remove the live stream too; interruptLive recreates it
		for _, id := range p.channelStreams(ch) {
			_ = p.mix.Remove(id)
		}
		return live || marked
	}
	return p.mix.RemoveChannel(ch) > 0 || marked
}

// channelStreams lists the announced streams of a channel (without the live one).
func (p *Player) channelStreams(ch int32) []uint32 {
	p.mu.Lock()
	defer p.mu.Unlock()
	var ids []uint32
	for id, m := range p.meta {
		if m.channel == ch {
			ids = append(ids, id)
		}
	}
	return ids
}

// interruptLive resets the live stream; PlaybackFinished{interrupted} only
// if there was a phrase in it.
func (p *Player) interruptLive() bool {
	p.mu.Lock()
	had := p.liveHad
	p.mu.Unlock()
	p.resetLive()
	if had {
		p.emit(&devicev1.FromAudio{Msg: &devicev1.FromAudio_PlaybackFinished{PlaybackFinished: &stationv1.PlaybackFinished{
			StreamId: LiveStream, Interrupted: true,
		}}})
	}
	return had
}

// resetLive throws away the live stream's buffer, the stream lives on (barge-in).
func (p *Player) resetLive() {
	_ = p.mix.Remove(LiveStream)
	_ = p.mix.Add(mixer.Stream{ID: LiveStream, Channel: mixer.ChanTTS, Persistent: true})
	p.mu.Lock()
	p.liveEOS = false
	p.liveHad = false
	p.liveUp = newUpsampler() // the tail of an interrupted phrase must not sound at the start of the next
	p.mu.Unlock()
}

// liveTick handles the end of a phrase on the live stream: the buffer played out → PlaybackFinished.
func (p *Player) liveTick(playing []mixer.PlayingStream) {
	p.mu.Lock()
	eos, had := p.liveEOS, p.liveHad
	p.mu.Unlock()
	if !eos || !had {
		return
	}
	for _, s := range playing {
		if s.ID == LiveStream && s.BufferedFrames > 0 {
			return // still playing out the tail
		}
	}
	p.mu.Lock()
	p.liveEOS = false
	p.liveHad = false
	p.mu.Unlock()
	p.emit(&devicev1.FromAudio{Msg: &devicev1.FromAudio_PlaybackFinished{PlaybackFinished: &stationv1.PlaybackFinished{
		StreamId: LiveStream, Interrupted: false,
	}}})
}

// reapStuck forcibly removes streams without data for longer than StuckAfter:
// otherwise the mixer keeps the output open and the tts blocker never releases the spotter.
func (p *Player) reapStuck(now time.Time) {
	p.mu.Lock()
	var reaped []uint32
	for id, m := range p.meta {
		// A stream stopped by a command is already removed: it cannot become stuck, otherwise the hub would take a person's
		// stop for a stall of the source.
		if !m.interrupted && now.Sub(m.lastData) > StuckAfter {
			m.interrupted = true
			m.starved = true
			reaped = append(reaped, id)
		}
	}
	p.mu.Unlock()
	for _, id := range reaped {
		p.log.Warn("stream stuck without data, removing it", "stream", id)
		p.reaped.Add(1)
		_ = p.mix.Remove(id) // the stream may have gone by itself between the locks
	}
}

// trackFinished sends PlaybackFinished for announced streams that disappeared.
func (p *Player) trackFinished(playing []mixer.PlayingStream) {
	now := make(map[uint32]struct{}, len(playing))
	for _, s := range playing {
		now[s.ID] = struct{}{}
	}
	p.mu.Lock()
	var finished []*devicev1.FromAudio
	for id, m := range p.meta {
		if _, alive := now[id]; alive {
			continue
		}
		if _, wasPrev := p.prev[id]; wasPrev || m.sawEOS || m.interrupted {
			finished = append(finished, &devicev1.FromAudio{Msg: &devicev1.FromAudio_PlaybackFinished{
				PlaybackFinished: &stationv1.PlaybackFinished{
					StreamId:    id,
					Interrupted: m.interrupted,
					Starved:     m.starved,
				},
			}})
			delete(p.meta, id)
		}
	}
	p.prev = now
	p.mu.Unlock()
	for _, f := range finished {
		p.emit(f)
	}
}

// formatOf says how to decode a stream's frames from its PlayStream.Format.
func (p *Player) formatOf(f *stationv1.Format) (frameFormat, error) {
	if f.GetCodec() == stationv1.Codec_CODEC_OPUS {
		if p.nd == nil {
			return frameFormat{}, fmt.Errorf("opus decoder unavailable")
		}
		if f.SampleRate != Rate || f.Channels != Channels {
			return frameFormat{}, fmt.Errorf("opus: format %d kHz/%d ch not supported (need %d/%d)",
				f.SampleRate, f.Channels, Rate, Channels)
		}
		dec, err := p.nd(Rate, Channels)
		if err != nil {
			return frameFormat{}, fmt.Errorf("opus decoder: %w", err)
		}
		return frameFormat{dec: dec}, nil
	}
	if f.GetSampleRate() == Rate && f.GetChannels() == Channels {
		// PCM 48 kHz stereo (Spotify, docs/spotify.md): straight into the mixer
		return frameFormat{pcm48: true}, nil
	}
	return frameFormat{up: newUpsampler()}, nil
}
