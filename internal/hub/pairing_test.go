package hub

import (
	"context"
	"errors"
	"io"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	stationv1connect "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1/stationv1connect"
	"github.com/alice-and-cheshire/cheshire/internal/hub/pairing"
	"github.com/alice-and-cheshire/cheshire/internal/station/identity"
	"github.com/alice-and-cheshire/cheshire/internal/station/session"
	"github.com/alice-and-cheshire/cheshire/internal/stations"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
)

// Pairing from the UI on a real hub: a station without a token gets a code, the admin approves it,
// the station logs in with the issued token; a rotation goes to it over the stream, a revocation
// drops the session and sends it back to pairing. A station with the old token logs in as before.

// memRegistry — an in-memory registry that can be edited (as from the store).
type memRegistry struct {
	mu   sync.Mutex
	list []stations.Record
}

func (m *memRegistry) LoadStations() ([]stations.Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.list), nil
}

func (m *memRegistry) SaveStations(list []stations.Record) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.list = slices.Clone(list)
	return nil
}

// trustLoopback — the proxy in front of the hub in tests: the stream comes from 127.0.0.1, and the
// hub reads its X-Forwarded-For (the station's address behind the proxy) as behind Envoy with
// CHESHIRE_TRUSTED_PROXIES.
var trustLoopback = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}

// pairingHub — a hub with an editable registry that already has station testDevice with an old
// token, and with pairing.
func pairingHub(t *testing.T) (*Hub, *stations.Registry, *stations.Pairings, string) {
	t.Helper()
	reg, err := stations.NewRegistry("", &memRegistry{list: []stations.Record{
		{DeviceID: testDevice, Name: "Спальня", Room: "bedroom", TokenHash: stations.HashToken(testToken)}}})
	if err != nil {
		t.Fatal(err)
	}
	pairs := stations.NewPairings(reg)
	h := newTestHubWith(discardLog(), Config{}, Deps{Stations: reg, Pairing: pairing.New(discardLog(), pairs, nil, trustLoopback)})
	return h, reg, pairs, serveHub(t, h)
}

// errTokenChanged — the reason a session is dropped in tests (in the hub the registry page gives it).
var errTokenChanged = errors.New("token changed")

// dialStation — a station stream: the token (empty — no header) and the address behind the proxy.
func dialStation(t *testing.T, ctx context.Context, addr, token, forwardedFor string) stationv1connect.StationServiceConnectClientStream {
	t.Helper()
	svc := stationv1connect.NewStationServiceClient(connect.NewClient(
		connecthttp.NewTransport(h2cClient(), addr, connecthttp.WithGRPC())))
	callCtx, info := connect.NewClientContext(ctx)
	if token != "" {
		info.RequestHeader().Set("authorization", "Bearer "+token)
	}
	if forwardedFor != "" {
		info.RequestHeader().Set("X-Forwarded-For", forwardedFor)
	}
	stream, err := svc.Connect(callCtx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stream.Close() })
	return stream
}

func sendHello(t *testing.T, s stationv1connect.StationServiceConnectClientStream, hello *stationv1.Hello) *stationv1.Downlink {
	t.Helper()
	if err := s.Send(&stationv1.Uplink{Msg: &stationv1.Uplink_Hello{Hello: hello}}); err != nil {
		t.Fatal(err)
	}
	first, err := s.Receive()
	if err != nil {
		t.Fatalf("the hub's first answer: %v", err)
	}
	return first
}

func pairingHello(id string) *stationv1.Hello {
	return &stationv1.Hello{DeviceId: id, Platform: "yandexmini", Model: "Board Y", FirmwareVersion: "20261206-1", Pairing: true}
}

