// updateflow.go: self-update (design §4.7): installing a bundle on the hub's command,
// restarting both daemons, the trial of the new version and the rollback. When a version counts as
// working is decided by update.Trial; here only how it looks to the speaker and the hub.
package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"syscall"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/station/state"
	"github.com/alice-and-cheshire/cheshire/internal/station/sysinfo"
	"github.com/alice-and-cheshire/cheshire/internal/station/update"
)

// Update states in telemetry (Telemetry.update_state).
const (
	updateIdle        = "idle"
	updateDownloading = "downloading"
	updateTrial       = "trial"
	updateConfirmed   = "confirmed"
	updateRolledBack  = "rolled_back"
	updateFailed      = "failed"
)

// updateQuietLimit is how long an update waits for the end of a conversation. A speaker that was offline for long
// gets the update in its first seconds, and the restart cut off the very first answer: on 2026-11-06 the Mini
// heard a question, the hub answered, and the speaker went into a restart. We do not wait longer, so a forgotten
// window or a stuck turn cannot hold the update forever.
const updateQuietLimit = 3 * time.Minute

// trialPoll is how often the trial asks about health.
const trialPoll = 5 * time.Second

func (d *daemon) setUpdateState(s string) { d.update.Store(s) }

// updateState — idle | downloading | trial | confirmed | rolled_back | failed.
func (d *daemon) updateState() string {
	if s, ok := d.update.Load().(string); ok {
		return s
	}
	return updateIdle
}

// applyUpdate downloads, verifies and installs the bundle, then restarts
// both daemons: audiod gets SIGTERM, cheshired exits by itself, and the
// launch.json launcher brings the tasks up with the new binaries (no reboot needed).
// The files are replaced with an atomic rename, so a crash between the steps
// leaves the system working (the old or the new file, whole).
// Three attempts: the router's DNS is occasionally silent (found on 2026-10-25), and the hub
// offers the update again no sooner than its 10-minute tick.
func (d *daemon) applyUpdate(u *stationv1.UpdateAvailable) {
	// A second install on top of the first would write to the same temporary file and corrupt the bundle.
	if !d.updateMu.TryLock() {
		d.log.Debug("update: already in progress", "version", u.GetVersion())
		return
	}
	defer d.updateMu.Unlock()
	up := update.New()
	before := d.updateState()
	d.setUpdateState(updateDownloading)
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			d.log.Info("update: retry", "attempt", attempt+1)
			time.Sleep(10 * time.Second)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		err = up.Apply(ctx, u.GetVersion(), u.GetUrl(), u.GetSha256(), u.GetSignature())
		cancel()
		if err == nil || errors.Is(err, update.ErrRejected) || errors.Is(err, update.ErrBadSignature) ||
			errors.Is(err, update.ErrNoPublicKey) {
			break
		}
		d.log.Warn("update: attempt failed", "err", err, "attempt", attempt+1)
	}
	if errors.Is(err, update.ErrRejected) {
		d.setUpdateState(before) // nothing was done: the hub offers a rolled-back version
		d.log.Debug("update: version already rolled back", "version", u.GetVersion())
		return
	}
	if err != nil {
		d.setUpdateState(updateFailed)
		d.log.Error("update failed", "version", u.GetVersion(), "err", err)
		return
	}
	d.waitQuiet(updateQuietLimit, time.Second)
	d.log.Info("update installed, restarting daemons", "version", u.GetVersion())
	d.displayBoot(u.GetVersion())
	d.restartDaemons()
}

// waitQuiet returns when the speaker is not listening, not waiting for an answer and not talking.
func (d *daemon) waitQuiet(limit, poll time.Duration) {
	deadline := time.Now().Add(limit)
	for {
		d.mu.Lock()
		s := d.sm.State()
		d.mu.Unlock()
		if s != state.Listening && s != state.Thinking && s != state.Speaking {
			return
		}
		if !time.Now().Before(deadline) {
			d.log.Warn("update: timed out waiting for conversation to end", "state", s.String())
			return
		}
		time.Sleep(poll)
	}
}

