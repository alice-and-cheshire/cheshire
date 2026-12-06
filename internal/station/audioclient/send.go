// send.go: commands going down. The queue does not block: the hub and the buttons must not wait for
// audiod, and an overflow means it is not reading, so losing frames does no harm.
package audioclient

import (
	"context"
	"fmt"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/logging"
)

func (c *Client) send(m *devicev1.ToAudio) error {
	if c.log.Enabled(context.Background(), logging.LevelTrace) {
		var bytes int
		if f, ok := m.Msg.(*devicev1.ToAudio_Frame); ok {
			bytes = len(f.Frame.Data)
		}
		c.log.Log(context.Background(), logging.LevelTrace, "→audiod", "kind", fmt.Sprintf("%T", m.Msg), "bytes", bytes)
	}
	select {
	case c.sendCh <- m:
		return nil
	default: // overflow = audiod is dead, losing frames does no harm
		c.log.Warn("→audiod: queue full, message dropped", "kind", fmt.Sprintf("%T", m.Msg))
		return ErrQueueFull
	}
}

// Play announces a downstream stream. An error means audiod will not get it: the hub learns that
// from Result and does not wait for the end of playback.
func (c *Client) Play(p *stationv1.PlayStream) error {
	if !c.Connected() {
		return ErrNotConnected
	}
	return c.send(&devicev1.ToAudio{Msg: &devicev1.ToAudio_Play{Play: p}})
}

// Frame is a frame of the downstream stream.
func (c *Client) Frame(f *stationv1.AudioFrame) {
	_ = c.send(&devicev1.ToAudio{Msg: &devicev1.ToAudio_Frame{Frame: f}})
}

// Stop removes a stream (stream_id 0 means all streams of the channel).
func (c *Client) Stop(s *stationv1.StopStream) {
	_ = c.send(&devicev1.ToAudio{Msg: &devicev1.ToAudio_Stop{Stop: s}})
}

// Listen opens the microphone without a wake word. cheshired picks the turn and stream IDs
// (internal/station/turnid).
func (c *Client) Listen(turnID, streamID uint32, reason stationv1.ListenReason, windowMs uint32) {
	_ = c.send(&devicev1.ToAudio{Msg: &devicev1.ToAudio_Listen{Listen: &devicev1.Listen{
		TurnId: turnID, StreamId: streamID, Reason: reason, WindowMs: windowMs,
	}}})
}

// StopListening closes the turn.
func (c *Client) StopListening(turnID uint32, reason stationv1.EndReason) {
	_ = c.send(&devicev1.ToAudio{Msg: &devicev1.ToAudio_StopListening{StopListening: &devicev1.StopListening{
		TurnId: turnID, Reason: reason,
	}}})
}

// SetVolume sets the absolute level 0..100.
func (c *Client) SetVolume(level uint32) {
	_ = c.send(&devicev1.ToAudio{Msg: &devicev1.ToAudio_Volume{Volume: &devicev1.Volume{Level: level}}})
}

// VolumeDelta is a volume step: audiod computes the level (the source of truth),
// cheshired keeps no shadow copy.
func (c *Client) VolumeDelta(delta int32) {
	_ = c.send(&devicev1.ToAudio{Msg: &devicev1.ToAudio_Volume{Volume: &devicev1.Volume{Delta: delta}}})
}

// SetMute turns the microphone on or off.
func (c *Client) SetMute(muted bool) {
	_ = c.send(&devicev1.ToAudio{Msg: &devicev1.ToAudio_Mute{Mute: &devicev1.Mute{Muted: muted}}})
}

// Configure is the hub's configuration in audiod's terms.
func (c *Client) Configure(cfg *stationv1.StationConfig) {
	d := &devicev1.AudioConfig{
		WakeEngine: devicev1.WakeEngine_WAKE_ENGINE_YANDEX_SPOTTER,
		VqeEngine:  devicev1.VqeEngine_VQE_ENGINE_YANDEX,
	}
	if cfg.MaxUtterance != nil {
		d.MaxUtteranceMs = uint32(cfg.MaxUtterance.AsDuration().Milliseconds())
	}
	_ = c.send(&devicev1.ToAudio{Msg: &devicev1.ToAudio_Config{Config: d}})
}
