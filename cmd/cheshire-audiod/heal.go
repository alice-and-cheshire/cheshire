// heal.go: the capture self-healing action. The doctrine (what counts as deafness and
// how often healing is allowed) is in internal/audio/heal.
package main

import (
	"fmt"
	"os"

	"github.com/alice-and-cheshire/cheshire/internal/audio/heal"
)

// healCheck is called from diagnostics with the AC RMS of the capture channels. The action:
// reopening the PCM in-process (the stock tryRecover pattern, wake and the spotter state
// are not lost) or a planned process restart by the launcher.
func (e *engine) healCheck(ac []float64) {
	v := e.healMon.Observe(ac)
	if !v.Valid {
		return
	}
	if v.CarrierChanged {
		e.log.Info("capture: loop carrier", "alive", v.CarrierAlive,
			"carrier", int(v.Carrier), "mics_dead", v.MicsDead)
	}
	if !v.Deaf {
		return
	}
	if e.turn != nil || e.muted {
		// a turn is active: a reopen would break it; wait for idle, the probe goes on
		return
	}
	if !e.healLimiter().Allow() {
		e.log.Warn("capture: still deaf, self-healing limit exhausted; waiting for manual intervention or reboot",
			"carrier", int(v.Carrier))
		return
	}
	if e.healReopen {
		if ro, ok := e.cap.(interface{ Reopen() error }); ok {
			if err := ro.Reopen(); err != nil {
				e.fault("capture-heal", fmt.Errorf("PCM reopen: %w", err), false)
			} else {
				e.log.Warn("capture: self-healing reopened PCM in process", "badDiag", v.Bad)
				e.healMon.Healed()
			}
			return
		}
		// capture without Reopen (not alsa): fall back to the exit mode
	}
	e.fault("capture-heal", fmt.Errorf("microphones are dead (carrier %d, mic AC < %g): planned process restart",
		int(v.Carrier), heal.MicDeadAC), true)
	e.log.Warn("capture: self-healing scheduled restart (microphones are dead)",
		"carrier", int(v.Carrier), "badDiag", v.Bad)
	if e.exitFn != nil {
		e.exitFn()
		return
	}
	os.Exit(1)
}

// healLimiter limits the healing rate; zero means the real file in /run.
func (e *engine) healLimiter() *heal.Limiter {
	if e.healLim == nil {
		e.healLim = &heal.Limiter{}
	}
	return e.healLim
}
