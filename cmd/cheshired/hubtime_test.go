package main

import (
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

// Issue #6: the hub's zone replaces the station's own, its clock corrects the face when the
// station's is off; an unknown or empty zone keeps the station's.
func TestHubTimeAndZoneFromWelcome(t *testing.T) {
	d, _ := testDaemon(t)
	if _, err := time.LoadLocation("Europe/Berlin"); err != nil {
		t.Skip(err)
	}
	d.Welcome(&stationv1.Welcome{StationName: "Bedroom", TimeZone: "Europe/Berlin"})
	if loc := d.location(); loc == nil || loc.String() != "Europe/Berlin" {
		t.Fatalf("zone %v", loc)
	}
	d.Welcome(&stationv1.Welcome{StationName: "Bedroom", TimeZone: "Nowhere/Atlantis"})
	d.Welcome(&stationv1.Welcome{StationName: "Bedroom"})
	if loc := d.location(); loc.String() != "Europe/Berlin" {
		t.Fatalf("zone replaced by %v", loc)
	}

	d.serverTime(time.Now().Add(70 * time.Second))
	if c := d.hubTime.Correction(); c < 69*time.Second || c > 71*time.Second {
		t.Fatalf("correction %v", c)
	}
	d.serverTime(time.Now())
	if c := d.hubTime.Correction(); c != 0 {
		t.Fatalf("a right clock is corrected by %v", c)
	}
}
