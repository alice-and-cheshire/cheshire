// connect.go — StationService.Connect: the handshake and the loop of one session.
//
// The loop only parses what comes in and never waits for the agent's answer or a write to the
// station: while it is busy, the hub sees neither a new wake nor the stop word (that is how it
// was: the whole turn ran right in the loop, and barge-in could not work), and the speaker hits
// flow control and loses frames. Events: events.go, receiving a turn: turnrx.go, continuing the
// dialogue: followup.go, telemetry and logs: uplink_telemetry.go.
package hub

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	stationv1connect "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1/stationv1connect"
	"github.com/alice-and-cheshire/cheshire/internal/hub/hamqtt"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
	"github.com/alice-and-cheshire/cheshire/internal/telemetry"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	helloTimeout = 15 * time.Second
	// keepalivePeriod — a repeated Welcome: something in the chain (nginx? conntrack?) cuts
	// streams that are "silent downstream" at about 60 s, even with a live uplink. It is also the
	// pulse by which the speaker notices a dead hub.
	keepalivePeriod = 30 * time.Second
	// uplinkSilenceLimit — three missed telemetries (30 s) and a margin: the station is dead, and
	// TCP does not know it yet.
	uplinkSilenceLimit = 100 * time.Second
	// stuckSendLimit — a write is stuck on the station's flow control. Music and the answer are
	// lost after that long anyway, and a live station will reconnect.
	stuckSendLimit = 20 * time.Second
	livenessEvery  = 5 * time.Second
)

// liveness — the session's liveness deadlines: fields rather than constants, for the tests.
type liveness struct {
	hello, keepalive, uplinkSilence, stuckSend, every time.Duration
}

func defaultLiveness() liveness {
	return liveness{hello: helloTimeout, keepalive: keepalivePeriod, uplinkSilence: uplinkSilenceLimit,
		stuckSend: stuckSendLimit, every: livenessEvery}
}

// ids of hub commands: their echo comes back in CommandResult. 5 is PlayStream of the live stream
// (internal/hub/speechout).
const (
	cmdStop       = 2
	cmdStopListen = 3
	cmdListen     = 4
	cmdLeds       = 6
	cmdAlarm      = 7
)

// levelTrace — finer than DEBUG: every station frame (the trace level of the logger main builds
// with tracing.LevelTrace; a test keeps them equal).
const levelTrace = slog.LevelDebug - 4

type uplinkMsg struct {
	msg *stationv1.Uplink
	err error
}

// Connect — StationService.Connect: the handshake and relaying messages.
func (h *Hub) Connect(ctx context.Context, st stationv1connect.StationServiceConnectServerStream) (retErr error) {
	done := make(chan struct{})
	defer close(done)
	in := receiveUplink(st, done)

	hello, station, err := h.handshake(ctx, in)
	if err != nil {
		return err
	}
	if station == nil {
		// A station with this device_id is connected with its own token: pairing without a token is
		// not it (or it is its double), and an approval would give its identity away.
		if h.c.snapshotSession(hello.GetDeviceId()) != nil {
			return connect.NewError(connect.CodeFailedPrecondition, "a station with this device_id is connected: no pairing needed")
		}
		return h.pair.Serve(ctx, st.Send, hello)
	}
	rc := streamControl(ctx)
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	sess := &stationSession{
		st: station, stream: st, fw: hello.GetFirmwareVersion(),
		display: hello.GetCapabilities().GetClockDisplay(), since: time.Now(), cancel: cancel, rc: rc,
	}
	h.c.attach(sess, hello)
	conn := &stationConn{h: h.connParts(), sess: sess, ctx: ctx, lost: make(chan uint32, 4)}
	defer func() { h.disconnected(conn, retErr) }()

	greeting := welcome(station, h.clock.loc)
	if err := sess.send(greeting); err != nil {
		return err
	}
	// The station's device in HA (MQTT discovery). Offline is sent on disconnect.
	h.c.haFace().Announce(station.DeviceID, hamqtt.DeviceInfo{Name: station.DisplayName(),
		Firmware: hello.GetFirmwareVersion(), Platform: hello.GetPlatform(), Room: station.Room})
	// Outdated firmware → an update command at once, without waiting for the polling tick: the
	// speaker downloads the bundle from the manifest link (S3), checks ed25519 and restarts.
	h.upd.Offer(ctx, sess)
	go h.keepWelcome(ctx, sess, station)
	h.log.Info("station connected", "device", station.DeviceID, "boot", hello.GetBootId(),
		"fw", hello.GetFirmwareVersion(), "platform", hello.GetPlatform())
	return conn.serve(in)
}