func TestPairingEndToEnd(t *testing.T) {
	h, reg, pairs, addr := pairingHub(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// A new station without a token: a code instead of Welcome, in the UI list with the address from
	// the trusted proxy's X-Forwarded-For.
	pairStream := dialStation(t, ctx, addr, "", "198.51.100.66, 192.0.2.50") // left of the client is its forgery
	code := sendHello(t, pairStream, pairingHello("NEW-1")).GetPairing().GetCode()
	if len(code) != 6 {
		t.Fatalf("code %q", code)
	}
	pending := pairs.List()
	if len(pending) != 1 || pending[0].DeviceID != "NEW-1" || pending[0].Peer != "192.0.2.50" || pending[0].Known {
		t.Fatalf("requests: %+v", pending)
	}
	if h.c.snapshotSession("NEW-1") != nil {
		t.Fatal("a station without a token became a session")
	}
	wrong := code[:5] + string(rune('0'+(code[5]-'0'+1)%10))
	if err := pairs.Approve("NEW-1", wrong, "", ""); !errors.Is(err, stations.ErrBadCode) {
		t.Fatalf("wrong code: %v", err)
	}
	if err := pairs.Approve("NEW-1", code, "Кухня", "kitchen"); err != nil {
		t.Fatal(err)
	}
	msg, err := pairStream.Receive()
	if err != nil {
		t.Fatal(err)
	}
	token := msg.GetToken()
	if token.GetStationName() != "Кухня" || token.GetRoom() != "kitchen" || token.GetToken() == "" {
		t.Fatalf("token: %v", token)
	}
	if _, err := pairStream.Receive(); !errors.Is(err, io.EOF) {
		t.Fatalf("the pairing stream did not end: %v", err)
	}

	// Logging in with the issued token is an ordinary session.
	live := dialStation(t, ctx, addr, token.GetToken(), "")
	if w := sendHello(t, live, pairingHello("NEW-1")).GetWelcome(); w.GetStationName() != "Кухня" || w.GetRoom() != "kitchen" {
		t.Fatalf("Welcome: %v", w)
	}
	waitFor(t, "session NEW-1", func() bool { return h.c.snapshotSession("NEW-1") != nil })

	// While the station is connected with its token, a tokenless request for its device_id is
	// refused: otherwise a stranger who knows the id would look like its re-pairing in the UI.
	twin := dialStation(t, ctx, addr, "", "")
	if err := twin.Send(&stationv1.Uplink{Msg: &stationv1.Uplink_Hello{Hello: pairingHello("NEW-1")}}); err != nil {
		t.Fatal(err)
	}
	if _, err := twin.Receive(); connectCode(err) != connect.CodeFailedPrecondition {
		t.Fatalf("request from a double of a connected station: %v", err)
	}
	if len(pairs.List()) != 0 {
		t.Fatal("the double got into the requests")
	}

	// Rotation: the new token does not go over the stream; the session with the old one is dropped,
	// and the station with the old token asks for pairing again, as a known one.
	rotated, err := reg.RotateStationToken("NEW-1")
	if err != nil {
		t.Fatal(err)
	}
	h.Link("NEW-1").Kill(errTokenChanged)
	waitFor(t, "session NEW-1 dropped", func() bool { return h.c.snapshotSession("NEW-1") == nil })
	for {
		msg, err := live.Receive()
		if err != nil {
			break
		}
		if msg.GetToken() != nil {
			t.Fatalf("the token went over the stream: %v", msg)
		}
	}
	again := dialStation(t, ctx, addr, token.GetToken(), "")
	if sendHello(t, again, pairingHello("NEW-1")).GetPairing() == nil {
		t.Fatal("the station with the old token did not ask for pairing")
	}
	if p := pairs.List(); len(p) != 1 || !p[0].Known {
		t.Fatalf("requests after the rotation: %+v", p)
	}
	_ = again.Close()
	waitFor(t, "the request of the gone stream removed", func() bool { return len(pairs.List()) == 0 })

	// Revocation: logging in with the last token also leads to pairing.
	if err := reg.RevokeStationToken("NEW-1"); err != nil {
		t.Fatal(err)
	}
	third := dialStation(t, ctx, addr, rotated, "")
	if sendHello(t, third, pairingHello("NEW-1")).GetPairing() == nil {
		t.Fatal("the revoked station did not ask for pairing")
	}
}

// The old path does not change: a station with a token from the registry logs in as before, old
// firmware with a wrong token is refused, and a hub without pairing refuses those who ask for it too.
func TestPairingOldPaths(t *testing.T) {
	_, reg, pairs, addr := pairingHub(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	old := dialStation(t, ctx, addr, testToken, "")
	if sendHello(t, old, &stationv1.Hello{DeviceId: testDevice}).GetWelcome() == nil {
		t.Fatal("the station with the old token did not log in")
	}
	stranger := dialStation(t, ctx, addr, "wrong", "")
	if err := stranger.Send(helloUplink()); err != nil {
		t.Fatal(err)
	}
	if _, err := stranger.Receive(); connectCode(err) != connect.CodeUnauthenticated {
		t.Fatalf("old firmware with a wrong token: %v", err)
	}
	if len(pairs.List()) != 0 {
		t.Fatal("old firmware got into the requests")
	}

	plain := newTestHub(discardLog(), Config{}, reg)
	asks := dialStation(t, ctx, serveHub(t, plain), "", "")
	if err := asks.Send(&stationv1.Uplink{Msg: &stationv1.Uplink_Hello{Hello: pairingHello("NEW-2")}}); err != nil {
		t.Fatal(err)
	}
	if _, err := asks.Receive(); connectCode(err) != connect.CodeUnauthenticated {
		t.Fatalf("hub without pairing: %v", err)
	}
}

// pairingStation — pairing as a real station client sees it: codes and tokens, the token into the
// identity file, as in cheshired.
type pairingStation struct {
	recordingStation
	file   string
	mu     sync.Mutex
	codes  []string
	tokens []string
}

func (p *pairingStation) PairingCode(c *stationv1.PairingCode) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.codes = append(p.codes, c.GetCode())
}

func (p *pairingStation) NewToken(t *stationv1.StationToken) error {
	p.mu.Lock()
	p.tokens = append(p.tokens, t.GetToken())
	p.mu.Unlock()
	return identity.Save(p.file, t.GetToken())
}

func (p *pairingStation) codeCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.codes)
}

