package main

import (
	"context"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/hub"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
)

// Turn context for MCP: the turn's station and person, home time zone and language; empty outside a turn.
func TestTurnMeta(t *testing.T) {
	if got := turnMetaOf(nil, "", "", false, time.UTC); !got.Empty() || got.Language != "" {
		t.Fatalf("outside a turn: %+v", got)
	}
	st := &stations.Station{DeviceID: "STATION-1", Name: "Спальня", Room: "bedroom"}
	got := turnMetaOf(st, "p1", "Глаша", true, time.UTC)
	if got.DeviceID != "STATION-1" || got.Station != "Спальня" || got.Room != "bedroom" || got.PersonID != "p1" ||
		got.Person != "Глаша" || !got.Child || got.TimeZone != "UTC" || got.Language != "ru" {
		t.Fatalf("turn: %+v", got)
	}
	if got := turnMetaOf(st, "", "", false, nil); got.TimeZone != "" || got.Language != "ru" {
		t.Fatalf("no time zone: %+v", got)
	}
}

// The hub's stations as music sees them: the registry in order, the hub's live sessions, the turn's station and person.
func TestMusicStations(t *testing.T) {
	reg, err := stations.ParseRegistry("STATION-1:Спальня:bedroom:tok;STATION-2:Кухня:kitchen:tok")
	if err != nil {
		t.Fatal(err)
	}
	cfg := hub.Config{VoiceDir: t.TempDir()}
	deps := hub.Deps{Stations: reg}
	deps.Quiet = quietOf(quiet(), cfg, deps).build
	router := hub.NewTurnRouter(quiet(), cfg, deps)
	deps.Router = router
	ms := musicStations{reg: reg, hub: hub.New(quiet(), cfg, deps), router: router}
	if list := ms.List(); len(list) != 2 || list[0].DeviceID != "STATION-1" || list[1].Name != "Кухня" {
		t.Fatalf("stations: %+v", list)
	}
	if ms.Online("STATION-1") != nil {
		t.Fatal("station without a session is online")
	}
	if ms.TurnDevice(context.Background()) != "" || ms.TurnPerson(context.Background()) != "" {
		t.Fatal("turn without station and person")
	}
	if _, ok := ms.Person("nope"); ok {
		t.Fatal("someone else's profile")
	}
	if meta := turnMeta(router, time.UTC)(context.Background()); !meta.Empty() {
		t.Fatalf("outside a turn: %+v", meta)
	}
}

// The hub builds quiet (hub.Deps.Quiet) and main starts its schedule: a window over the whole day
// turns do-not-disturb on right after Start.
func TestStationQuietStart(t *testing.T) {
	reg, err := stations.ParseRegistry("STATION-1:Спальня:bedroom:tok")
	if err != nil {
		t.Fatal(err)
	}
	cfg := hub.Config{VoiceDir: t.TempDir(), DNDSchedule: map[string]hub.DNDWindow{"bedroom": {From: 0, To: 24 * 60}}}
	deps := hub.Deps{Stations: reg}
	silence := quietOf(quiet(), cfg, deps)
	deps.Quiet = silence.build
	hub.NewTurnRouter(quiet(), cfg, deps)
	if silence.q.DNDOn("STATION-1") {
		t.Fatal("mode on before Start")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	silence.Start(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for !silence.q.DNDOn("STATION-1") {
		if time.Now().After(deadline) {
			t.Fatal("the schedule did not turn the mode on")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
