package heal

// Failure modes seen live (2026-10-25): dmix stays jammed
// after SIGKILL of a playing client (hardware.md), and an output stuck in snd_pcm_writei
// blocks the process so that SIGTERM no longer helps. The cure: at startup
// clear abandoned dmix SysV segments, and end a stuck write by
// self-termination; quasar_launcher2 restarts the task, and the fresh instance
// repeats the hygiene.

import (
	"context"
	"log/slog"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"
)

// dmixKeyPrefix is the dmix ipc_key from /etc/asound.conf: 1024/1025 = 0x400/0x401.
const dmixKeyPrefix = "0x0000040"

// ParseIpcs turns `ipcs` output into the ids of abandoned dmix memory segments (nattch=0) and
// all dmix semaphores. Semaphores without abandoned memory are left alone: that means
// the segments are alive and have owners.
func ParseIpcs(out string) (shm, sem []string) {
	section := ""
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.Contains(line, "Shared Memory Segments"):
			section = "shm"
		case strings.Contains(line, "Semaphore Arrays"):
			section = "sem"
		}
		f := strings.Fields(line)
		if len(f) < 5 || !strings.HasPrefix(f[0], dmixKeyPrefix) {
			continue
		}
		switch section {
		case "shm": // key shmid owner perms bytes nattch [status]
			if len(f) >= 6 && f[5] == "0" {
				shm = append(shm, f[1])
			}
		case "sem": // key semid owner perms nsems
			sem = append(sem, f[1])
		}
	}
	if len(shm) == 0 {
		return nil, nil // live segments with owners are left alone (there is no sem without shm)
	}
	return shm, sem
}

// Runner runs an external command (a fake in tests).
type Runner func(name string, args ...string) ([]byte, error)

func execRunner(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).CombinedOutput()
}

// DmixHygiene runs before the output is opened: if dmix segments hang without owners
// (nattch=0 after the previous instance died, SIGKILL while playing, hardware.md),
// remove them, otherwise the next open of "speakers" hangs forever.
func DmixHygiene(log *slog.Logger, run Runner) {
	if run == nil {
		run = execRunner
	}
	out, err := run("ipcs")
	if err != nil {
		return // no ipcs: not our build, skip
	}
	shm, sem := ParseIpcs(string(out))
	if len(shm) == 0 {
		return
	}
	var args []string
	for _, id := range shm {
		args = append(args, "-m", id)
	}
	for _, id := range sem {
		args = append(args, "-s", id)
	}
	log.Warn("dmix: cleaning up abandoned segments", "shm", shm, "sem", sem)
	if out, err := run("ipcrm", args...); err != nil {
		log.Warn("dmix: ipcrm", "err", err, "out", string(out))
	}
}

// Watchdog: if the output is playing but the mixer tick has not moved for longer than Stuck,
// the process is stuck in snd_pcm_writei: Exit (by default, exit for the launcher),
// and the startup hygiene brings dmix back.
type Watchdog struct {
	Every, Stuck time.Duration
	Playing      func() bool
	LastTick     *atomic.Int64 // unix seconds of the last output tick
	Now          func() time.Time
	Exit         func(stuck time.Duration)
}

// Run lives until ctx is done.
func (w *Watchdog) Run(ctx context.Context) {
	every, stuck := w.Every, w.Stuck
	if every <= 0 {
		every = 5 * time.Second
	}
	if stuck <= 0 {
		stuck = 20 * time.Second
	}
	now := w.Now
	if now == nil {
		now = time.Now
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if !w.Playing() {
				continue
			}
			if d := now().Sub(time.Unix(w.LastTick.Load(), 0)); d > stuck {
				w.Exit(d)
				return
			}
		}
	}
}
