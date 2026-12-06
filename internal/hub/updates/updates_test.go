package updates

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/stations"

	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestVersionOrdering(t *testing.T) {
	for _, c := range []struct {
		bundle, have string
		newer        bool
	}{
		{"20261129-1", "20261123-1", true},
		{"20261129-10", "20261129-9", true}, // as numbers, not strings
		{"20261129-2", "20261129-2", false},
		{"20261123-1", "20261129-1", false}, // rollback
		{"20261129-1", "dev", false},        // a developer build
		{"20261129-1", "", false},
		{"20261129-1", "test", false},
		{"garbage", "20261123-1", false},
	} {
		if got := versionNewer(c.bundle, c.have); got != c.newer {
			t.Errorf("versionNewer(%q, %q) = %v", c.bundle, c.have, got)
		}
	}
}

// manifestServer — the OTA manifest; version changes on the fly.
func manifestServer(t *testing.T, version *atomic.Value, fail *atomic.Bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if fail.Load() {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		_ = json.NewEncoder(w).Encode(manifestJSON{
			Version:   version.Load().(string),
			URL:       "https://minio/bundle.tar.gz",
			SHA256Hex: strings.Repeat("ab", 32),
			Signature: hex.EncodeToString(make([]byte, 64)),
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestFetchBundle(t *testing.T) {
	var v atomic.Value
	v.Store("20261129-1")
	var fail atomic.Bool
	srv := manifestServer(t, &v, &fail)
	b, err := fetchBundle(context.Background(), srv.Client(), srv.URL)
	if err != nil || b.Version != "20261129-1" || len(b.SHA256) != 32 || len(b.Signature) != 64 {
		t.Fatalf("bundle %+v, %v", b, err)
	}
	fail.Store(true)
	if _, err := fetchBundle(context.Background(), srv.Client(), srv.URL); err == nil {
		t.Fatal("502 without an error")
	}
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"version":"1","url":"u","sha256":"zz","signature":"00"}`))
	}))
	defer bad.Close()
	if _, err := fetchBundle(context.Background(), bad.Client(), bad.URL); err == nil {
		t.Fatal("a broken sha256 was accepted")
	}
}

// fakeSession — a session that records the offered updates; offer bookkeeping is like the hub
// session's.
type fakeSession struct {
	st *stations.Station
	fw string

	mu      sync.Mutex
	offers  []string
	offered map[string]time.Time
	down    bool
}

func newFakeSession(id, fw string) *fakeSession {
	return &fakeSession{st: &stations.Station{DeviceID: id, Name: id}, fw: fw, offered: map[string]time.Time{}}
}

func (s *fakeSession) Station() *stations.Station { return s.st }
func (s *fakeSession) Firmware() string           { return s.fw }

func (s *fakeSession) Send(dn *stationv1.Downlink) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.down {
		return errors.New("station not connected")
	}
	if up := dn.GetCommand().GetUpdate(); up != nil {
		s.offers = append(s.offers, up.GetVersion())
	}
	return nil
}

func (s *fakeSession) OfferDue(version string, now time.Time, every time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if at, ok := s.offered[version]; ok && now.Sub(at) < every {
		return false
	}
	s.offered[version] = now
	return true
}

func (s *fakeSession) ForgetOffer(version string) {
	s.mu.Lock()
	delete(s.offered, version)
	s.mu.Unlock()
}

func (s *fakeSession) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.offers)
}

func newTestUpdates(t *testing.T) (*Updates, *tracetest.SpanRecorder) {
	t.Helper()
	spans := tracetest.NewSpanRecorder()
	tp := trace.NewTracerProvider(trace.WithSpanProcessor(spans))
	return New(slog.New(slog.NewTextHandler(io.Discard, nil)), nil, tp.Tracer("test")), spans
}

// Polling: a new bundle goes to an outdated station at once, a repeat of the same version no more
// often than reofferAfter, nothing is offered to a newer station or a dev build, and a failed
// manifest keeps the previous bundle.
func TestRefreshOffersOnlyToOutdated(t *testing.T) {
	u, spans := newTestUpdates(t)
	sess := map[string]*fakeSession{}
	for id, fw := range map[string]string{"OLD": "20261120-1", "NEW": "20261130-1", "DEV": "dev"} {
		sess[id] = newFakeSession(id, fw)
	}
	u.sessions = func() []Session { return []Session{sess["OLD"], sess["NEW"], sess["DEV"]} }
	var v atomic.Value
	v.Store("20261129-1")
	var fail atomic.Bool
	srv := manifestServer(t, &v, &fail)
	ctx := context.Background()

	u.refresh(ctx, srv.Client(), srv.URL)
	if sess["OLD"].count() != 1 || sess["NEW"].count() != 0 || sess["DEV"].count() != 0 {
		t.Fatalf("offers: old %d new %d dev %d", sess["OLD"].count(), sess["NEW"].count(), sess["DEV"].count())
	}
	if ended := spans.Ended(); len(ended) != 1 || ended[0].Name() != "ota.offer" {
		t.Fatalf("spans: %v", ended)
	}
	u.refresh(ctx, srv.Client(), srv.URL) // the same bundle, too early
	if sess["OLD"].count() != 1 {
		t.Fatal("a repeat before reofferAfter: a second install over the first")
	}
	old := sess["OLD"]
	old.mu.Lock()
	old.offered["20261129-1"] = time.Now().Add(-reofferAfter - time.Second)
	old.mu.Unlock()
	u.refresh(ctx, srv.Client(), srv.URL)
	if sess["OLD"].count() != 2 {
		t.Fatal("the station was not pushed again after reofferAfter")
	}
	fail.Store(true)
	u.refresh(ctx, srv.Client(), srv.URL)
	if u.Bundle() != "20261129-1" {
		t.Fatal("a failed manifest wiped the bundle")
	}
	fail.Store(false)
	v.Store("20261131-1")
	u.refresh(ctx, srv.Client(), srv.URL)
	if sess["NEW"].count() != 1 || sess["OLD"].count() != 3 {
		t.Fatalf("new bundle: old %d new %d", sess["OLD"].count(), sess["NEW"].count())
	}
}

// A request from the UI: the pause between repeats does not apply, and there is nothing to offer a
// station newer than the bundle. An undelivered offer goes to the log and the span; the metric does
// not count it.
func TestOfferNow(t *testing.T) {
	u, spans := newTestUpdates(t)
	s := newFakeSession("OLD", "20261120-1")
	if err := u.OfferNow(context.Background(), s); !errors.Is(err, ErrNothingToOffer) {
		t.Fatalf("without a bundle: %v", err)
	}
	u.bundle = &Bundle{Version: "20261129-1", URL: "u", SHA256: make([]byte, 32), Signature: make([]byte, 64)}
	u.Offer(context.Background(), s)
	if err := u.OfferNow(context.Background(), s); err != nil || s.count() != 2 {
		t.Fatalf("now: %v, %d offers", err, s.count())
	}
	if err := u.OfferNow(context.Background(), newFakeSession("NEW", "20261130-1")); err == nil || err.Error() != "предлагать нечего: прошивка не старше бандла" {
		t.Fatalf("newer than the bundle: %v", err)
	}
	down := newFakeSession("DOWN", "20261120-1")
	down.down = true
	u.Offer(context.Background(), down)
	if ended := spans.Ended(); ended[len(ended)-1].Status().Code.String() != "Error" {
		t.Fatalf("an undelivered offer without an error in the span: %v", ended[len(ended)-1].Status())
	}
	if !u.Newer("20261129-1", "20261120-1") || u.Newer("20261129-1", "dev") {
		t.Fatal("Newer")
	}
}

// Polling without a manifest address is off; with an address the first bundle comes at once and
// goes to live sessions.
func TestStart(t *testing.T) {
	u, _ := newTestUpdates(t)
	u.Start(context.Background(), "", nil)
	var v atomic.Value
	v.Store("20261129-1")
	var fail atomic.Bool
	srv := manifestServer(t, &v, &fail)
	s := newFakeSession("OLD", "20261120-1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	u.Start(ctx, srv.URL, func() []Session { return []Session{s} })
	deadline := time.Now().Add(5 * time.Second)
	for s.count() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the first poll did not offer the bundle")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