func (p *pairingStation) lastCode() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.codes) == 0 {
		return ""
	}
	return p.codes[len(p.codes)-1]
}

func (p *pairingStation) welcomed() int {
	p.recordingStation.mu.Lock()
	defer p.recordingStation.mu.Unlock()
	return p.recordingStation.welcomes
}

// A real station client without a token: code, approval, the token in the file, a session with it;
// a token change in the UI (the session dropped) sends the station back to pairing, and the second
// pairing rewrites the file.
func TestPairingRealStation(t *testing.T) {
	h, reg, pairs, addr := pairingHub(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	st := &pairingStation{file: filepath.Join(t.TempDir(), "identity", "token")}
	cl, err := session.Connect(ctx, session.Config{
		BaseURL: addr, Hello: &stationv1.Hello{DeviceId: "NEW-9", Platform: "cucumber"}, Pairing: st,
		BackoffMin: 10 * time.Millisecond, BackoffMax: 20 * time.Millisecond, HTTPClient: h2cClient(),
	}, st, discardLog())
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = cl.Run(ctx) }()

	waitFor(t, "pairing code", func() bool { return st.lastCode() != "" })
	if cl.Connected() || st.welcomed() != 0 {
		t.Fatal("a station without a token is connected")
	}
	if err := pairs.Approve("NEW-9", st.lastCode(), "Детская", "kids"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session with the issued token", func() bool { return cl.Connected() && st.welcomed() == 1 })
	saved, err := identity.Load(st.file)
	if err != nil || saved == "" || saved != cl.Token() || reg.Auth("NEW-9", saved) == nil {
		t.Fatalf("token in the file %q (%v), the client has %q", saved, err, cl.Token())
	}

	codes := st.codeCount()
	if _, err := reg.RotateStationToken("NEW-9"); err != nil {
		t.Fatal(err)
	}
	h.Link("NEW-9").Kill(errTokenChanged)
	waitFor(t, "a pairing code again", func() bool { return st.codeCount() > codes })
	if p := pairs.List(); len(p) != 1 || !p[0].Known || cl.Connected() || p[0].Peer != "127.0.0.1" {
		t.Fatalf("after the rotation: %+v", p)
	}
	if err := pairs.Approve("NEW-9", st.lastCode(), "Детская", "kids"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "second session", func() bool { return cl.Connected() && st.welcomed() == 2 })
	if got, _ := identity.Load(st.file); got == saved || reg.Auth("NEW-9", got) == nil || got != cl.Token() {
		t.Fatal("the second pairing did not rewrite the token")
	}
}

// The hub does not read a station message larger than maxStationMessage: a tokenless Hello with
// megabytes of text is rejected before pairing.
func TestStationReadLimit(t *testing.T) {
	_, _, pairs, addr := pairingHub(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	big := pairingHello("BIG")
	big.Model = strings.Repeat("x", maxStationMessage+1)
	s := dialStation(t, ctx, addr, "", "")
	_ = s.Send(&stationv1.Uplink{Msg: &stationv1.Uplink_Hello{Hello: big}})
	if _, err := s.Receive(); connectCode(err) != connect.CodeResourceExhausted {
		t.Fatalf("large message: %v", err)
	}
	if len(pairs.List()) != 0 {
		t.Fatal("a large Hello got into the requests")
	}
}
