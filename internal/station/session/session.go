// Package session is the client of StationService.Connect: one station keeps one
// bidirectional stream with the hub (design.md §6.2). The client sends Hello, waits for
// Welcome, and then events, telemetry and audio go both ways over the stream.
//
// Resilience: a broken stream does not crash cheshired: Run reconnects
// with a growing backoff and goes through the handshake again. Send during a disconnect returns
// an error; what to do about it is up to the caller (cmd/cheshired keeps the unfinished
// turn and resends it after Welcome).
//
// A dead link also has to be noticed: a Wi-Fi speaker can lose its route without an RST, and
// TCP learns about it after a quarter of an hour. The hub sends a keepalive every 30 s, so
// a long silence downstream is a reason to reconnect, and HTTP/2 pings and a write timeout
// keep it from getting stuck in the connection itself.
package session

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	stationv1connect "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1/stationv1connect"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"google.golang.org/protobuf/proto"
)

// ErrNotConnected: there is no stream right now, or the hub has not sent Welcome yet.
var ErrNotConnected = errors.New("session: no active stream")

// errHubSilent: the hub sent nothing for longer than SilenceLimit.
var errHubSilent = errors.New("session: hub is silent")

// errPaired: pairing approved, token received: reconnect with it right away, without a pause.
var errPaired = errors.New("session: station paired")

// Config holds the session parameters.
type Config struct {
	// BaseURL is the hub's address, for example https://hub.example.lan (through a
	// reverse proxy) or http://10.0.0.1:9090 for debugging.
	BaseURL string
	// Token is the device token, sent in "authorization: Bearer …". Empty means a station without a token:
	// with Pairing it asks to be paired.
	Token string
	// Hello is how the station introduces itself (device_id, platform, boot_id, caps).
	Hello *stationv1.Hello
	// HelloFunc, if set, builds Hello for every connection attempt instead of Hello:
	// some capabilities (audiod's words) become known after start, and the next
	// reconnect must carry them.
	HelloFunc func() *stationv1.Hello
	// Backoff is the pause between connection attempts (grows up to Max).
	BackoffMin time.Duration
	BackoffMax time.Duration
	// HTTPClient is a custom configuration (timeouts, TLS) or nil: then every
	// attempt gets a fresh client, and a dead connection does not survive a reconnect.
	HTTPClient *http.Client
	// StableAfter: a session that lived this long counts as healthy: the next
	// attempt starts from BackoffMin again. Without this the backoff reached the maximum within a week and
	// stayed there: every planned nginx reload (GOAWAY) cost the speaker
	// 10–20 s of deafness (logs of November 2026: 21 s from the disconnect to "connected").
	StableAfter time.Duration
	// SilenceLimit is how long to tolerate the hub's silence. Three missed keepalives (30 s)
	// and some headroom.
	SilenceLimit time.Duration
	// Pairing is pairing from the hub UI: Hello says the station can do it, and the pairing code and
	// the token issued by the hub go here. nil means a station without pairing (the hub will not let it in without a token).
	Pairing PairingHandler
	// ServerTime, if set, gets the hub's server_time of every Welcome, the pulses included (the
	// handler's Welcome sees only a changed config): the station compares its clock with the
	// hub's (clock.HubTime). Called from the Run goroutine; a zero time is not passed.
	ServerTime func(t time.Time)
}

// PairingHandler is pairing from the hub UI (Config.Pairing). Callbacks are called from the Run goroutine.
type PairingHandler interface {
	// PairingCode is the pairing code: show it and say it. The same code comes again (the hub's pulse,
	// the voice is ready later), and a new one when the old one expires.
	PairingCode(code *stationv1.PairingCode)
	// NewToken is the station token from the hub (pairing approved or the token rotated): save it.
	// An error only goes to the log: the client already holds the token in memory.
	NewToken(t *stationv1.StationToken) error
}

func (c *Config) norm() {
	if c.BackoffMin <= 0 {
		c.BackoffMin = time.Second
	}
	if c.BackoffMax <= c.BackoffMin {
		c.BackoffMax = 10 * time.Second
	}
	if c.StableAfter <= 0 {
		c.StableAfter = 30 * time.Second
	}
	if c.SilenceLimit <= 0 {
		c.SilenceLimit = 100 * time.Second
	}
}

