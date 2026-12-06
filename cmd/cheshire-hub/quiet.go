package main

// quiet.go — station quiet (internal/hub/quiet): do-not-disturb, noise and the sleep timer over
// the hub's session layer. The hub builds it itself (hub.Deps.Quiet) because it needs the hub's
// sessions; main starts the do-not-disturb schedule (stationQuiet.Start).

import (
	"context"
	"log/slog"

	"github.com/alice-and-cheshire/cheshire/internal/hub"
	hubquiet "github.com/alice-and-cheshire/cheshire/internal/hub/quiet"
)

// stationQuiet — station quiet: its settings, and the quiet itself once the hub has built it (build).
type stationQuiet struct {
	c hubquiet.Config
	q *hubquiet.Quiet
}

// quietOf — quiet from the hub's settings, with its registry, metrics and music from deps.
func quietOf(log *slog.Logger, cfg hub.Config, deps hub.Deps) *stationQuiet {
	sched := make(map[string]hubquiet.Window, len(cfg.DNDSchedule))
	for k, w := range cfg.DNDSchedule {
		sched[k] = hubquiet.Window{From: w.From, To: w.To}
	}
	return &stationQuiet{c: hubquiet.Config{Log: log, Metrics: deps.Metrics, Stations: deps.Stations,
		VolumeCap: cfg.DNDVolume, Schedule: sched, Music: deps.Music}}
}

// build — quiet over the hub's session layer (hub.Deps.Quiet).
func (s *stationQuiet) build(host hub.QuietHost) hub.Quiet {
	s.q = hubquiet.New(s.c, host)
	return hub.Quiet{DND: s.q, Noise: s.q, Sleep: s.q}
}

// Start — the do-not-disturb schedule flips the switch at window boundaries.
func (s *stationQuiet) Start(ctx context.Context) { s.q.Start(ctx) }
