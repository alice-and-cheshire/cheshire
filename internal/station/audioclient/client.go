// Package audioclient is the cheshired side of the IPC with cheshire-audiod: commands go down
// (ToAudio) through a queue, events come up (FromAudio) to typed Handlers.
//
// audiod may come up after cheshired, restart or die: the client
// reconnects to the socket by itself, and whatever got queued goes to the new
// process (the hub's configuration arrives before audiod is up after boot).
// The exception is Play: the hub must see an announced stream that audiod cannot take right now
// as an error, not ok (Result used to be ok always).
package audioclient

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/logging"
	"github.com/alice-and-cheshire/cheshire/internal/station/ipc"
)

var (
	// ErrNotConnected: there is no audiod socket right now: the process is not up or is restarting.
	ErrNotConnected = errors.New("audiod not connected")
	// ErrQueueFull: the queue to audiod is full: it is alive but not reading.
	ErrQueueFull = errors.New("audiod queue full")
)

// queueSize is the number of messages in the downstream queue: ~5 s of downstream audio at 20 ms.
const queueSize = 256

// redialEvery is the pause between attempts to connect to the socket.
const redialEvery = time.Second

// Handlers consumes audiod's events: link, turn and audio, diagnostics. Methods are called from
// the read goroutine one at a time, in order of arrival: heavy work inside delays the next
// frame. All three are required; usually they are one type (cmd/cheshired.audioEvents).
type Handlers struct {
	Link Lifecycle
	Turn TurnEvents
	Diag Diagnostics
}

// Lifecycle is the link with audiod: the socket is open, audiod told what it attached.
type Lifecycle interface {
	// Connected: the socket is open: a new audiod, or the same one after a disconnect. Its
	// state (mute) may have been lost together with the process.
	Connected()
	Ready(*devicev1.Ready)
}

// TurnEvents is the turn and audio: wake, listening and upstream frames, end of phrase, end of
// playback, voice commands and volume.
type TurnEvents interface {
	Wake(*stationv1.WakeDetected)
	Listening(*stationv1.ListeningStarted)
	UplinkFrame(*stationv1.AudioFrame)
	SpeechEnded(*stationv1.SpeechEnded)
	PlaybackFinished(*stationv1.PlaybackFinished)
	VoiceCommand(*stationv1.VoiceCommand)
	VolumeChanged(*stationv1.VolumeChanged)
}

// Diagnostics is failures, levels for the indicators and engine statistics.
type Diagnostics interface {
	Fault(*devicev1.Fault)
	Levels(bands []byte)
	Stats(*stationv1.AudioStats)
}

// Client is the connection with audiod that survives its restarts.
type Client struct {
	log    *slog.Logger
	socket string

	sendCh chan *devicev1.ToAudio
	// connected means the socket is open: both health for confirming an update and the Play decision.
	connected atomic.Bool
	// disconnects is how many times an established link was lost.
	disconnects atomic.Uint32
}

// New returns a client of socket; Run connects.
func New(socket string, log *slog.Logger) *Client {
	return &Client{log: log, socket: socket, sendCh: make(chan *devicev1.ToAudio, queueSize)}
}

// Connected reports whether audiod is on the line.
func (c *Client) Connected() bool { return c.connected.Load() }

// Disconnects is how many times since start the established link with audiod was lost.
func (c *Client) Disconnects() uint32 { return c.disconnects.Load() }

// Run is the connect loop: reads FromAudio into h, writes ToAudio. Blocks until ctx is done.
func (c *Client) Run(ctx context.Context, h Handlers) {
	for ctx.Err() == nil {
		cl, err := ipc.Dial(ctx, c.socket)
		if err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(redialEvery):
			}
			continue
		}
		c.log.Info("audiod connected", "socket", c.socket)
		c.connected.Store(true)
		h.Link.Connected()
		c.pump(ctx, cl, h)
		c.connected.Store(false)
		_ = cl.Close()
		if ctx.Err() != nil {
			return
		}
		c.disconnects.Add(1)
		c.log.Warn("audiod disconnected, reconnecting")
	}
}

func (c *Client) pump(ctx context.Context, cl *ipc.Client, h Handlers) {
	readErr := make(chan error, 1)
	go func() {
		// The wrapper is reused, while Unmarshal creates nested messages anew after
		// Reset: the handler may hold on to them (a frame in the hub queue).
		var msg devicev1.FromAudio
		for {
			if err := cl.RecvInto(&msg); err != nil {
				readErr <- err
				return
			}
			c.dispatch(&msg, h)
			msg.Reset()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case err := <-readErr:
			c.log.Debug("ipc read", "err", err)
			return
		case m := <-c.sendCh:
			if err := cl.Send(m); err != nil {
				c.log.Debug("ipc send", "err", err)
				// put it back in the queue: losing one frame is cheaper than a disconnect
				select {
				case c.sendCh <- m:
				default:
				}
				return
			}
		}
	}
}

func (c *Client) dispatch(m *devicev1.FromAudio, h Handlers) {
	if c.log.Enabled(context.Background(), logging.LevelTrace) {
		c.log.Log(context.Background(), logging.LevelTrace, "audiod→", "kind", fmt.Sprintf("%T", m.Msg))
	}
	switch k := m.Msg.(type) {
	case *devicev1.FromAudio_Ready:
		c.log.Info("audiod ready", "wake", k.Ready.WakeEngine, "vqe", k.Ready.VqeEngine,
			"wake_words", k.Ready.WakeWords, "models", len(k.Ready.Models))
		h.Link.Ready(k.Ready)
	case *devicev1.FromAudio_Wake:
		h.Turn.Wake(k.Wake)
	case *devicev1.FromAudio_Listening:
		h.Turn.Listening(k.Listening)
	case *devicev1.FromAudio_Frame:
		h.Turn.UplinkFrame(k.Frame)
	case *devicev1.FromAudio_SpeechEnded:
		h.Turn.SpeechEnded(k.SpeechEnded)
	case *devicev1.FromAudio_PlaybackFinished:
		h.Turn.PlaybackFinished(k.PlaybackFinished)
	case *devicev1.FromAudio_VoiceCommand:
		h.Turn.VoiceCommand(k.VoiceCommand)
	case *devicev1.FromAudio_VolumeChanged:
		h.Turn.VolumeChanged(k.VolumeChanged)
	case *devicev1.FromAudio_Fault:
		c.log.Error("audiod: fault", "component", k.Fault.Component, "err", k.Fault.Error, "fatal", k.Fault.Fatal)
		h.Diag.Fault(k.Fault)
	case *devicev1.FromAudio_WakeMiss:
		logWakeMiss(c.log, k.WakeMiss)
	case *devicev1.FromAudio_Levels:
		h.Diag.Levels(k.Levels.GetBands())
	case *devicev1.FromAudio_Stats:
		h.Diag.Stats(k.Stats)
	}
}