// restartDaemons: the launcher brings both up with what is in bin now.
func (d *daemon) restartDaemons() {
	if d.stopAudiod != nil {
		d.stopAudiod() // our own audiod: otherwise the supervisor would bring it up again before we exit
	}
	restartDaemons(d.log)
}

func restartDaemons(log *slog.Logger) {
	killAudiod(&sysinfo.Reader{}, log)
	// A pause before our own exit: the session gets to send
	// the pending messages, the display its last frame.
	time.Sleep(time.Second)
	log.Info("cheshired: exiting, launcher will start new binary")
	os.Exit(0)
}

// bootUpdateCheck runs at the very start of main: a new version that crashes at start is rolled back
// before it gets to crash again. Returns the version on trial ("" means no trial) and
// the update state for telemetry.
func bootUpdateCheck(log *slog.Logger) (trialVersion, state string) {
	up := update.New()
	version, pending, err := up.BootCheck()
	if errors.Is(err, update.ErrRolledBack) {
		log.Error("update rolled back: new version crashes at startup", "version", version)
		restartDaemons(log)
	}
	if err != nil {
		log.Warn("update: startup check", "err", err)
	}
	if pending {
		return version, updateTrial
	}
	if v, _, ok := up.LastRollback(); ok {
		log.Info("update: recently rolled back", "version", v)
		return "", updateRolledBack
	}
	return "", updateIdle
}

// watchUpdate: an update counts as installed only when the new version
// has worked: the hub is connected and audiod is alive continuously for a minute. If not, roll back to
// the previous binaries (design §4.7): a broken bundle would go to all speakers at once, and
// they could only be brought back over ssh.
func (d *daemon) watchUpdate(ctx context.Context, version string) {
	up := update.New()
	d.log.Info("update on trial", "version", version)
	trial := update.NewTrial(time.Now(), update.ConfirmAfter, update.ConfirmTimeout)
	t := time.NewTicker(trialPoll)
	defer t.Stop()
	for {
		var now time.Time
		select {
		case <-ctx.Done():
			return
		case now = <-t.C:
		}
		switch trial.Observe(now, d.up.Connected() && d.aud.Connected()) {
		case update.Pending:
			continue
		case update.Confirm:
			if !d.updateMu.TryLock() { // the next version is being installed
				return
			}
			defer d.updateMu.Unlock()
			if err := up.Confirm(); err != nil {
				d.log.Warn("update: confirmation", "err", err)
			}
			d.setUpdateState(updateConfirmed)
			d.log.Info("update confirmed", "version", version)
			return
		case update.Rollback:
			if !d.updateMu.TryLock() { // the next version is being installed: the check is no longer about this one
				return
			}
			defer d.updateMu.Unlock()
			d.log.Error("update rolled back: new version did not become healthy", "version", version)
			if err := up.Rollback(); err != nil {
				d.setUpdateState(updateFailed)
				d.log.Error("rollback failed", "err", err)
				return
			}
			d.setUpdateState(updateRolledBack)
			d.restartDaemons()
			return
		}
	}
}

// displayBoot shows the version on the display at restart: you can see
// the update arrived, even without logs.
func (d *daemon) displayBoot(v string) {
	d.clock.Display(&stationv1.DisplayShow{Text: v, Scroll: len(v) > 4, DurationMs: 10_000})
}

// killAudiod sends SIGTERM to cheshire-audiod processes: the binary is already replaced, the process
// lives on on the old inode. When started from launch.json (-no-audiod) the PID is unknown,
// so we search by the executable's name.
func killAudiod(sys *sysinfo.Reader, log *slog.Logger) {
	for _, pid := range sys.FindPIDs("cheshire-audiod") {
		if pid == os.Getpid() {
			continue
		}
		if p, err := os.FindProcess(pid); err == nil {
			log.Info("update: restarting audiod", "pid", pid)
			_ = p.Signal(syscall.SIGTERM)
		}
	}
}
