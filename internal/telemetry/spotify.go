package telemetry

import (
	"context"
	"time"

	"go.opentelemetry.io/otel/metric"
)

// Spotify is music: the PCM pump to the station and the Soloist/pulse processes.
type Spotify struct {
	frames  metric.Int64Counter
	send    metric.Float64Histogram
	restart metric.Int64Counter
	crashes metric.Int64Counter
}

func (s *Spotify) init(b *builder) {
	s.frames = b.counter("spotify.frames", "Spotify PCM frames read, sent, or dropped", metric.WithUnit("{frame}"))
	s.send = b.histogram("spotify.send.duration", "Duration of one downstream Spotify frame write", "s",
		0.0005, 0.001, 0.002, 0.005, 0.01, 0.02, 0.05, 0.1, 0.2, 0.5, 1, 3)
	s.restart = b.counter("spotify.stream.restarts", "Spotify downstream stream restarts")
	s.crashes = b.counter("spotify.process.crashes", "Soloist or pulseaudio exits that the hub did not ask for")
}

// AddSpotifyFrames counts frames by type: read, sent or dropped.
func (s *Spotify) AddSpotifyFrames(ctx context.Context, station, kind string, n int64) {
	s.frames.Add(ctx, n, attrs("station", station, "kind", kind))
}

// RecordSpotifySend measures the actual write of one frame into the station session.
func (s *Spotify) RecordSpotifySend(ctx context.Context, station string, d time.Duration) {
	s.send.Record(ctx, d.Seconds(), attrs("station", station))
}

// AddSpotifyRestart counts restarts by a stable reason, without stream_id.
func (s *Spotify) AddSpotifyRestart(ctx context.Context, station, reason string) {
	s.restart.Add(ctx, 1, attrs("station", station, "reason", reason))
}

// AddSoloistCrash: a bridge process (soloist, pulseaudio) died by itself.
func (s *Spotify) AddSoloistCrash(ctx context.Context, station, process string) {
	s.crashes.Add(ctx, 1, attrs("station", station, "process", process))
}
