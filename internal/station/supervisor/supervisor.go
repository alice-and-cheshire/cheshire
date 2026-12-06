// Package supervisor: cheshired keeps cheshire-audiod alive (design §4.2: "starts
// and restarts audiod"). Without -no-audiod cheshired used to start it once
// and not wait: any exit of audiod on its own (capture self-healing, the watchdog with code 3,
// EBUSY on the socket) left the speaker deaf and the process a zombie. Now the exit is noticed,
// the process comes up again with a growing pause, restarts and exit codes are counted, and
// when cheshired stops, the process is taken down (SIGTERM, then SIGKILL).
//
// If audiod is already started by someone else (the launch.json launcher, the start-audiod wrapper on the
// Mini, S98cheshire), a second instance would fight the first for the microphone and the socket.
// The supervisor then steps aside and only reports it.
package supervisor

import (
	"context"
	"log/slog"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// Process is a started process.
type Process interface {
	Pid() int
	// Wait waits for the exit and returns the code (128+signal if killed by a signal).
	Wait() int
	Signal(sig os.Signal) error
}

// Starter starts a new instance.
type Starter func() (Process, error)

// Config holds the parameters; zeros mean the defaults.
type Config struct {
	Name  string // for logs, "cheshire-audiod"
	Start Starter
	Log   *slog.Logger
	// External reports whether such a process was started by someone else (ours is the PID of ours, 0 if none).
	External func(ours int) bool
	// BackoffMin, BackoffMax: the pause before a restart, doubled up to Max.
	BackoffMin, BackoffMax time.Duration
	// StableAfter: a process that ran this long counts as healthy: the next pause is Min again.
	StableAfter time.Duration
	// ExternalGrace is how long to wait for another instance to go away by itself: after an update
	// the previous audiod is still finishing its SIGTERM when the new cheshired has already started.
	ExternalGrace time.Duration
	// StopTimeout is how long to wait for an exit after SIGTERM before SIGKILL.
	StopTimeout time.Duration
}

func (c *Config) norm() {
	if c.Name == "" {
		c.Name = "child"
	}
	if c.Log == nil {
		c.Log = slog.Default()
	}
	if c.BackoffMin <= 0 {
		c.BackoffMin = time.Second
	}
	if c.BackoffMax < c.BackoffMin {
		c.BackoffMax = 30 * time.Second
	}
	if c.StableAfter <= 0 {
		c.StableAfter = time.Minute
	}
	if c.ExternalGrace <= 0 {
		c.ExternalGrace = 10 * time.Second
	}
	if c.StopTimeout <= 0 {
		c.StopTimeout = 5 * time.Second
	}
	if c.External == nil {
		c.External = func(int) bool { return false }
	}
}

// externalPoll is how often to check whether the other instance is gone.
const externalPoll = 500 * time.Millisecond

// Supervisor watches one process.
type Supervisor struct {
	cfg Config

	restarts   atomic.Uint32
	supervised atomic.Bool // the process is ours (we did not step aside)
	stop       chan struct{}
	stopOnce   sync.Once
	done       chan struct{}

	mu    sync.Mutex
	exits map[int]uint32
}

// New returns a supervisor; Run starts it.
func New(cfg Config) *Supervisor {
	cfg.norm()
	return &Supervisor{cfg: cfg, stop: make(chan struct{}), done: make(chan struct{}), exits: map[int]uint32{}}
}

// Restarts is how many times the process exited and came up again.
func (s *Supervisor) Restarts() uint32 { return s.restarts.Load() }

// Supervising reports whether the process is ours: false before the first start and after stepping aside.
func (s *Supervisor) Supervising() bool { return s.supervised.Load() }

// ExitCodes is how many times the process exited with each code.
func (s *Supervisor) ExitCodes() map[int]uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[int]uint32, len(s.exits))
	for k, v := range s.exits {
		out[k] = v
	}
	return out
}

// Stop takes the process down and does not bring it up again; returns once it has exited (or
// Run has already finished).
func (s *Supervisor) Stop() {
	s.stopOnce.Do(func() { close(s.stop) })
	<-s.done
}

// Run keeps the process alive until ctx is cancelled or Stop; then takes it down.
func (s *Supervisor) Run(ctx context.Context) {
	defer close(s.done)
	// On Linux Pdeathsig is bound to the thread that started the process, not to the process: a thread
	// the Go runtime decided to end would take audiod with it. The thread is held until Run ends.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	cfg := s.cfg
	if !s.waitExternalGone(ctx) {
		return
	}
	s.supervised.Store(true)
	backoff := cfg.BackoffMin
	for {
		p, err := cfg.Start()
		if err != nil {
			cfg.Log.Warn("supervisor: start failed", "name", cfg.Name, "err", err, "retry_in", cfg.BackoffMax)
			if !s.sleep(ctx, cfg.BackoffMax) {
				return
			}
			continue
		}
		started := time.Now()
		cfg.Log.Info("supervisor: started", "name", cfg.Name, "pid", p.Pid())
		exited := make(chan int, 1)
		go func() { exited <- p.Wait() }()
		var code int
		select {
		case <-ctx.Done():
			s.terminate(p, exited)
			return
		case <-s.stop:
			s.terminate(p, exited)
			return
		case code = <-exited:
		}
		s.mu.Lock()
		s.exits[code]++
		s.mu.Unlock()
		s.restarts.Add(1)
		if time.Now().Sub(started) >= cfg.StableAfter {
			backoff = cfg.BackoffMin
		}
		cfg.Log.Warn("supervisor: exited, restarting", "name", cfg.Name, "pid", p.Pid(),
			"code", code, "ran", time.Now().Sub(started).Round(time.Second), "backoff", backoff)
		if !s.sleep(ctx, backoff) {
			return
		}
		backoff = min(backoff*2, cfg.BackoffMax)
	}
}

// waitExternalGone: false means the other instance stayed, and the supervisor steps aside.
func (s *Supervisor) waitExternalGone(ctx context.Context) bool {
	cfg := s.cfg
	if !cfg.External(0) {
		return true
	}
	deadline := time.Now().Add(cfg.ExternalGrace)
	for time.Now().Before(deadline) {
		if !s.sleep(ctx, externalPoll) {
			return false
		}
		if !cfg.External(0) {
			return true
		}
	}
	cfg.Log.Info("supervisor: already running outside cheshired, not supervising (use -no-audiod)", "name", cfg.Name)
	return false
}

// sleep pauses; false means it is time to exit.
func (s *Supervisor) sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-s.stop:
		return false
	case <-time.After(d):
		return true
	}
}

// terminate sends SIGTERM, and if the process does not exit in time, SIGKILL. Waits for the exit so the next
// cheshired does not find the old audiod on the socket.
func (s *Supervisor) terminate(p Process, exited <-chan int) {
	cfg := s.cfg
	_ = p.Signal(syscall.SIGTERM)
	select {
	case code := <-exited:
		cfg.Log.Info("supervisor: stopped", "name", cfg.Name, "pid", p.Pid(), "code", code)
		return
	case <-time.After(cfg.StopTimeout):
	}
	select { // exited exactly at the deadline: nobody left to kill
	case code := <-exited:
		cfg.Log.Info("supervisor: stopped", "name", cfg.Name, "pid", p.Pid(), "code", code)
		return
	default:
	}
	cfg.Log.Warn("supervisor: did not stop in time, killing", "name", cfg.Name, "pid", p.Pid())
	_ = p.Signal(syscall.SIGKILL)
	<-exited
}
