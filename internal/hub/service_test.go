package hub

import (
	"context"
	"testing"
	"time"

	hubv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/hub/v1"
	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/turnlog"
)

// ListStations: stations in registry order; a connected one has its firmware, connection time and
// the duration of its last turn, a disconnected one only its name and room.
func TestListStations(t *testing.T) {
	h, _, _ := newUIHub(t)
	h.c.rememberLastTurn(testDevice, turnlog.Turn{Route: "agent", Timing: turnlog.Timings{TotalMS: 1500}})
	resp, err := NewService(h).ListStations(context.Background(), &hubv1.ListStationsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Stations) != 2 {
		t.Fatalf("stations: %+v", resp.Stations)
	}
	off, on := resp.Stations[0], resp.Stations[1]
	if off.DeviceId != "OFFLINE" || off.Name != "Кухня" || off.Room != "kitchen" || off.Online ||
		off.FirmwareVersion != "" || off.ConnectedSince != nil || off.LastTurnLatency != nil {
		t.Fatalf("offline: %+v", off)
	}
	if on.DeviceId != testDevice || !on.Online || on.FirmwareVersion != "20261120-1" || on.ConnectedSince == nil ||
		on.LastTurnLatency.AsDuration() != 1500*time.Millisecond {
		t.Fatalf("connected: %+v", on)
	}
}

// No fingerprint: a station with an active voiceprint model simply did not get enough voice; one
// without it cannot tell voices apart at all.
func TestNoPrintPhrase(t *testing.T) {
	h, _, _ := newUIHub(t)
	if got := h.turn.voices.noPrintPhrase(testDevice); got != phraseVoiceNoPrint {
		t.Fatalf("without telemetry: %q", got)
	}
	h.c.recordTelemetry(testDevice, &stationv1.Telemetry{Models: []*stationv1.ModelStatus{
		{Name: "voiceprint", State: stationv1.ModelState_MODEL_STATE_FAILED}}}, time.Now())
	if got := h.turn.voices.noPrintPhrase(testDevice); got != phraseVoiceNoPrint {
		t.Fatalf("model not working: %q", got)
	}
	h.c.recordTelemetry(testDevice, &stationv1.Telemetry{Models: []*stationv1.ModelStatus{
		{Name: "alisa", State: stationv1.ModelState_MODEL_STATE_ACTIVE},
		{Name: "voiceprint", State: stationv1.ModelState_MODEL_STATE_ACTIVE}}}, time.Now())
	if got := h.turn.voices.noPrintPhrase(testDevice); got != phraseVoiceShort {
		t.Fatalf("model working: %q", got)
	}
}

// New without a router panics with its name: only NewTurnRouter builds the session layer.
func TestNewNeedsRouter(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("New built a hub without Deps.Router")
		}
	}()
	New(discardLog(), Config{}, Deps{})
}
