// cheshired is the station's main daemon: it keeps the session with the hub, the audio engine
// over IPC, the LED ring, the buttons, timers and telemetry. It is started from
// launch.json (the stock firmware, for now) or S98cheshire (our rootfs); without -no-audiod it
// starts cheshire-audiod itself and restarts it (internal/station/supervisor).
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/logging"
	"github.com/alice-and-cheshire/cheshire/internal/station/audioclient"
	"github.com/alice-and-cheshire/cheshire/internal/station/identity"
	"github.com/alice-and-cheshire/cheshire/internal/station/logforward"
	"github.com/alice-and-cheshire/cheshire/internal/station/platform"
	"github.com/alice-and-cheshire/cheshire/internal/station/timers"
	"github.com/alice-and-cheshire/cheshire/internal/station/update"

	// The time zone tables are embedded in the binary: the speaker's rootfs has no
	// /usr/share/zoneinfo, and the clock display needs the -tz flag.
	_ "time/tzdata"
)

// version is the version of cheshired; set at build time
// (-ldflags "-X main.version=…", make device TAG=…). The hub compares it
// with the bundle version in its image and sends UpdateAvailable.
var version = "dev"

func main() {
	hubURL := flag.String("hub", envOr("CHESHIRE_HUB", ""), "hub address, e.g. https://hub.example.lan (env CHESHIRE_HUB)")
	token := flag.String("token", os.Getenv("CHESHIRE_TOKEN"), "device token (prefer -token-file: everyone can see argv)")
	tokenFile := flag.String("token-file", envOr("CHESHIRE_TOKEN_FILE", identity.DefaultTokenPath),
		"device token file; cheshired also writes the token issued by the hub on pairing here (env CHESHIRE_TOKEN_FILE)")
	deviceID := flag.String("device", envOr("CHESHIRE_DEVICE", ""), "device_id, as in the hub's CHESHIRE_STATIONS (env CHESHIRE_DEVICE)")
	room := flag.String("room", envOr("CHESHIRE_ROOM", "bedroom"), "room for the agent's context")
	audioSocket := flag.String("audio-sock", "/run/cheshire/audio.sock", "audiod socket")
	skipAudiod := flag.Bool("no-audiod", false, "do not start audiod (the launcher starts it)")
	tzFlag := flag.String("tz", envOr("CHESHIRE_TZ", ""), "time zone of the clock display, e.g. Europe/Berlin")
	logLevel := flag.String("log-level", envOr("CHESHIRE_LOG_LEVEL", "info"),
		"trace|debug|info|warn: log level (env CHESHIRE_LOG_LEVEL)")
	flag.Parse()

	logs := logforward.NewSink("cheshired")
	log := slog.New(logforward.NewTee(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: logging.ParseLevel(*logLevel)}), logs))
	slog.SetDefault(log)
	log.Debug("cheshired starting", "level", *logLevel)
	hubToken, err := resolveToken(*token, *tokenFile, identity.Load)
	if err != nil {
		log.Error("cannot read token file", "path", *tokenFile, "err", err)
		os.Exit(1)
	}
	updateOnTrial, updateState := bootUpdateCheck(log)
	// After bootUpdateCheck: an update with which the speaker does not start because of its settings
	// counts as a failed start and is rolled back instead of looping forever.
	if err := checkIdentity(*hubURL, *deviceID); err != nil {
		log.Error("station not configured", "err", err)
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	bootID := fmt.Sprintf("%d", time.Now().UnixNano())

	aud := audioclient.New(*audioSocket, log)
	var sup audiodSupervisor
	if !*skipAudiod {
		sup = newAudiodSupervisor(log)
		go sup.Run(ctx)
	}

	plat := platform.Detect(platform.FileExists)
	log.Info("platform", "name", plat.Name, "clock", plat.ClockDisplay, "led", plat.LED.String(), "light_sensor", plat.LightSensor)
	if !update.Configured() {
		log.Warn("self-update disabled: built without an update key (make device UPDATE_PUBKEY=…)", "version", version)
	}
	d := newDaemon(daemonConfig{
		log: log, device: *deviceID, room: *room, aud: aud, bootID: bootID,
		hw: openHardware(plat, log), loc: loadLocation(*tzFlag, log), timersFile: timers.DefaultPath, tokenFile: *tokenFile,
		counters: counters{logsDropped: logs.Dropped, audiodRestarts: audiodRestarts(sup, aud)},
	})
	if sup != nil {
		d.stopAudiod = sup.Stop
	}
	d.setUpdateState(updateState)
	d.loadTimers() // alarms/reminders from persistence
	if updateOnTrial != "" {
		go d.watchUpdate(ctx, updateOnTrial)
	}
	go d.runLED(ctx)
	go d.runInput(ctx)
	go d.runTelemetry(ctx)
	go d.runStateTicker(ctx)
	go d.ringer.Run(ctx)
	go d.clock.Run(ctx)
	ev := audioEvents{d}
	go aud.Run(ctx, audioclient.Handlers{Link: ev, Turn: ev, Diag: ev})
	go logs.Run(ctx, func() logforward.Sender {
		if s := d.currentSession(); s != nil {
			return s
		}
		return nil
	})

	if hubToken == "" {
		log.Warn("no station token: asking the hub for pairing, approve the code in its web UI", "token_file", *tokenFile)
	}
	err = runSession(ctx, sessionParams{hubURL: *hubURL, token: hubToken, bootID: bootID, deviceID: *deviceID, plat: plat,
		model: platform.Model(os.ReadFile)}, d)
	if sup != nil {
		sup.Stop() // audiod does not outlive cheshired: the next one starts its own
	}
	if err != nil {
		log.Error("session ended", "err", err)
		os.Exit(1)
	}
}

// checkIdentity: the hub address and device_id are required: there are no defaults, every
// speaker and every home has its own.
func checkIdentity(hubURL, device string) error {
	var missing []string
	if hubURL == "" {
		missing = append(missing, "-hub (CHESHIRE_HUB)")
	}
	if device == "" {
		missing = append(missing, "-device (CHESHIRE_DEVICE)")
	}
	if len(missing) > 0 {
		return fmt.Errorf("required: %s", strings.Join(missing, ", "))
	}
	return nil
}

// resolveToken reads the token from the file, otherwise from -token. The file wins: the hub writes the token there too
// (pairing from the UI, rotation), and the one it issued must survive the -token from launch.json. The file is also needed
// so the token is not in argv: any process on the speaker can read /proc/*/cmdline, including
// audiod with the proprietary libraries. If there is neither, the token is empty: the station asks to be
// paired. If the file exists but cannot be read, that is an error: it is a breakage, not "no token".
func resolveToken(flagToken, file string, load func(string) (string, error)) (string, error) {
	if file == "" {
		return flagToken, nil
	}
	tok, err := load(file)
	if err != nil || tok != "" {
		return tok, err
	}
	return flagToken, nil
}

func loadLocation(tz string, log *slog.Logger) *time.Location {
	if tz == "" {
		return nil
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		log.Warn("invalid timezone, using system timezone", "tz", tz, "err", err)
		return nil
	}
	return loc
}

func envOr(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}