// newHTTPClient is the client of one connection attempt. HTTP/2 pings catch a dead
// path to nginx, the write timeout wakes a Send stuck on the socket.
func newHTTPClient() *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialContext:         (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 15 * time.Second}).DialContext,
		TLSHandshakeTimeout: 10 * time.Second,
		ForceAttemptHTTP2:   true,
		// A transport per attempt: at the time of CloseIdleConnections the stream may not have
		// detached from the connection yet, and without a timeout the connection would stay open forever.
		IdleConnTimeout: 30 * time.Second,
		HTTP2: &http.HTTP2Config{
			SendPingTimeout:  15 * time.Second,
			PingTimeout:      10 * time.Second,
			WriteByteTimeout: 20 * time.Second,
		},
	}}
}

// Handler consumes the hub's messages; all callbacks are called from the Run goroutine,
// so heavy work inside must be quick or go to channels
// (cheshired does exactly that).
type Handler interface {
	// Welcome is the configuration after the handshake: once per connection (including
	// after a reconnect) and again only if the hub changed it. Sending is already
	// possible here: Connected is true.
	Welcome(w *stationv1.Welcome)
	// Audio is a frame of a downstream stream (TTS, earcon, media); frame order is
	// guaranteed, streams are told apart by stream_id.
	Audio(frame *stationv1.AudioFrame)
	// Command is a hub command; return the result through Client.Result.
	Command(cmd *stationv1.Command)
	// Display is a frame for the segment clock display (marquee,
	// animation, temperature); needs no answer.
	Display(show *stationv1.DisplayShow)
}

// Client is the active session. Send may be called from any goroutine, Run from
// one (the session lives as long as ctx).
type Client struct {
	cfg     Config
	log     *slog.Logger
	handler Handler

	// sendMu serialises writes to the stream and holds nothing else: Send may
	// block on flow control, and the session state has to be readable meanwhile.
	sendMu sync.Mutex

	mu        sync.Mutex
	stream    stationv1connect.StationServiceConnectClientStream
	connected bool

	nextCommandID uint64

	// welcomes is how many times the hub accepted the station: everything beyond the first is a reconnect.
	welcomes atomic.Uint32
	// token is what the station logs in with (string): Config.Token, then the one issued by the hub.
	token atomic.Value
}

// Reconnects is how many times since start the session came up again after the first one.
func (c *Client) Reconnects() uint32 {
	if n := c.welcomes.Load(); n > 1 {
		return n - 1
	}
	return 0
}

// hello is how the station introduces itself on this attempt; it can pair if there is a pairing handler.
func (c *Client) hello() *stationv1.Hello {
	var h *stationv1.Hello
	if c.cfg.HelloFunc != nil {
		h = c.cfg.HelloFunc()
	} else {
		h = proto.Clone(c.cfg.Hello).(*stationv1.Hello)
	}
	h.Pairing = c.cfg.Pairing != nil
	return h
}

func Connect(ctx context.Context, cfg Config, h Handler, log *slog.Logger) (*Client, error) {
	cfg.norm()
	if cfg.BaseURL == "" {
		return nil, errors.New("session: empty BaseURL")
	}
	if cfg.Hello == nil && cfg.HelloFunc == nil {
		return nil, errors.New("session: Hello is required")
	}
	if h == nil {
		return nil, errors.New("session: Handler is required")
	}
	if log == nil {
		log = slog.Default()
	}
	c := &Client{cfg: cfg, handler: h, log: log}
	c.token.Store(cfg.Token)
	return c, nil
}

// Run keeps the session alive until ctx is cancelled. Blocks; returns nil only when
// the context is cancelled, otherwise the last error.
func (c *Client) Run(ctx context.Context) error {
	backoff := c.cfg.BackoffMin
	for {
		if ctx.Err() != nil {
			return nil
		}
		started := time.Now()
		err := c.runOnce(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, errPaired) {
			c.log.Info("station paired in the hub UI, reconnecting with the new token")
			backoff = c.cfg.BackoffMin
			continue
		}
		if time.Since(started) >= c.cfg.StableAfter {
			backoff = c.cfg.BackoffMin
		}
		c.log.Warn("hub session interrupted, reconnecting", "err", err, "backoff", backoff)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff + time.Duration(rand.Int63n(int64(backoff)))):
		}
		backoff *= 2
		if backoff > c.cfg.BackoffMax {
			backoff = c.cfg.BackoffMax
		}
	}
}

