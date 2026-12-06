// update.go — distributing updates to speakers through S3 (MinIO): a bundle of the station binaries
// is published to a bucket (make update-publish), with an ed25519-signed manifest next to it. The
// hub polls the manifest (at start + every 5 minutes) and sends UpdateAvailable to stations whose
// firmware_version is older than the bundle; the speaker downloads the bundle itself from the
// direct link in the manifest, checks the signature with the built-in key and updates. Newer only:
// "different" meant both rollbacks (a speaker with firmware from tomorrow's build got yesterday's
// bundle) and updating a developer's dev build over what they are debugging right now.
//
// Public access to the bucket is justified by the signature: the speaker rejects a tampered bundle
// (ed25519), and the manifest holds no secrets.
//
// The hub sees distribution through its port (hub.Updates); main builds and starts it.
package updates

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
	"github.com/alice-and-cheshire/cheshire/internal/telemetry"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// Session — a station's live session as distribution sees it: whose it is, what firmware, sending a
// command and bookkeeping of offers (when which version was offered to it; a new session starts from
// scratch). An alias of an unnamed interface: the hub declares the same interface on its side
// (hub.Updates), and its sessions fit here without a shared package.
type Session = interface {
	Station() *stations.Station
	Firmware() string
	Send(*stationv1.Downlink) error
	OfferDue(version string, now time.Time, every time.Duration) bool
	ForgetOffer(version string)
}

// reofferAfter — offering the same version again. Downloading the bundle takes minutes: a station
// that got the command again while downloading started a second install over the first.
const reofferAfter = 5 * time.Minute

// manifestJSON — the contents of manifest.json (cmd/update-key sign plus the link to the bundle
// itself; make update-publish adds it).
type manifestJSON struct {
	Version   string `json:"version"`
	URL       string `json:"url"`
	SHA256Hex string `json:"sha256"`
	Signature string `json:"signature"` // ed25519 over sha256
}

// Bundle — the current update bundle: everything for UpdateAvailable.
type Bundle struct {
	Version   string
	URL       string
	SHA256    []byte
	Signature []byte
}

// ErrNoBundle — there is no manifest yet or it is temporarily unavailable: updates are not
// offered, the errors are not fatal.
var ErrNoBundle = errors.New("hub: update bundle unavailable")

// manifestTimeout — the ceiling of one manifest request.
const manifestTimeout = 15 * time.Second

// fetchBundle — fetches and parses the manifest.
func fetchBundle(ctx context.Context, client *http.Client, manifestURL string) (*Bundle, error) {
	ctx, cancel := context.WithTimeout(ctx, manifestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifestURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("manifest: status %s", resp.Status)
	}
	var m manifestJSON
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&m); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	sum, err := hex.DecodeString(m.SHA256Hex)
	if err != nil || len(sum) != sha256.Size {
		return nil, errors.New("manifest: invalid sha256")
	}
	sig, err := hex.DecodeString(m.Signature)
	if err != nil || len(sig) != 64 {
		return nil, errors.New("manifest: invalid signature")
	}
	if m.Version == "" || m.URL == "" {
		return nil, errors.New("manifest: no version or link")
	}
	return &Bundle{Version: m.Version, URL: m.URL, SHA256: sum, Signature: sig}, nil
}

// pollPeriod — polling the manifest. It was 10 s (the OTA loop "pushed → updated" before your eyes),
// but new stations get the offer on Connect and connected ones with the next tick: five minutes of
// waiting for a fresh publication are cheaper than 8640 requests a day.
const pollPeriod = 5 * time.Minute

// Updates — update distribution: the current bundle from the S3 manifest and offers to stations
// whose firmware is older. From the session layer it needs only the list of live sessions (Start);
// the offer goes to the session itself (Session.Send).
type Updates struct {
	log     *slog.Logger
	metrics *telemetry.Metrics
	// tracer — the hub's tracer: the ota.offer span stays a hub span.
	tracer trace.Tracer
	// sessions — live sessions (Start).
	sessions func() []Session

	mu     sync.Mutex
	bundle *Bundle // the current bundle; nil means the manifest has not been received yet
}

// New — distribution without a bundle: until Start gets the manifest, there is nothing to offer.
func New(log *slog.Logger, metrics *telemetry.Metrics, tracer trace.Tracer) *Updates {
	return &Updates{log: log, metrics: metrics, tracer: tracer, sessions: func() []Session { return nil }}
}

// Start — background polling of the manifest: right away and every pollPeriod; sessions — the hub's
// live sessions. A fresh publication goes to connected stations without them reconnecting. A store
// that went away does not break polling: the last bundle stays. An empty URL (UPDATE_MANIFEST_URL
// not set) means updates are off.
func (u *Updates) Start(ctx context.Context, manifestURL string, sessions func() []Session) {
	if manifestURL == "" {
		return
	}
	u.sessions = sessions
	client := &http.Client{Timeout: manifestTimeout}
	go func() {
		u.refresh(ctx, client, manifestURL)
		t := time.NewTicker(pollPeriod)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				u.refresh(ctx, client, manifestURL)
			}
		}
	}()
}

