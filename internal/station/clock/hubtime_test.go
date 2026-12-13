package clock

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func testHubTime(now *time.Time) (*HubTime, *bytes.Buffer) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	return NewHubTime(log, func() time.Time { return *now }), &buf
}

// Issue #6: the station's clock is behind the hub's by 70 s: the face follows the hub, and a WARN says so.
func TestHubTimeCorrectsAndWarns(t *testing.T) {
	local := time.Date(2026, 12, 13, 14, 8, 50, 0, time.UTC)
	h, log := testHubTime(&local)
	hub := local.Add(70 * time.Second)
	corr, ok := h.Observe(hub)
	if !ok || corr != 70*time.Second {
		t.Fatalf("correction %v %v", corr, ok)
	}
	if !strings.Contains(log.String(), "station clock differs") || !strings.Contains(log.String(), "offset=1m10s") {
		t.Fatalf("no WARN: %q", log.String())
	}
	// The next pulse with the same skew is not reported again.
	log.Reset()
	local = local.Add(30 * time.Second)
	if corr, ok := h.Observe(hub.Add(30 * time.Second)); !ok || corr != 70*time.Second || log.Len() != 0 {
		t.Fatalf("pulse: %v %v, log %q", corr, ok, log.String())
	}
	// An hour later it is.
	local = local.Add(time.Hour)
	if h.Observe(hub.Add(time.Hour + 30*time.Second)); log.Len() == 0 {
		t.Fatal("skew not reported again after an hour")
	}
}

// A small difference is the network: the station keeps its own clock and nothing is logged.
func TestHubTimeSmallOffsetIgnored(t *testing.T) {
	local := time.Date(2026, 12, 13, 14, 8, 50, 0, time.UTC)
	h, log := testHubTime(&local)
	if corr, ok := h.Observe(local.Add(-1500 * time.Millisecond)); !ok || corr != 0 || log.Len() != 0 {
		t.Fatalf("correction %v %v, log %q", corr, ok, log.String())
	}
	// 10 s off: corrected, below the WARN threshold.
	local = local.Add(time.Minute)
	if corr, _ := h.Observe(local.Add(10 * time.Second)); corr != 10*time.Second || log.Len() != 0 {
		t.Fatalf("correction %v, log %q", corr, log.String())
	}
}

// An older hub repeats its connect-time Welcome as the pulse: a repeated server_time is stale and
// must not drag the face back by the session's age.
func TestHubTimeIgnoresRepeatedServerTime(t *testing.T) {
	local := time.Date(2026, 12, 13, 14, 0, 0, 0, time.UTC)
	h, _ := testHubTime(&local)
	connect := local
	if corr, ok := h.Observe(connect); !ok || corr != 0 {
		t.Fatalf("connect: %v %v", corr, ok)
	}
	local = local.Add(2 * time.Hour)
	if corr, ok := h.Observe(connect); ok || corr != 0 {
		t.Fatalf("stale pulse counted: %v %v", corr, ok)
	}
	if corr, ok := h.Observe(time.Time{}); ok || corr != 0 {
		t.Fatal("zero server_time counted")
	}
	var nilH *HubTime
	if c, ok := nilH.Observe(local); ok || c != 0 || nilH.Correction() != 0 {
		t.Fatal("nil tracker")
	}
}

// The face shows the hub's minute and zone; a timer's countdown stays on the station's clock.
func TestClockFaceFollowsHub(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip(err)
	}
	scr := &fakeScreen{}
	c := NewController(ControllerConfig{Screen: scr, Location: time.UTC})
	c.SetLocation(berlin)
	c.SetLocation(nil) // an empty zone from an older hub changes nothing
	c.SetFaceCorrection(70 * time.Second)
	station := time.Date(2026, 12, 13, 14, 8, 55, 0, time.UTC) // the hub says 14:10:05 UTC
	if err := c.tick(station); err != nil {
		t.Fatal(err)
	}
	if !scr.clock || scr.hh != 15 || scr.mm != 10 {
		t.Fatalf("clock: %02d:%02d", scr.hh, scr.mm)
	}
	c.StartTimer("t1", station.Add(90*time.Second))
	if err := c.tick(station); err != nil {
		t.Fatal(err)
	}
	if scr.clock || !sameLit(scr.lit, StaticText("01:30")) {
		t.Fatal("the countdown moved with the face correction")
	}
}

func sameLit(a, b map[string]struct{}) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if _, ok := b[k]; !ok {
			return false
		}
	}
	return true
}
