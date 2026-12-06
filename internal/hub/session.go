// session.go — the downlink to the station and its lifecycle.
//
// A session has many writers, each living its own life: TTS frames from the reply goroutine, music
// from spotify.go, commands from MQTT and tools, keepalive. But the connect stream belongs to the
// handler: Send is not thread-safe, and after the handler returns http2 panics ("Write called after
// Handler finished"; on 2026-11-02 that took down the whole hub, and Spotify on every station with
// it). So nobody but send writes to the stream, and before returning the handler closes the
// session and waits for the write in flight.
package hub

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	xhttp2 "golang.org/x/net/http2"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	stationv1connect "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1/stationv1connect"
	"github.com/alice-and-cheshire/cheshire/internal/hub/speechout"
	"github.com/alice-and-cheshire/cheshire/internal/stations"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
)

var (
	errSessionClosed   = speechout.ErrSessionClosed
	errSessionReplaced = errors.New("the station reconnected, session replaced")
	errUplinkSilence   = errors.New("the station is silent: no telemetry and no events")
	errStuckSend       = errors.New("a write to the station is stuck")
)

// closeGrace — how long close waits for a write in flight to return by itself before cutting the
// stream: a normal write takes milliseconds, and an extra RST is not needed.
const closeGrace = 2 * time.Second

// downlinkStream — what the session writes to the station with.
type downlinkStream interface {
	Send(*stationv1.Downlink) error
}

// stationSession — the downlink to the station (the Connect stream).
type stationSession struct {
	st     *stations.Station
	stream downlinkStream
	fw     string // the station's firmware from Hello (re-offering updates)
	// display — the speaker has a display (Hello): the model is offered to draw on it.
	display bool
	since   time.Time
	cancel  context.CancelCauseFunc
	// rc — control over this HTTP response's writes; nil outside a real server.
	rc *http.ResponseController

	// sendMu — serialises Send (found on 2026-10-27: concurrent writes mixed envelopes and the
	// stream broke for good, "write envelope: short write").
	sendMu sync.Mutex
	closed atomic.Bool
	// sendStarted — when the Send in flight started (UnixNano, 0 — no write): the loop's watchdog
	// sees a stuck write.
	sendStarted atomic.Int64

	// ownStops — our StopStreams of the live stream whose echo (PlaybackFinished Interrupted) has
	// not come back yet. The speaker answers them the same way as the stop word, and a late echo of
	// cancelling an old turn must not cancel the next one.
	ownStops atomic.Int32

	// stopwatch — a stopwatch started by the agent's tool is running. «Алиса, стоп» stops it too,
	// but the command cannot be sent blindly: a speaker without a stopwatch answers with zero, and
	// the hub would say «Секундомер: ноль секунд» out loud.
	stopwatch atomic.Bool

	// drawnAt — when a drawing that lives with the answer was shown (UnixNano, 0 — none): drawing.go.
	drawnAt atomic.Int64

	// liveOnce/live — the owner of the live stream (speechout.Live); lazy: tests build sessions by hand.
	liveOnce sync.Once
	live     *speechout.Live

	// ask — the speaker itself asked the person something (Announce expect_reply): the agent waits for the reply (notify.go).
	ask atomic.Pointer[pendingAsk]

	// child — the child mode of the previous turn (childmode.go); conv — the agent conversation (persona.go).
	child childMemo
	conv  convMemo

	offerMu   sync.Mutex
	offeredAt map[string]time.Time // version → when it was offered (OfferDue, internal/hub/updates)
}

// The session as the hub's speech port (speechout.Session).

// Live — the owner of the session's live stream.
func (s *stationSession) Live() *speechout.Live {
	s.liveOnce.Do(func() { s.live = speechout.NewLive() })
	return s.live
}

// Station — the session's station.
func (s *stationSession) Station() *stations.Station { return s.st }

// Send — a message to the station (send).
func (s *stationSession) Send(dn *stationv1.Downlink) error { return s.send(dn) }

// StopTTS — drops the live stream on the speaker (stopTTS).
func (s *stationSession) StopTTS() { stopTTS(s) }

func (s *stationSession) send(dn *stationv1.Downlink) error {
	// Before the mutex: a closed session may be held by a stuck write, and there is no point waiting for it.
	if s.closed.Load() {
		return errSessionClosed
	}
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	if s.closed.Load() {
		return errSessionClosed
	}
	s.sendStarted.Store(time.Now().UnixNano())
	defer s.sendStarted.Store(0)
	return s.stream.Send(dn)
}

// Kill — kills the session: the Connect loop exits, the station reconnects and gets a fresh one.
// Safe to call from anywhere at any time.
func (s *stationSession) Kill(cause error) {
	if s.cancel != nil {
		s.cancel(cause)
	}
}

// stuck — a write in flight longer than limit.
func (s *stationSession) stuck(now time.Time, limit time.Duration) bool {
	started := s.sendStarted.Load()
	return started != 0 && now.Sub(time.Unix(0, started)) > limit
}

