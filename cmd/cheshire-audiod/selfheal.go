// selfheal.go: audiod's output self-healing: dmix hygiene before the output is opened and
// the watchdog of a stuck write (the doctrine and the ipcs parsing are in internal/audio/heal).
package main

import (
	"context"
	"log/slog"
	"os"
	"sync/atomic"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/audio/heal"
)

// dmixHygiene runs before any output is opened: an abandoned dmix hangs open forever.
func dmixHygiene(log *slog.Logger) { heal.DmixHygiene(log, nil) }

// writeWatchdog: the output plays, but the mixer tick stands still: the process hung in
// snd_pcm_writei, so we exit; the launcher restarts it, the hygiene brings dmix back.
func writeWatchdog(ctx context.Context, log *slog.Logger, playing interface{ Playing() bool }, lastTick *atomic.Int64) {
	w := &heal.Watchdog{
		Playing:  playing.Playing,
		LastTick: lastTick,
		Exit: func(stuck time.Duration) {
			log.Error("output stuck in snd_pcm_writei, exiting for restart", "stuck", stuck.Round(time.Second))
			os.Exit(3)
		},
	}
	w.Run(ctx)
}
