package session

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	stationv1connect "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1/stationv1connect"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
)

// scriptHub is a hub that answers every connection by a script: serve decides based on what came in Hello and with
// which token.
type scriptHub struct {
	mu     sync.Mutex
	hellos []*stationv1.Hello
	auths  []string
	serve  func(n int, st stationv1connect.StationServiceConnectServerStream) error
}

func (h *scriptHub) Connect(ctx context.Context, st stationv1connect.StationServiceConnectServerStream) error {
	msg, err := st.Receive()
	if err != nil {
		return err
	}
	info, _ := connect.CallInfoForServerContext(ctx)
	h.mu.Lock()
	h.hellos = append(h.hellos, msg.GetHello())
	h.auths = append(h.auths, info.RequestHeader().Get("authorization"))
	n := len(h.hellos)
	h.mu.Unlock()
	return h.serve(n, st)
}

func (h *scriptHub) seen() ([]*stationv1.Hello, []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]*stationv1.Hello(nil), h.hellos...), append([]string(nil), h.auths...)
}

func serveScript(t *testing.T, h *scriptHub) string {
	t.Helper()
	server := connect.NewServer()
	stationv1connect.RegisterStationServiceHandler(server, h)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server, connecthttp.WithGRPC())
	return newH2CServer(t, mux)
}

// pairer is the pairing handler: codes and tokens; saveErr means the disk did not accept the token.
type pairer struct {
	mu      sync.Mutex
	codes   []*stationv1.PairingCode
	tokens  []string
	saveErr error
}

func (p *pairer) PairingCode(c *stationv1.PairingCode) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.codes = append(p.codes, c)
}

func (p *pairer) NewToken(t *stationv1.StationToken) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tokens = append(p.tokens, t.GetToken())
	return p.saveErr
}

func (p *pairer) counts() (int, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.codes), len(p.tokens)
}

func pairingCode(code string, voice []byte) *stationv1.Downlink {
	return &stationv1.Downlink{Msg: &stationv1.Downlink_Pairing{Pairing: &stationv1.PairingCode{Code: code, Voice: voice}}}
}

func stationToken(tok string) *stationv1.Downlink {
	return &stationv1.Downlink{Msg: &stationv1.Downlink_Token{Token: &stationv1.StationToken{Token: tok, StationName: "Kitchen"}}}
}

func welcomeMsg() *stationv1.Downlink {
	return &stationv1.Downlink{Msg: &stationv1.Downlink_Welcome{Welcome: &stationv1.Welcome{StationName: "Kitchen"}}}
}

func connectFor(t *testing.T, ctx context.Context, addr, token string, p PairingHandler, st Handler) *Client {
	t.Helper()
	cfg := Config{BaseURL: addr, Token: token, Hello: &stationv1.Hello{DeviceId: "NEW-1"},
		BackoffMin: 10 * time.Millisecond, BackoffMax: 20 * time.Millisecond, HTTPClient: h2cClient()}
	if p != nil {
		cfg.Pairing = p
	}
	cl, err := Connect(ctx, cfg, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	return cl
}

// Without a token: Hello with pairing, no header; codes go to the handler; the token goes to the handler and to
// the next connection right away, without a pause.
func TestPairingFlow(t *testing.T) {
	hub := &scriptHub{serve: func(n int, st stationv1connect.StationServiceConnectServerStream) error {
		if n == 1 {
			for _, m := range []*stationv1.Downlink{pairingCode("123456", nil), pairingCode("123456", []byte{1, 2}),
				{Msg: &stationv1.Downlink_Display{Display: &stationv1.DisplayShow{}}}, stationToken("fresh-token")} {
				if err := st.Send(m); err != nil {
					return err
				}
			}
			return nil
		}
		if err := st.Send(welcomeMsg()); err != nil {
			return err
		}
		_, err := st.Receive()
		return err
	}}
	addr := serveScript(t, hub)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p, st := &pairer{}, &stationFake{}
	cl := connectFor(t, ctx, addr, "", p, st)
	go func() { _ = cl.Run(ctx) }()
	waitFor(t, 2*time.Second, func() bool { w, _, _ := st.snapshot(); return w == 1 })
	codes, tokens := p.counts()
	if codes != 2 || tokens != 1 || cl.Token() != "fresh-token" || !cl.Connected() || cl.Reconnects() != 0 {
		t.Fatalf("codes %d, tokens %d, token %q", codes, tokens, cl.Token())
	}
	st.mu.Lock()
	shows := len(st.shows)
	st.mu.Unlock()
	if shows != 0 {
		t.Fatal("a display frame from the pairing stream reached the session handler")
	}
	hellos, auths := hub.seen()
	if !hellos[0].GetPairing() || auths[0] != "" || auths[1] != "Bearer fresh-token" {
		t.Fatalf("hello %v, headers %q", hellos, auths)
	}
}

// Rotation in a live session: the token is in memory right away; if the disk did not accept it, it is still in memory. A station
// without a pairing handler does not set Hello.pairing, and a pairing code is an error of the attempt.
func TestTokenInSessionAndNoPairing(t *testing.T) {
	hub := &scriptHub{serve: func(n int, st stationv1connect.StationServiceConnectServerStream) error {
		first := welcomeMsg()
		if n > 1 {
			first = pairingCode("654321", nil)
		}
		if err := st.Send(first); err != nil {
			return err
		}
		if n == 1 {
			if err := st.Send(stationToken("rotated")); err != nil {
				return err
			}
		}
		_, err := st.Receive()
		return err
	}}
	addr := serveScript(t, hub)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := &pairer{saveErr: errors.New("read-only")}
	cl := connectFor(t, ctx, addr, "old", p, &stationFake{})
	go func() { _ = cl.Run(ctx) }()
	waitFor(t, 2*time.Second, func() bool { return cl.Token() == "rotated" })
	if _, tokens := p.counts(); tokens != 1 {
		t.Fatal("the rotation did not reach the handler")
	}

	plain := connectFor(t, ctx, addr, "", nil, &stationFake{})
	a, err := plain.dial(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer plain.hangUp(a)
	first, err := a.handshake(plain.hello())
	if err != nil || first.GetPairing() == nil {
		t.Fatal(first, err)
	}
	if err := plain.pair(a, first.GetPairing()); err == nil || !strings.Contains(err.Error(), "pairing") {
		t.Fatalf("code without a handler: %v", err)
	}
	hellos, _ := hub.seen()
	if hellos[len(hellos)-1].GetPairing() {
		t.Fatal("a station without a handler said it can pair")
	}
}