// close ends the session; called only from the handler before it returns. New writes after it are
// an error. The write in flight must be waited for: http2 reuses the response state right after
// the handler, and a write over it is worse than a panic. But the write may be stuck on the flow
// control of a station that is gone, so after closeGrace the stream is cut: a deadline in the past
// resets the HTTP/2 stream and wakes it up. A write stuck deeper, on the TCP socket (the usual case
// behind nginx: it announces a 2^31 window), is not overtaken by RST_STREAM; the server's
// WriteByteTimeout wakes it (NewHTTP2Server).
func (s *stationSession) close() {
	s.closed.Store(true)
	deadline := time.Now().Add(closeGrace)
	for !s.sendMu.TryLock() {
		if time.Now().After(deadline) {
			if s.rc == nil {
				return
			}
			_ = s.rc.SetWriteDeadline(time.Now().Add(-time.Second))
			s.sendMu.Lock()
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	s.sendMu.Unlock()
}

// stopTTS — drops the live stream (buffer to nowhere): the speaker closes the turn and stops
// spinning "thinking". Every turn without sound must end with this, otherwise the ring waits for
// its timeout (a live case on 2026-11-05: 17 s after an empty STT).
func stopTTS(sess *stationSession) {
	sendStop(sess, speechout.StreamID)
}

// stopEverything — «Алиса, стоп»: everything that sounds goes quiet, as with the stop word and the
// button. Music comes back with Interrupted, and on that event Soloist pauses (OnMediaStopped). The
// stopwatch stops too: its result plays by itself, on the station's event. The drawing goes dark:
// after "stop" there is no reason for it to stay on, even if it was asked to stay longer.
func (tr *turnRunner) stopEverything(sess *stationSession) {
	sendStop(sess, 0)
	sess.endDrawing(0)
	// Music: StopStream took the stream down on the speaker, but Soloist would keep playing into
	// nowhere and come back with the next stream. The stop word on the speaker itself silences a
	// ring, and «Алиса, стоп» during a ring is the alarm_stop route.
	if tr.music != nil {
		go tr.music.OnVoiceCommand(sess.st.DeviceID, "pause")
	}
	// Noise and the sleep timer: StopStream for everything has already taken the stream down on the speaker.
	go tr.quiet.Noise.StopNoise(sess.st.DeviceID, false)
	tr.quiet.Sleep.CancelSleepTimer(sess.st.DeviceID)
	if !sess.stopwatch.CompareAndSwap(true, false) {
		return
	}
	if err := sess.send(&stationv1.Downlink{Msg: &stationv1.Downlink_Command{Command: &stationv1.Command{
		Kind: &stationv1.Command_StopStopwatch{StopStopwatch: &stationv1.StopStopwatch{}},
	}}}); err != nil {
		tr.log.Warn("stopwatch not stopped", "device", sess.st.DeviceID, "err", err)
	}
}

// sendStop — StopStream that accounts for the echo: the speaker confirms both the live stream and
// "everything" (0) with one PlaybackFinished of the live stream with Interrupted, so the counter is shared.
func sendStop(sess *stationSession, streamID uint32) {
	sess.ownStops.Add(1)
	if err := sess.send(&stationv1.Downlink{Msg: &stationv1.Downlink_Command{Command: &stationv1.Command{
		CommandId: cmdStop,
		Kind:      &stationv1.Command_Stop{Stop: &stationv1.StopStream{StreamId: streamID}},
	}}}); err != nil {
		sess.ownStops.Add(-1)
	}
}

// writeByteTimeout — the socket does not accept a single byte for this long: the connection is
// dead. nginx has its own connection per station, so this does not bother other stations.
const writeByteTimeout = 15 * time.Second

// NewHTTP2Server — the hub's HTTP/2 server.
func NewHTTP2Server() *xhttp2.Server {
	return &xhttp2.Server{WriteByteTimeout: writeByteTimeout}
}

// maxStationMessage — the ceiling of a station message: Opus frames, telemetry and log batches are
// small, and Hello also comes from a station without a token (pairing), whose text the hub keeps
// and shows.
const maxStationMessage = 1 << 20

// StationReadLimit — a connecthttp.Mount option: maxStationMessage for StationService; HubService
// gets connect's default ceiling (4 MiB).
func StationReadLimit() connecthttp.Option {
	return connecthttp.WithConditionalOptions(func(spec connect.Spec) []connecthttp.Option {
		if strings.HasPrefix(spec.Procedure, "/"+stationv1connect.StationServiceName+"/") {
			return []connecthttp.Option{connecthttp.WithReadMaxBytes(maxStationMessage)}
		}
		return nil
	})
}

// rcKey — a context key: the ResponseController of the current HTTP response.
type rcKey struct{}

// WithStreamControl puts a ResponseController into the request context. connect does not expose
// it, and without it nothing can wake a stuck write to the station: cancelling the context does not
// affect Write in HTTP/2.
func WithStreamControl(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), rcKey{}, http.NewResponseController(w))
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func streamControl(ctx context.Context) *http.ResponseController {
	rc, _ := ctx.Value(rcKey{}).(*http.ResponseController)
	return rc
}

// Bookkeeping of update offers (internal/hub/updates): when which version was offered to this session.

// OfferDue — whether it is time to offer the version: it was not offered within the last every; if yes, remembers the moment.
func (s *stationSession) OfferDue(version string, now time.Time, every time.Duration) bool {
	s.offerMu.Lock()
	defer s.offerMu.Unlock()
	if at, ok := s.offeredAt[version]; ok && now.Sub(at) < every {
		return false
	}
	if s.offeredAt == nil {
		s.offeredAt = map[string]time.Time{}
	}
	s.offeredAt[version] = now
	return true
}

// ForgetOffer — the version may be offered again right away (a request from the UI).
func (s *stationSession) ForgetOffer(version string) {
	s.offerMu.Lock()
	delete(s.offeredAt, version)
	s.offerMu.Unlock()
}

// lastOffer — when this station was last offered a version (UI); zero if never.
func (s *stationSession) lastOffer() time.Time {
	s.offerMu.Lock()
	defer s.offerMu.Unlock()
	var last time.Time
	for _, at := range s.offeredAt {
		if at.After(last) {
			last = at
		}
	}
	return last
}

// Firmware — the station's firmware from Hello.
func (s *stationSession) Firmware() string { return s.fw }
