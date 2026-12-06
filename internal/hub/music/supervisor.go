// supervisor.go — pulseaudio + soloist bundles per station: start, death, rebuild.
package music

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/spotify"
	"github.com/alice-and-cheshire/cheshire/internal/telemetry"
)

// WebAPI — what music controls Spotify with (internal/spotify.Client) on behalf of one account; an
// interface for testing the tools and the remote.
type WebAPI interface {
	Devices(ctx context.Context) ([]spotify.Device, error)
	Play(ctx context.Context, deviceID string, req spotify.PlayRequest) (spotify.Playing, error)
	Control(ctx context.Context, action, deviceID string) error
	NowPlaying(ctx context.Context) (*spotify.NowPlaying, error)
	Like(ctx context.Context, uri string) error
	Unlike(ctx context.Context, uri string) error
	Me(ctx context.Context) (spotify.Profile, error)
}

// Spotify — the manager: the accounts, their Web API and the soloist/pulse bundles (bundles.go).
type Spotify struct {
	auth     *Auth
	accounts *Accounts
	apiKey   string // the Soloist API key (empty = Soloist off)
	// connectPeriod — the Connect watchdog period in tests; 0 means connectFirstCheck/connectEvery.
	connectPeriod time.Duration
	log           *slog.Logger
	stations      Stations
	metrics       *telemetry.Metrics

	// runtimeRoot, soloistPath, dataDir, webAPI, pause and devicePoll — fields for the tests.
	runtimeRoot string
	soloistPath string
	dataDir     string
	webAPI      func(accountID string) WebAPI
	pause       func(deviceID string)
	devicePoll  time.Duration

	mu sync.Mutex
	// ctx — the loop's lifetime: on-demand (personal) bundles start under it.
	ctx     context.Context
	cancel  context.CancelFunc
	bundles map[bundleKey]*bundle
	// routes — account → the station its personal bundle plays into.
	routes map[string]string
	// owners — station → whose music is on it (bundles.go): two accounts do not play into one speaker.
	owners map[string]*owner
	// mediaStream — the station's active MEDIA stream and the bundle that opened it: from this
	// stream's PlaybackFinished(Interrupted) the hub learns of the stop word and pauses its Soloist
	// (otherwise Spotify's cloud state falsely says "playing").
	mediaStream map[string]mediaRef
	// kick — bundle → the signal "the MEDIA stream was killed by the speaker": the pump drops the
	// stream, and the next frame opens a fresh one (otherwise resume after "pause" would stay silent
	// until the idle reset).
	kick map[bundleKey]chan struct{}
	// streams — what the UI shows: per bundle.
	streams map[bundleKey]*streamStats
}

// mediaRef — the station's MEDIA stream and whose bundle opened it.
type mediaRef struct {
	streamID uint32
	key      bundleKey
}

// New — the build. apiKey is the Soloist API key (env SOLOIST_API_KEY); auth nil means music without
// the Web API (tests only). Stations come in Start: the hub gives them, and the hub gets music when
// it is built (hub.Deps.Music).
func New(auth *Auth, apiKey string, log *slog.Logger, metrics *telemetry.Metrics) *Spotify {
	if log == nil {
		log = slog.Default()
	}
	s := &Spotify{
		auth: auth, apiKey: apiKey, log: log, metrics: metrics,
		runtimeRoot: "/tmp/cheshire-soloist", // writable: /tmp emptyDir
		soloistPath: "/usr/local/bin/soloist",
		devicePoll:  time.Second,
		bundles:     map[bundleKey]*bundle{},
		routes:      map[string]string{},
		owners:      map[string]*owner{},
		mediaStream: map[string]mediaRef{},
		kick:        map[bundleKey]chan struct{}{},
		streams:     map[bundleKey]*streamStats{},
	}
	if auth != nil {
		s.dataDir = auth.DataDir()
		s.accounts = auth.Accounts()
		if auth.RedirectURI() == "" {
			log.Warn("Spotify: CHESHIRE_PUBLIC_URL is not set: linked accounts play, linking a new one is refused")
		}
	}
	return s
}

// api — the account's Web API; nil if there is none or the token did not decrypt.
func (s *Spotify) api(accountID string) WebAPI {
	if s == nil || accountID == "" {
		return nil
	}
	if s.webAPI != nil {
		return s.webAPI(accountID)
	}
	if c := s.accounts.API(accountID); c != nil {
		return c
	}
	return nil // not (*spotify.Client)(nil): an interface holding a nil pointer is not nil
}

// Start — the loop over the hub's stations: the default account's bundles for online stations,
// cleaning up personal ones; an edit of the accounts rebuilds them at once. Called once, before the
// first station session and before the hub listens on its port: everything else (Status, tools, UI,
// station events) reads the stations only after it.
func (s *Spotify) Start(ctx context.Context, stations Stations) {
	s.stations = stations
	if s.accounts != nil {
		s.accounts.onChange = func() {
			s.mu.Lock()
			lctx := s.ctx
			s.mu.Unlock()
			if lctx != nil {
				go s.ensureAll(lctx)
			}
		}
		go s.accounts.fillProfiles(ctx, s.log.Warn)
	}
	go s.loop(ctx)
}

