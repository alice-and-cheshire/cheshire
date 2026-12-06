package main

import (
	"io"
	"log/slog"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/station/platform"
)

// Mini: no display and no sensor: the daemon gets neither a screen nor a sensor path, and the clock
// loop does not start (it used to complain on every start about missing segments).
func TestHardwareFollowsPlatform(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	mini := openHardware(platform.Platform{Name: platform.Mini}, log)
	if mini.screen != nil || mini.lightSensor != "" {
		t.Fatalf("Mini: %+v", mini)
	}
	d := newDaemon(daemonConfig{log: log, aud: &fakeAudio{}, hw: mini})
	if d.clock.HasScreen() {
		t.Fatal("the Mini got a screen")
	}
	midi := openHardware(platform.Platform{Name: platform.Midi, ClockDisplay: true, LightSensor: true}, log)
	if midi.screen == nil || midi.lightSensor == "" {
		t.Fatalf("Midi: %+v", midi)
	}
}