// runOnce is one cycle: handshake, receive until the link breaks. The hub first sends Welcome (a session) or
// PairingCode (the station is not let in yet: pairing from the UI).
func (c *Client) runOnce(ctx context.Context) error {
	a, err := c.dial(ctx)
	if err != nil {
		return err
	}
	defer c.hangUp(a)
	first, err := a.handshake(c.hello())
	if err != nil {
		return err
	}
	switch m := first.Msg.(type) {
	case *stationv1.Downlink_Welcome:
		return c.serve(a, m.Welcome)
	case *stationv1.Downlink_Pairing:
		return c.pair(a, m.Pairing)
	}
	return fmt.Errorf("first message is %T, not Welcome", first.Msg)
}

// attempt is one connection attempt: the stream, its context and watchdog, the path to the hub.
type attempt struct {
	stream stationv1connect.StationServiceConnectClientStream
	ctx    context.Context
	cancel context.CancelCauseFunc
	// path is where the attempt actually went: the address from DNS, the connection, TLS. After a cold
	// start the Midi got "hello: write envelope: EOF" for a minute and a half, and the requests did not reach Envoy
	// or the hub (2026-11-29): without the address and the step it is impossible to tell where it broke.
	path *connPath
	// Monotonic time: the Mini has no battery-backed clock, after boot it lives in the past, and
	// the first time sync jumps days ahead. On the wall clock such a
	// jump looked like the hub being silent and broke the session (2026-11-06).
	start    time.Time
	lastRecv atomic.Int64
	// helloMu keeps Close from overtaking the first Send: connect writes the request headers in Send, and
	// a Close that has not seen them starts the request itself and reads the same headers from its own
	// goroutine (a race under -race, 2026-11-29). Hello will not hang under the lock forever: cancelling
	// ctx breaks the HTTP request itself, and Send returns.
	helloMu     sync.Mutex
	watcherDone chan struct{}
	// closeHTTP closes the attempt's client (one per attempt if Config.HTTPClient is empty).
	closeHTTP func()
}

// dial opens a stream to the hub with the station token (without a token, without the header: the station asks to be paired)
// and the watchdog of this stream.
func (c *Client) dial(ctx context.Context) (*attempt, error) {
	hc, closeHTTP := c.cfg.HTTPClient, func() {}
	if hc == nil {
		hc = newHTTPClient()
		closeHTTP = hc.CloseIdleConnections
	}
	svc := stationv1connect.NewStationServiceClient(connect.NewClient(
		connecthttp.NewTransport(hc, c.cfg.BaseURL, connecthttp.WithGRPC())))
	a := &attempt{path: &connPath{}, start: time.Now(), watcherDone: make(chan struct{}), closeHTTP: closeHTTP}
	a.ctx, a.cancel = context.WithCancelCause(ctx)
	callCtx, info := connect.NewClientContext(httptrace.WithClientTrace(a.ctx, a.path.trace()))
	if token := c.Token(); token != "" {
		info.RequestHeader().Set("authorization", "Bearer "+token)
	}
	stream, err := svc.Connect(callCtx)
	if err != nil {
		a.cancel(nil)
		closeHTTP()
		return nil, fmt.Errorf("connect: %w", err)
	}
	a.stream = stream
	a.helloMu.Lock()
	go a.watch(c.cfg.SilenceLimit)
	return a, nil
}

// watch is the stream's watchdog. Cancelling the context does not wake the stream by itself: the HTTP/2 transport does not look at
// the context while it waits for request body data, and the body idles between messages. So
// after any cancellation the stream is closed explicitly, and only here: that wakes both Receive and an in-flight
// Send. The watchdog keeps an eye on the hub itself: a long silence downstream is the same kind of cancellation.
func (a *attempt) watch(limit time.Duration) {
	defer close(a.watcherDone)
	t := time.NewTicker(limit / 4)
	defer t.Stop()
	for {
		select {
		case <-a.ctx.Done():
			a.helloMu.Lock()
			_ = a.stream.Close()
			a.helloMu.Unlock()
			return
		case <-t.C:
			if time.Since(a.start)-time.Duration(a.lastRecv.Load()) > limit {
				a.cancel(errHubSilent)
			}
		}
	}
}