func (s *Spotify) loop(ctx context.Context) {
	lctx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	s.ctx, s.cancel = lctx, cancel
	s.mu.Unlock()

	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-lctx.Done():
			// Cancelling lctx kills the processes (CommandContext); the bundles remove their own entries.
			return
		case <-t.C:
			s.ensureAll(lctx)
		}
	}
}

// procWaitDelay — how long Wait waits for a dead process's stderr: Soloist's crashpad-handler
// inherits it and may outlive the parent, and a bundle without Wait does not get rebuilt.
const procWaitDelay = 5 * time.Second

// spawn — a pulseaudio + soloist bundle + a stream to the speaker.
//
//	pulseaudio (headless): pipe-sink → 48 kHz S16LE FIFO + a unix socket
//	soloist: PULSE_SERVER=unix:socket, the name is the hub's registry («Спальня») or the account's
//	personal device («Cheshire · Тася»)
//
// Lifecycle: the death of any process or cancelling ctx shuts the whole bundle down, the FIFO closes
// → the pump gets EOF → everything is collected without zombies, a defer removes the bundle's
// entry, and the next ensureAll tick brings the bundle up again (10 s). pulse itself resamples
// (Soloist plays 44.1 kHz, the pipe-sink is fixed at 48 kHz).
func (s *Spotify) spawn(ctx context.Context, b *bundle) {
	name := b.name
	s.mu.Lock()
	if cur := s.bundles[b.key]; cur != nil && cur != b {
		s.mu.Unlock()
		return
	}
	s.bundles[b.key] = b
	s.mu.Unlock()
	stats := s.stats(b.key)
	stats.running.Store(true)
	defer func() {
		stats.running.Store(false)
		s.mu.Lock()
		if s.bundles[b.key] == b {
			delete(s.bundles, b.key)
		}
		s.mu.Unlock()
	}()

	dataDir := s.bundleDir(b.key) + "/soloist"
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		s.log.Warn("spotify: data dir", "err", err)
		return
	}
	rt := s.runtimeRoot + "/" + b.key.runtimeName()
	for _, d := range []string{rt + "/home", rt + "/xdg", rt + "/cache"} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			s.log.Warn("spotify: runtime dir", "err", err)
			return
		}
	}

	sockPath := rt + "/pulse.sock"
	fifoPath := rt + "/audio.fifo"
	// /tmp is an emptyDir: it survives a container restart, and with it the socket and FIFO of the
	// dead pulse; the wait below passed at once, and the bundle started without sound. There will be
	// no pid file at all: in a container the pid is deterministic, a new pulse got the pid from the
	// old file and thought it was already running ("Daemon already running", 2026-11-02: Spotify was
	// silent for 3.5 days until the next restart).
	for _, stale := range []string{sockPath, fifoPath, rt + "/xdg/pulse/pid"} {
		_ = os.Remove(stale)
	}

	// The pulse config: the only sink is a pipe into the FIFO, no ALSA or hardware. The socket loads
	// last: once it appears, the FIFO has already been created and pulse holds the writing end (the
	// reader will not get EOF out of nowhere).
	conf := fmt.Sprintf("load-module module-pipe-sink sink_name=cheshire file=%s format=s16le rate=48000 channels=2\n"+
		"set-default-sink cheshire\n"+
		"load-module module-native-protocol-unix socket=%s\n", fifoPath, sockPath)
	confPath := rt + "/pa.conf"
	if err := os.WriteFile(confPath, []byte(conf), 0o600); err != nil {
		s.log.Warn("spotify: pulse conf", "err", err)
		return
	}

	bundleCtx, stopBundle := context.WithCancel(ctx)
	defer stopBundle()

	// PulseAudio: headless, without the default config (-n), does not exit when idle. Each instance
	// has its own HOME and XDG_RUNTIME_DIR, otherwise pulse gets confused between stations.
	pulse := exec.CommandContext(bundleCtx, "pulseaudio",
		"-n", "-F", confPath,
		"--exit-idle-time=-1",
		"--use-pid-file=no",
	)
	pulse.Env = append(os.Environ(),
		"HOME="+rt+"/home",
		"XDG_RUNTIME_DIR="+rt+"/xdg",
	)
	pulse.Stderr = newProcLog(s.log, "pulseaudio", classifyPulse)
	pulse.WaitDelay = procWaitDelay
	if err := pulse.Start(); err != nil {
		s.log.Warn("spotify: pulseaudio start", "err", err)
		return
	}
	// Wait even on failure: without it the dead process stays a zombie, and nobody learns of its death.
	pulseDone := make(chan struct{})
	go func() {
		defer close(pulseDone)
		err := pulse.Wait()
		if bundleCtx.Err() == nil {
			s.metrics.Spotify().AddSoloistCrash(context.WithoutCancel(ctx), name, "pulseaudio")
			s.log.Warn("spotify: pulseaudio crashed", "station", name, "err", errText(err))
		}
		stopBundle()
	}()
	defer func() { <-pulseDone }()

	if err := waitFile(bundleCtx, sockPath, 5*time.Second); err != nil {
		s.log.Warn("spotify: pulseaudio failed to start", "station", name, "err", err)
		stopBundle()
		return
	}

	// Soloist: the same HOME as pulse, a shared cookie for authorising on the unix socket; the
	// Connect session is in the PVC (data-dir), to survive pod restarts without re-pairing.
	soloist := exec.CommandContext(bundleCtx, s.soloistPath,
		"--device-name", name,
		"--api-key", s.apiKey,
		"--data-dir", dataDir,
		"--cache-dir", rt+"/cache",
		"--initial-volume", "50",
		"--ws", "127.0.0.1:0", // soloist ctl from kubectl exec
		"--verbose",
	)
	soloist.Env = append(os.Environ(),
		"HOME="+rt+"/home",
		"XDG_RUNTIME_DIR="+rt+"/xdg",
		"PULSE_SERVER=unix:"+sockPath,
		"PULSE_COOKIE="+rt+"/home/.config/pulse/cookie",
	)
	soloist.Stderr = newProcLog(s.log, "soloist", newSoloistClassifier(s.log, name, stats.setPlaying))
	soloist.WaitDelay = procWaitDelay
	if err := soloist.Start(); err != nil {
		s.log.Warn("spotify: soloist start", "err", err)
		stopBundle()
		return
	}
	s.log.Info("spotify: soloist started", "station", name, "account", b.key.account, "pid", soloist.Process.Pid)
	go s.watchConnect(bundleCtx, b.key, name, stopBundle)

	// soloist died → shut pulse down: the FIFO closes, EOF in the pump. (Pulse itself would live on:
	// it has no reason to die.)
	soloistDone := make(chan struct{})
	go func() {
		defer close(soloistDone)
		err := soloist.Wait()
		if bundleCtx.Err() == nil {
			s.metrics.Spotify().AddSoloistCrash(context.WithoutCancel(ctx), name, "soloist")
			s.log.Warn("spotify: soloist exited", "station", name, "err", errText(err))
		}
		stopBundle()
	}()
	defer func() { <-soloistDone }()

	// O_NONBLOCK: a blocking open would wait for a writer forever if pulse died between the check and
	// the open, and the bundle would hang like that. Reading still waits: Go puts the FIFO on the
	// poller, and Close wakes the read.
	f, err := os.OpenFile(fifoPath, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		s.log.Warn("spotify: fifo", "station", name, "err", err)
		stopBundle()
		return
	}
	defer func() { _ = f.Close() }()
	go func() {
		<-bundleCtx.Done()
		_ = f.Close()
	}()

	// 48 kHz stereo S16LE from the FIFO → the speaker (raw PCM, no Opus: the hub has no cgo).
	newPump(s, b.key, name).run(bundleCtx, f)
	stopBundle()
}

