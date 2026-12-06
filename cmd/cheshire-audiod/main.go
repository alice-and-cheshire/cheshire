// cheshire-audiod is the speaker's audio engine (design §4.4): capture hw:0,2 →
// VQE (cucumber preset) → the «Алиса» spotter (NPU verifier) → Opus 16 kHz
// to the hub, and back: PCM 24 kHz from the hub → priority mixer → ALSA speakers.
// It lives in an empty network namespace; its only way out is the unix socket
// /run/cheshire/audio.sock (device/v1/audio.proto).
//
// Three OS audio threads, each on a locked OS thread (design §10, the risk of
// GC pauses): reading the microphones, processing and output. The tts blocker: while something plays,
// the spotter is not fed, otherwise the speaker catches its own «Алиса» from TTS
// (checked in phase 4, hardware.md).
package main

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/audio/stats"
	"github.com/alice-and-cheshire/cheshire/internal/logging"
)

// newLogger is the common constructor: the level from the flag or env, the format from -log-json.
func newLogger(level string, json bool) *slog.Logger {
	lv := logging.ParseLevel(level)
	h := slog.HandlerOptions{Level: lv}
	if json {
		return slog.New(slog.NewJSONHandler(os.Stderr, &h))
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &h))
}

// processStart is the start of the process's life: telemetry's started_at; when it changes,
// the hub sees that the counters were reset.
var processStart = time.Now()

func main() {
	socket := flag.String("socket", "/run/cheshire/audio.sock", "unix socket for cheshired")
	logLevel := flag.String("log-level", cmp.Or(os.Getenv("CHESHIRE_LOG_LEVEL"), "info"),
		"trace|debug|info|warn: log level (env CHESHIRE_LOG_LEVEL)")
	logJSON := flag.Bool("log-json", false, "JSON logs instead of text (to a file)")
	flag.Parse()

	log := newLogger(*logLevel, *logJSON)
	slog.SetDefault(log)
	log.Debug("audiod starting", "level", *logLevel)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, *socket, log); err != nil {
		log.Error("audiod stopped with error", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, socket string, log *slog.Logger) error {
	// dmix self-healing BEFORE any output is opened (see selfheal.go)
	dmixHygiene(log)

	srv, err := listenSocket(ctx, socket, log)
	if err != nil {
		return err
	}
	defer func() { _ = srv.Close() }()
	st := stats.New(processStart)

	// One client (cheshired) for the whole life of audiod: a second Dial is
	// refused, the audio engine has a single session. An engine build error is fatal:
	// the only reason for "the engine did not build" with audiod alive is
	// a PCM held by someone (a leaked close from the previous client);
	// we exit, the launcher brings the process up again, the kernel frees the PCM.
	for ctx.Err() == nil {
		if err := serveClient(ctx, srv, log, st); err != nil {
			if strings.Contains(err.Error(), "engine:") {
				return err
			}
			log.Warn("client disconnected, waiting for a new one", "err", err)
		}
	}
	return nil
}

// listenSocket: /run/cheshire may not exist on the first start.
func listenSocket(ctx context.Context, socket string, log *slog.Logger) (*socketServer, error) {
	for attempt := 0; ; attempt++ {
		srv, err := newSocketServer(socket, log)
		if err == nil {
			return srv, nil
		}
		if attempt == 0 {
			log.Error("failed to open socket, retrying", "socket", socket, "err", err)
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("the socket never opened: %w", err)
		case <-time.After(waitBackoff(attempt)):
		}
	}
}