// handshake sends Hello and reads the hub's first answer.
func (a *attempt) handshake(hello *stationv1.Hello) (*stationv1.Downlink, error) {
	err := a.stream.Send(&stationv1.Uplink{Msg: &stationv1.Uplink_Hello{Hello: hello}})
	a.helloMu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("hello (%s): %w", a.path, err)
	}
	msg, err := a.receive()
	if err != nil {
		return nil, fmt.Errorf("welcome: %w", err)
	}
	return msg, nil
}

// receive returns a hub message; the cause of a disconnect matters more than how the stream saw it.
func (a *attempt) receive() (*stationv1.Downlink, error) {
	msg, err := a.stream.Receive()
	if err != nil {
		if cause := context.Cause(a.ctx); errors.Is(cause, errHubSilent) {
			return nil, cause
		}
		return nil, err
	}
	a.lastRecv.Store(int64(time.Since(a.start)))
	return msg, nil
}

// hangUp ends the attempt: no session any more, the watchdog has closed the stream, the attempt's client is closed.
func (c *Client) hangUp(a *attempt) {
	c.mu.Lock()
	c.stream = stationv1connect.StationServiceConnectClientStream{}
	c.connected = false
	c.mu.Unlock()
	a.cancel(nil)
	<-a.watcherDone
	a.closeHTTP()
}

// serve is the session after Welcome: hub messages go to the handler until the link breaks.
func (c *Client) serve(a *attempt, welcome *stationv1.Welcome) error {
	c.mu.Lock()
	c.stream = a.stream
	c.connected = true
	c.mu.Unlock()
	c.welcomes.Add(1)
	c.serverTime(welcome)
	c.handler.Welcome(welcome)
	for {
		msg, err := a.receive()
		if err != nil {
			return fmt.Errorf("stream: %w", err)
		}
		welcome = c.dispatch(msg, welcome)
	}
}

// dispatch hands a hub message to the handler; returns the current Welcome.
func (c *Client) dispatch(msg *stationv1.Downlink, welcome *stationv1.Welcome) *stationv1.Welcome {
	switch m := msg.Msg.(type) {
	case *stationv1.Downlink_Audio:
		c.handler.Audio(m.Audio)
	case *stationv1.Downlink_Command:
		c.handler.Command(m.Command)
	case *stationv1.Downlink_Display:
		c.handler.Display(m.Display)
	case *stationv1.Downlink_Token:
		c.takeToken(m.Token) // rotation from the UI: log in with it next time
	case *stationv1.Downlink_Welcome:
		// The hub repeats Welcome as a keepalive. For receiving it is an ordinary message,
		// while the handler only cares about a new config; its clock is read every time.
		c.serverTime(m.Welcome)
		if !sameWelcome(welcome, m.Welcome) {
			welcome = m.Welcome
			c.handler.Welcome(welcome)
		}
	}
	return welcome
}

// pair is the pairing stream: the station's code until an admin approves it in the hub UI (the hub repeats it
// as a pulse and once more with voice), then the token and a reconnect with it (errPaired).
func (c *Client) pair(a *attempt, code *stationv1.PairingCode) error {
	if c.cfg.Pairing == nil {
		return errors.New("hub sent a pairing code, but the station did not ask for pairing")
	}
	for {
		if code != nil {
			c.cfg.Pairing.PairingCode(code)
		}
		msg, err := a.receive()
		if err != nil {
			return fmt.Errorf("pairing: %w", err)
		}
		if t := msg.GetToken(); t != nil {
			c.takeToken(t)
			return errPaired
		}
		code = msg.GetPairing()
	}
}