// receiveUplink — the station's messages from a separate goroutine: Receive does not listen to the
// context, and cancelling ctx (session replaced, a write stuck) must end the handler rather than
// wait for TCP to die. The goroutine ends on a read error (after the handler returns, connect
// closes the body) or on done.
func receiveUplink(st stationv1connect.StationServiceConnectServerStream, done <-chan struct{}) <-chan uplinkMsg {
	in := make(chan uplinkMsg)
	go func() {
		for {
			msg, err := st.Receive()
			select {
			case in <- uplinkMsg{msg, err}:
			case <-done:
				return
			}
			if err != nil {
				return
			}
		}
	}()
	return in
}

// serve — the session loop: incoming messages, lost phrase disputes and the liveness watchdog
// (a silent station, a stuck write).
func (c *stationConn) serve(in <-chan uplinkMsg) error {
	h, sess := c.h, c.sess
	liveness := time.NewTicker(h.loop.live.every)
	defer liveness.Stop()
	lastUplink := time.Now()
	for {
		select {
		case <-c.ctx.Done():
			return connect.NewError(connect.CodeAborted, errString(context.Cause(c.ctx)))
		case now := <-liveness.C:
			switch {
			case now.Sub(lastUplink) > h.loop.live.uplinkSilence:
				sess.Kill(errUplinkSilence)
			case sess.stuck(now, h.loop.live.stuckSend):
				sess.Kill(errStuckSend)
			}
		case turn := <-c.lost:
			c.onLostRound(turn)
		case m := <-in:
			if m.err != nil {
				return m.err
			}
			lastUplink = time.Now()
			h.c.touch(sess.st.DeviceID, lastUplink)
			c.handle(m.msg)
		}
	}
}

// disconnected — the end of the session: the connection loop, the session in the live registry and
// its write in flight; the reason comes from the handler error retErr or the cancel cause
// (replaced, silent, stuck).
func (h *Hub) disconnected(conn *stationConn, retErr error) {
	sess, station := conn.sess, conn.sess.st
	conn.shutdown()
	h.c.detach(sess, func() {
		// Noise was going to this session: a new one does not need it, the person will ask again.
		go h.quiet.Noise.StopNoise(station.DeviceID, false)
		// The station runs its rings itself and lists them in TimersListed after reconnecting.
		h.sched.rings.stop(station.DeviceID, "")
		h.metrics.Features().SetAlarmsRinging(context.Background(), station.Name, 0)
	})
	sess.close()
	reason := retErr
	if cause := context.Cause(conn.ctx); cause != nil && !errors.Is(cause, context.Canceled) {
		reason = cause
	}
	lived := time.Since(sess.since)
	h.metrics.Ops().RecordSessionEnd(context.WithoutCancel(conn.ctx), station.Name, disconnectReason(reason), lived)
	h.log.Info("station disconnected", "device", station.DeviceID,
		"uptime", lived.Round(time.Second).String(), "reason", errString(reason))
}

// handshake — the first message: Hello with the station's token from the registry. A nil station
// without an error means the token is no good but the station asks for pairing (Hello.pairing),
// and the hub has pairing.
func (h *Hub) handshake(ctx context.Context, in <-chan uplinkMsg) (*stationv1.Hello, *stations.Station, error) {
	var first uplinkMsg
	select {
	case first = <-in:
	case <-time.After(h.loop.live.hello):
		return nil, nil, connect.NewError(connect.CodeDeadlineExceeded, "the station sent no Hello")
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	if first.err != nil {
		return nil, nil, first.err
	}
	hello, ok := first.msg.Msg.(*stationv1.Uplink_Hello)
	if !ok {
		return nil, nil, connect.NewError(connect.CodeUnauthenticated, "the first message is not Hello")
	}
	station := h.c.reg.Auth(hello.Hello.GetDeviceId(), bearerToken(ctx))
	if station == nil && (h.pair == nil || !hello.Hello.GetPairing()) {
		return nil, nil, connect.NewError(connect.CodeUnauthenticated, "unknown station or token")
	}
	return hello.Hello, station, nil
}

// welcome — the session greeting; the pulse repeats it (keepWelcome). server_time is the hub's
// clock now and time_zone the home's: the station's clock display follows both, so it shows the
// same time the hub speaks (issue #6; a Mini's clock without a battery lives in the past after boot).
func welcome(st *stations.Station, loc *time.Location) *stationv1.Downlink {
	return &stationv1.Downlink{Msg: &stationv1.Downlink_Welcome{Welcome: &stationv1.Welcome{
		StationName: st.Name,
		Room:        st.Room,
		UplinkFormat: &stationv1.Format{
			Codec: stationv1.Codec_CODEC_OPUS, SampleRate: 16000, Channels: 1, FrameMs: 20,
		},
		Config: &stationv1.StationConfig{
			WakeWord:      "alisa",
			DefaultVolume: 50,
		},
		ServerTime: timestamppb.Now(),
		TimeZone:   zoneName(loc),
	}}}
}

// zoneName — the IANA name the station can load; the process's own zone ("Local") means nothing
// there, so it is not sent.
func zoneName(loc *time.Location) string {
	if loc == nil || loc == time.Local || loc.String() == "Local" {
		return ""
	}
	return loc.String()
}

// keepWelcome — the session pulse: the same Welcome as on connect, with the hub's clock of the
// moment, so the station's clock display keeps following it between connects (issue #6). The
// station compares Welcomes without server_time (session.sameWelcome): a fresh time is not a "new
// config". Before it did, a changing server_time dropped the turn on every pulse: the ring went
// dark in "thinking" every 30 s and the answer came to a dark speaker (2026-11-29).
func (h *Hub) keepWelcome(ctx context.Context, sess *stationSession, st *stations.Station) {
	t := time.NewTicker(h.loop.live.keepalive)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if sess.send(welcome(st, h.clock.loc)) != nil {
				return
			}
		}
	}
}

