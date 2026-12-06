// audiod.go runs cheshire-audiod under the supervisor when cheshired is responsible for
// it itself (without -no-audiod: our rootfs, build_launch.py, a Mini without a separate task).
package main

import (
	"context"
	"log/slog"
	"os"

	"github.com/alice-and-cheshire/cheshire/internal/station/supervisor"
	"github.com/alice-and-cheshire/cheshire/internal/station/sysinfo"
)

const (
	audiodBin     = "/data/cheshire/bin/cheshire-audiod"
	audiodWrapper = "/data/cheshire/bin/start-audiod" // Mini: the capture environment (docs/mini-port.md)
	audiodLog     = "/data/cheshire/logs/audiod.log"
)

// audiodSupervisor is what main and the daemon do with the supervisor.
type audiodSupervisor interface {
	restartCounter
	Run(ctx context.Context)
	Stop()
}

type restartCounter interface {
	Restarts() uint32
	Supervising() bool
}

// newAudiodSupervisor uses the start-audiod wrapper if it exists: on the Mini it holds the capture
// environment (dmicarray, S32, the preset), without which the bare binary hears silence. If
// audiod is already started by someone else (the launcher, the wrapper as a separate task), the supervisor steps aside.
func newAudiodSupervisor(log *slog.Logger) *supervisor.Supervisor {
	bin := audiodBin
	if _, err := os.Stat(audiodWrapper); err == nil {
		bin = audiodWrapper
	}
	sys := &sysinfo.Reader{}
	return supervisor.New(supervisor.Config{
		Name:  "cheshire-audiod",
		Start: supervisor.ExecStarter(bin, nil, audiodLog),
		Log:   log,
		External: func(ours int) bool {
			for _, pid := range sys.FindPIDs("cheshire-audiod") {
				if pid != ours {
					return true
				}
			}
			return false
		},
	})
}

// audiodRestarts is for telemetry. Our own audiod: process exits from the supervisor (each
// exit is also an IPC disconnect, adding them up would count twice). Someone else's: IPC disconnects.
func audiodRestarts(sup restartCounter, aud interface{ Disconnects() uint32 }) func() uint32 {
	return func() uint32 {
		if sup != nil && sup.Supervising() {
			return sup.Restarts()
		}
		return aud.Disconnects()
	}
}