// waitFile — waits for a file to appear (pulse brings up the socket). Cancelling ctx (pulse died)
// ends the wait at once.
func waitFile(ctx context.Context, path string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if _, err := os.Stat(path); err == nil {
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("file did not appear: %s", path)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func errText(err error) string {
	if err == nil {
		return "exited"
	}
	return err.Error()
}

// The Spotify login watchdog. A Soloist that did not log in to its account lives on and does not
// try again: on 2026-12-02 at 00:17 all three got remote_config_error_oauth_fail ("login failed:
// make sure --api-key is valid"), and Spotify was silent on every speaker for a day and a half until
// the processes were killed by hand; after that they logged in with the same key. If the speaker is
// missing from the Connect devices for connectMisses checks in a row, the bundle is restarted.
const (
	connectFirstCheck = 90 * time.Second
	connectEvery      = time.Minute
	connectMisses     = 2
)

func (s *Spotify) watchConnect(ctx context.Context, key bundleKey, name string, restart func()) {
	first, every := connectFirstCheck, connectEvery
	if s.connectPeriod > 0 {
		first, every = s.connectPeriod, s.connectPeriod
	}
	wait := first
	misses := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = every
		api := s.api(key.account)
		if api == nil {
			continue // an account without a token: nothing to check with
		}
		cctx, cancel := context.WithTimeout(ctx, controlTimeout)
		devices, err := api.Devices(cctx)
		cancel()
		if err != nil {
			continue // the Web API is down: that says nothing about Soloist
		}
		if slices.ContainsFunc(devices, func(d spotify.Device) bool { return d.Name == name }) {
			misses = 0
			s.markPaired(key)
			continue
		}
		// A device that has never logged in to this account is waiting for pairing from a phone:
		// restarting it would only interrupt that.
		if !s.paired(key) {
			continue
		}
		misses++
		if misses >= connectMisses {
			s.log.Warn("spotify: station is not in Spotify Connect, restarting soloist", "station", name, "checks", misses)
			s.metrics.Spotify().AddSoloistCrash(context.WithoutCancel(ctx), name, "not_connected")
			restart()
			return
		}
	}
}