func bearerToken(ctx context.Context) string {
	info, _ := connect.CallInfoForServerContext(ctx)
	if info == nil {
		return ""
	}
	token, ok := strings.CutPrefix(info.RequestHeader().Get("Authorization"), "Bearer ")
	if !ok {
		return ""
	}
	return token
}

func errString(err error) string {
	if err == nil {
		return "end of stream"
	}
	return err.Error()
}

// disconnectReason — the reason a session ended, for the metric: no error texts.
func disconnectReason(err error) string {
	switch {
	case err == nil:
		return "eof"
	case errors.Is(err, errSessionReplaced):
		return "replaced"
	case errors.Is(err, errUplinkSilence):
		return "uplink_silence"
	case errors.Is(err, errStuckSend):
		return "stuck_send"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "canceled"
	}
	return "error"
}

// connParts — the parts of the hub the session loop works with: its view for the UI and HA, the
// turn, the services it hands events to (schedules, quiet, music, phrases), and the loop settings.
type connParts struct {
	c       *core
	turn    *turnRunner
	sched   *schedules
	quiet   Quiet
	music   Music
	say     *announcer
	logs    *logRing
	loop    *sessionLoop
	log     *slog.Logger
	metrics *telemetry.Metrics
}

// connParts — the parts of the hub for a new session's loop.
func (h *Hub) connParts() connParts {
	return connParts{c: h.c, turn: h.turn, sched: h.sched, quiet: h.quiet, music: h.music, say: h.say, logs: &h.logs, loop: &h.loop,
		log: h.log, metrics: h.metrics}
}

// stationConn — the state of one session's loop. All fields are touched only from the loop
// goroutine; it talks to the reply goroutine through replyRun.
type stationConn struct {
	h    connParts
	sess *stationSession
	ctx  context.Context

	// rx — receiving the current turn: Ogg and the end-of-speech detector; nil outside a turn.
	rx *turnRx
	// reply — the last started reply.
	reply *replyRun
	// followupDepth — how many follow-up turns in a row in the chain. A wake resets it; beyond
	// maxFollowupDepth the window is not opened.
	followupDepth int
	// followupUntil — until when the follow-up window the hub opened after the agent's question
	// lasts (followup.go); zero means none. A wake inside it is the reply (events.go).
	followupUntil time.Time
	// lost — turns that lost the phrase dispute (arbiter.go). The decision comes from another
	// goroutine, and only the loop changes the connection's fields, hence the channel.
	lost chan uint32
}

func (c *stationConn) handle(msg *stationv1.Uplink) {
	h := c.h
	if h.log.Enabled(c.ctx, levelTrace) {
		h.log.Log(c.ctx, levelTrace, "uplink", "kind", fmt.Sprintf("%T", msg.Msg))
	}
	switch m := msg.Msg.(type) {
	case *stationv1.Uplink_Event:
		c.onEvent(m.Event)
	case *stationv1.Uplink_Audio:
		c.onAudio(m.Audio)
	case *stationv1.Uplink_Telemetry:
		c.onTelemetry(m.Telemetry)
	case *stationv1.Uplink_Logs:
		c.onLogs(m.Logs)
	case *stationv1.Uplink_Result:
		if !m.Result.GetOk() {
			h.log.Warn("station command failed", "device", c.sess.st.DeviceID,
				"command", m.Result.GetCommandId(), "err", m.Result.GetError())
		}
	}
}

// sendAsync — a command past the loop: a stuck write must not stop receiving.
func (c *stationConn) sendAsync(cmd *stationv1.Command) {
	sess := c.sess
	go func() {
		_ = sess.send(&stationv1.Downlink{Msg: &stationv1.Downlink_Command{Command: cmd}})
	}()
}