// takeToken takes the station token from the hub: into memory right away (the next connection uses it),
// to disk through the pairing handler. If it is not written, the speaker lives with it until a restart, and after
// that asks to be paired again.
func (c *Client) takeToken(t *stationv1.StationToken) {
	if t.GetToken() == "" {
		return
	}
	c.token.Store(t.GetToken())
	if c.cfg.Pairing == nil {
		return
	}
	if err := c.cfg.Pairing.NewToken(t); err != nil {
		c.log.Error("hub token not saved: the station keeps it in memory until restart", "err", err)
	}
}

// Token is the token the station logs in with next time.
func (c *Client) Token() string {
	t, _ := c.token.Load().(string)
	return t
}

// Connected reports whether the stream is open and the hub accepted the station.
func (c *Client) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connected
}

// Send sends a message to the hub (an event, audio, telemetry, a command
// result). An error means the stream is broken (ErrNotConnected if there is none at all).
func (c *Client) Send(msg *stationv1.Uplink) error {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	c.mu.Lock()
	stream, connected := c.stream, c.connected
	c.mu.Unlock()
	if !connected {
		return ErrNotConnected
	}
	return stream.Send(msg)
}

// Event, Telemetry, AudioFrame, Result are helpers on top of Send.
func (c *Client) Event(ev *stationv1.Event) error {
	return c.Send(&stationv1.Uplink{Msg: &stationv1.Uplink_Event{Event: ev}})
}

func (c *Client) Telemetry(t *stationv1.Telemetry) error {
	return c.Send(&stationv1.Uplink{Msg: &stationv1.Uplink_Telemetry{Telemetry: t}})
}

func (c *Client) AudioFrame(f *stationv1.AudioFrame) error {
	return c.Send(&stationv1.Uplink{Msg: &stationv1.Uplink_Audio{Audio: f}})
}

func (c *Client) Result(r *stationv1.CommandResult) error {
	return c.Send(&stationv1.Uplink{Msg: &stationv1.Uplink_Result{Result: r}})
}

// NextCommandID returns unique ids of outgoing commands (timers, LEDs from local
// scenarios).
func (c *Client) NextCommandID() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextCommandID++
	return c.nextCommandID
}

// serverTime passes the hub's clock of a Welcome on (Config.ServerTime).
func (c *Client) serverTime(w *stationv1.Welcome) {
	if c.cfg.ServerTime != nil && w.GetServerTime() != nil {
		c.cfg.ServerTime(w.GetServerTime().AsTime())
	}
}

// sameWelcome reports the same config: server_time in the hub's pulse can be fresh, and comparing the whole message
// counted every pulse as a new Welcome: the handler reset the turn (the ring went dark in "thinking").
func sameWelcome(a, b *stationv1.Welcome) bool {
	a2, b2 := proto.Clone(a).(*stationv1.Welcome), proto.Clone(b).(*stationv1.Welcome)
	a2.ServerTime, b2.ServerTime = nil, nil
	return proto.Equal(a2, b2)
}

// connPath is what the connection attempt managed to do: for the error text.
type connPath struct {
	mu                  sync.Mutex
	dns, remote, failed string
	tls                 bool
}

func (p *connPath) trace() *httptrace.ClientTrace {
	set := func(f func()) { p.mu.Lock(); f(); p.mu.Unlock() }
	return &httptrace.ClientTrace{
		DNSDone: func(i httptrace.DNSDoneInfo) {
			set(func() {
				if i.Err != nil {
					p.failed = "dns: " + i.Err.Error()
					return
				}
				addrs := make([]string, 0, len(i.Addrs))
				for _, a := range i.Addrs {
					addrs = append(addrs, a.String())
				}
				p.dns = strings.Join(addrs, ",")
			})
		},
		ConnectDone: func(_, addr string, err error) {
			set(func() {
				if err != nil {
					p.failed = "connect " + addr + ": " + err.Error()
				}
			})
		},
		TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
			set(func() {
				p.tls = err == nil
				if err != nil {
					p.failed = "tls: " + err.Error()
				}
			})
		},
		GotConn: func(i httptrace.GotConnInfo) {
			set(func() {
				if i.Conn != nil {
					p.remote = i.Conn.RemoteAddr().String()
				}
			})
		},
	}
}

func (p *connPath) String() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return fmt.Sprintf("dns=%s remote=%s tls=%v failed=%q", p.dns, p.remote, p.tls, p.failed)
}