// refresh — one poll: a fresh bundle and an offer to everyone older than it.
func (u *Updates) refresh(ctx context.Context, client *http.Client, manifestURL string) {
	b, err := fetchBundle(ctx, client, manifestURL)
	if err != nil {
		u.metrics.Ops().AddManifestFailure(ctx)
		u.log.Warn("update manifest unavailable", "err", err)
		return
	}
	u.mu.Lock()
	old := u.bundle
	u.bundle = b
	u.mu.Unlock()
	u.metrics.Ops().SetBundleVersion(ctx, b.Version)
	if old == nil || old.Version != b.Version {
		u.log.Info("update bundle", "version", b.Version, "url", b.URL)
	}
	// The same bundle is a reason too: a station's firmware may not have updated (a transient
	// download failure the hub did not see), and the polling tick pushes it again; offerDue keeps the rate.
	u.offerToOutdated(ctx)
}

// offerToOutdated — offers the bundle to connected stations whose firmware is older.
func (u *Updates) offerToOutdated(ctx context.Context) {
	for _, s := range u.sessions() {
		u.Offer(ctx, s)
	}
}

// Offer — offers the station the bundle if it is newer than its firmware and it is time (no more
// often than reofferAfter): outdated firmware gets it right on connect, without waiting for the polling tick.
func (u *Updates) Offer(ctx context.Context, s Session) {
	cmd := u.offer(s.Firmware())
	if cmd == nil {
		return
	}
	want := cmd.GetUpdate().GetVersion()
	if !s.OfferDue(want, time.Now(), reofferAfter) {
		return
	}
	st, fw := s.Station(), s.Firmware()
	_, span := u.tracer.Start(ctx, "ota.offer")
	defer span.End()
	span.SetAttributes(attribute.String("cheshire.station", st.Name), attribute.String("cheshire.firmware", fw),
		attribute.String("cheshire.bundle", want))
	u.log.Info("update available for station", "device", st.DeviceID, "have", fw, "want", want)
	if err := s.Send(&stationv1.Downlink{Msg: &stationv1.Downlink_Command{Command: cmd}}); err != nil {
		u.log.Warn("update offer not delivered", "device", st.DeviceID, "err", err)
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return
	}
	u.metrics.Ops().AddUpdateOffer(ctx, st.Name)
}

// ErrNothingToOffer — the station's firmware is not older than the bundle (or there is no bundle).
// Russian: the UI shows it verbatim.
var ErrNothingToOffer = errors.New("предлагать нечего: прошивка не старше бандла")

// OfferNow — offers the bundle now (a request from the UI): the pause between repeats (OfferDue)
// does not apply here.
func (u *Updates) OfferNow(ctx context.Context, s Session) error {
	cmd := u.offer(s.Firmware())
	if cmd == nil {
		return ErrNothingToOffer
	}
	s.ForgetOffer(cmd.GetUpdate().GetVersion())
	u.Offer(ctx, s)
	return nil
}

// offer — the update command for a station whose firmware is older than the bundle; nil if there is
// nothing to offer (no bundle, the firmware is not older or not comparable).
func (u *Updates) offer(fwVersion string) *stationv1.Command {
	u.mu.Lock()
	b := u.bundle
	u.mu.Unlock()
	if b == nil || !versionNewer(b.Version, fwVersion) {
		return nil
	}
	return updateCommand(b)
}

// Bundle — the current bundle's version; "" if the manifest has not been received yet.
func (u *Updates) Bundle() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.bundle == nil {
		return ""
	}
	return u.bundle.Version
}

// reVersion — the build version "YYYYMMDD-N" (make update-publish VERSION=20261025-1).
var reVersion = regexp.MustCompile(`^(\d{8})-(\d+)$`)

// parseVersion — (date, build number within the day); ok=false means the version is not from a
// publication (dev, test, empty): a developer built that firmware, and OTA does not touch it.
func parseVersion(v string) (date, build int, ok bool) {
	m := reVersion.FindStringSubmatch(v)
	if m == nil {
		return 0, 0, false
	}
	date, err1 := strconv.Atoi(m[1])
	build, err2 := strconv.Atoi(m[2])
	return date, build, err1 == nil && err2 == nil
}

// Newer — bundle is strictly newer than have; both versions must be publications. As numbers, not
// strings: "20261025-10" is newer than "20261025-9".
func (u *Updates) Newer(bundle, have string) bool { return versionNewer(bundle, have) }

// versionNewer — the same without distribution.
func versionNewer(bundle, have string) bool {
	bd, bb, ok1 := parseVersion(bundle)
	hd, hb, ok2 := parseVersion(have)
	if !ok1 || !ok2 {
		return false
	}
	return bd > hd || bd == hd && bb > hb
}

// updateCommand — the update command for a specific bundle.
func updateCommand(b *Bundle) *stationv1.Command {
	return &stationv1.Command{
		Kind: &stationv1.Command_Update{Update: &stationv1.UpdateAvailable{
			Version:   b.Version,
			Url:       b.URL,
			Sha256:    b.SHA256,
			Signature: b.Signature,
		}},
	}
}
