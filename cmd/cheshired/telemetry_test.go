package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"testing/fstest"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/station/sysinfo"
)

func telemetryDaemon(t *testing.T) (*daemon, *fakeHub, *fakeAudio) {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	sys := &sysinfo.Reader{
		FS: fstest.MapFS{
			"proc/uptime":  {Data: []byte("3600.00 1.00\n")},
			"proc/loadavg": {Data: []byte("1.25 1 1 1/1 1\n")},
			"sys/lux":      {Data: []byte("0\n")},
		},
		Run:    func(string, ...string) ([]byte, error) { return nil, errors.New("no iw") },
		Statfs: func(string) (uint64, uint64, error) { return 5, 10, nil },
	}
	aud := &fakeAudio{}
	d := newDaemon(daemonConfig{log: log, aud: aud, sys: sys, hw: hardware{lightSensor: "/sys/lux"},
		counters: counters{
			hubReconnects:  func() uint32 { return 3 },
			audiodRestarts: func() uint32 { return 2 },
			logsDropped:    func() uint64 { return 7 },
		}})
	hub := &fakeHub{online: true}
	d.SetSession(hub)
	return d, hub, aud
}

func TestTelemetrySnapshot(t *testing.T) {
	d, hub, _ := telemetryDaemon(t)
	d.setMute(true)
	audioEvents{d}.VolumeChanged(&stationv1.VolumeChanged{Level: 35})
	audioEvents{d}.Stats(&stationv1.AudioStats{Xruns: 4})
	audioEvents{d}.Wake(&stationv1.WakeDetected{TurnId: 3})
	audioEvents{d}.SpeechEnded(&stationv1.SpeechEnded{TurnId: 3, Reason: stationv1.EndReason_END_REASON_NO_SPEECH})

	d.reportTelemetry()
	if len(hub.telemetry) != 1 {
		t.Fatalf("%d reports", len(hub.telemetry))
	}
	tm := hub.telemetry[0]
	if !tm.Muted || tm.Volume != 35 || tm.FalseWakes != 1 || tm.Audio.GetXruns() != 4 {
		t.Fatalf("state: %v", tm)
	}
	if tm.CpuLoad != 1.25 || tm.SystemUptime.AsDuration() != time.Hour || tm.DataFreeBytes != 5 || tm.DataTotalBytes != 10 {
		t.Fatalf("system: %v", tm)
	}
	// 0 lx is a measurement: the sensor is there
	if !tm.IlluminancePresent || tm.IlluminanceRaw != 0 {
		t.Fatalf("illuminance: %v", tm)
	}
	if tm.HubReconnects != 3 || tm.AudiodRestarts != 2 || tm.LogsDropped != 7 || tm.UpdateState != "idle" {
		t.Fatalf("counters: %v", tm)
	}
	// false wakes count "since the last report"
	d.reportTelemetry()
	if hub.telemetry[1].FalseWakes != 0 {
		t.Fatalf("false wakes counted twice: %d", hub.telemetry[1].FalseWakes)
	}
}

// Without a hub no report is collected, and false wakes wait for the next one.
func TestTelemetryOffline(t *testing.T) {
	d, hub, _ := telemetryDaemon(t)
	d.mu.Lock()
	d.falseWakes = 2
	d.mu.Unlock()
	hub.setOnline(false)
	d.reportTelemetry()
	hub.setOnline(true)
	d.reportTelemetry()
	if len(hub.telemetry) != 1 || hub.telemetry[0].FalseWakes != 2 {
		t.Fatalf("reports: %v", hub.telemetry)
	}
}

// A fresh session gets a report right away, not after 30 s.
func TestTelemetryRightAfterWelcome(t *testing.T) {
	d, hub, _ := telemetryDaemon(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go d.runTelemetry(ctx)
	d.Welcome(&stationv1.Welcome{})
	deadline := time.Now().Add(2 * time.Second)
	for {
		hub.mu.Lock()
		n := len(hub.telemetry)
		hub.mu.Unlock()
		if n > 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no report after Welcome")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// No sensor (Mini): illuminance is not "0 lx" but "none".
func TestTelemetryWithoutLightSensor(t *testing.T) {
	d, hub, _ := telemetryDaemon(t)
	d.lightSensor = ""
	d.reportTelemetry()
	if hub.telemetry[0].IlluminancePresent {
		t.Fatal("no sensor, yet present")
	}
}
