// build.go assembles the engine on the speaker: dlopen libyandex_evil (VQE +
// the «Алиса» spotter), libasound (capture), libopus (our bundle in
// /data/cheshire/lib). The order follows the stock sequence from
// design §4.4 and is checked by cmd/yevil-check. Wiring only: settings are in
// config.go, models in models.go, adapters in adapters.go.
package main

import (
	"fmt"
	"log/slog"
	"os"
	"time"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/alsa"
	"github.com/alice-and-cheshire/cheshire/internal/audio/models"
	"github.com/alice-and-cheshire/cheshire/internal/audio/opus"
	"github.com/alice-and-cheshire/cheshire/internal/audio/output"
	"github.com/alice-and-cheshire/cheshire/internal/audio/stats"
	"github.com/alice-and-cheshire/cheshire/internal/audio/turn"
	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

// volumeFile is where the volume survives a restart.
const volumeFile = "/data/cheshire/volume.json"

type engineParts struct {
	*engine
	pb   *output.Player
	ring *captureRing
	// ready is what the engine attached: it goes to cheshired on every connection.
	ready *devicev1.Ready
}

func buildEngineParts(log *slog.Logger, st *stats.Collector) (*engineParts, error) {
	cfg, err := loadConfig(log, os.Getenv, fileExists)
	if err != nil {
		return nil, err
	}
	log.Info("audiod config", "platform", cfg.Platform, "vqe_preset", cfg.VQEPreset,
		"multiconf", cfg.MultiConfPreset, "spotter_channels", cfg.SpotterChannels)

	// --- libyandex_evil: VQE + the «Алиса» spotter ---
	lib, err := yevil.Open(cfg.YevilLib)
	if err != nil {
		return nil, err
	}
	vqeCfg, err := lib.NewVQEConfig(cfg.VQEPreset)
	if err != nil {
		return nil, err
	}
	vqe, err := lib.NewVQE(vqeCfg, cfg.VQEModels)
	if err != nil {
		return nil, err
	}
	menv := modelEnv{
		open: func(dir string, channels []int, counteractivation bool) (spotterFace, error) {
			return openAuxSpotter(lib, cfg.MultiConfPreset, dir, channels, counteractivation)
		},
		exists:  fileExists,
		resolve: func(t string) (string, bool) { return models.ResolveSpotter(dynamicModelRoot, t) },
		log:     log,
	}
	// Without «Алиса» the speaker has no reason to live: an error is fatal for the build.
	spotDir := menv.dirOf(cfg.SpotterDir, "activation/alisa", yevil.DefaultSpotterAlisa)
	log.Info("wake model", "dir", spotDir)
	// Channels address the channels of the PCM fed in: channel 0 is the first of the engine's feeds.
	wake, err := openAuxSpotter(lib, cfg.MultiConfPreset, spotDir, cfg.SpotterChannels, true)
	if err != nil {
		return nil, err
	}

	// --- ALSA: capture, parameters from the VQE config ---
	alib, err := alsa.Open()
	if err != nil {
		return nil, err
	}
	chunk := vqeCfg.InputChunkSize()
	if chunk <= 0 {
		chunk = 3072 // cucumber fallback
	}
	capRate := vqeCfg.InputSamplingRate()
	if capRate <= 0 {
		capRate = 96000 // cucumber fallback
	}
	// channels: the Midi has 8 (4 mics + 4 reference), the Mini 8 (4 mics + 2 unknown + 2 reference).
	micsN, spkN := vqeCfg.MicsCount(), vqeCfg.SpeakersCount()
	if micsN <= 0 || spkN <= 0 {
		return nil, fmt.Errorf("VQE preset %q: mics=%d spk=%d makes no sense", cfg.VQEPreset, micsN, spkN)
	}
	capChans := cfg.CaptureChannels
	if capChans == 0 {
		capChans = micsN + spkN
	}
	if capChans < micsN+spkN {
		return nil, fmt.Errorf("capture channels %d < mics+spk %d+%d", capChans, micsN, spkN)
	}
	capFmt, err := alsa.ParseFormat(cfg.CaptureFormat)
	if err != nil {
		return nil, err
	}
	period := cfg.CapturePeriod
	if period == 0 {
		period = capturePeriod(cfg.VQEPreset, chunk)
	}
	capt, err := alib.NewCapture(alsa.Config{
		Device:       cfg.CaptureDevice,
		Channels:     capChans,
		Rate:         capRate,
		PeriodFrames: period,
		BufferFrames: 4 * chunk,
		Format:       capFmt,
		WideShift:    cfg.CaptureShift,
	})
	if err != nil {
		return nil, err
	}
	cp := capt.Params()
	log.Info("capture opened",
		"device", cfg.CaptureDevice, "format", cfg.CaptureFormat, "shift", cfg.CaptureShift,
		"rate", cp.Rate, "period", cp.PeriodFrames, "buffer", cp.BufferFrames,
		"channels", capChans, "vqe_chunk", chunk, "mics", micsN, "spk", spkN)

	// --- Opus: 16 kHz mono, 20 ms frames, voice ---
	olib, err := opus.Open(cfg.OpusLib)
	if err != nil {
		return nil, err
	}
	enc, err := olib.NewEncoder(16000, 1, turn.FrameSamples, opus.AppVoip)
	if err != nil {
		return nil, err
	}
	if err := enc.SetBitrate(24000); err != nil { // design §6: ~24 kbit/s upstream
		return nil, err
	}

	// --- output: speakers (plug → softvol → dmix), 48 kHz stereo; MEDIA is Opus ---
	pb := output.New(output.Options{
		Log:    log,
		Opener: &alsaOpenerAdapter{lib: alib, device: cfg.PlaybackDevice},
		NewDecoder: func(rate, chans int) (output.Decoder, error) {
			d, err := olib.NewDecoder(rate, chans)
			if err != nil {
				return nil, err
			}
			return decoderAdapter{d}, nil
		},
		HoldOpen:   cfg.HoldOpen,
		VolumeFile: volumeFile,
	})

	// --- optional models ---
	caSt := caStatus(cfg.CAScore, wake)
	statuses := []*stationv1.ModelStatus{{Name: "alisa", Family: familyActivation,
		State: stationv1.ModelState_MODEL_STATE_ACTIVE, Detail: spotDir}, caSt}
	selfWake, selfWakeStatus := buildSelfWakeGuard(log, cfg, func() (spotterFace, error) {
		// without counter-activation the watchdog has no need to compute it
		return openAuxSpotter(lib, cfg.MultiConfPreset, spotDir, cfg.SpotterChannels, false)
	})
	statuses = append(statuses, selfWakeStatus)
	nrMode, nrStatus := noiseReducerStatus(log, cfg, lib.HasCommunicationMode(), fileExists)
	statuses = append(statuses, nrStatus)
	cfg.StopwordDir = menv.dirOf(cfg.StopwordDir, "command", stockSpotterRoot+"command")
	var m engineModels
	statuses = append(statuses, openModels(menv, modelSpecs(cfg, menv, &m))...)
	tfl := newSharedTFLite(cfg.YevilLib)
	rnntEngine, rnntStatus := buildRNNT(log, cfg, fileExists, tfl.get)
	m.rnnt = rnntEngine
	statuses = append(statuses, rnntStatus)
	vpEngine, vpStatus := buildVoiceprint(log, cfg, fileExists, tfl.get)
	m.voiceprint = vpEngine
	statuses = append(statuses, vpStatus)
	traits, traitsStatus := buildSpeakerTraits(log, cfg, vpEngine != nil, fileExists, tfl.get)
	m.traits = traits
	statuses = append(statuses, traitsStatus)

	usMeter, usStatus := buildUltrasound(log, cfg.UltrasoundTelemetry, capRate, chunk)
	statuses = append(statuses, usStatus)

	// Half a second of audio in the ring: the speaker would not answer in time with a larger engine lag anyway.
	ring := newCaptureRing(log, capt, chunk*capChans, capRate/2/chunk)
	eng := newEngine(engineOptions{
		Log:     log,
		Capture: ring,
		VQE:     &vqeAdapter{v: vqe},
		Spotter: wake,
		Encoder: &encoderAdapter{e: enc},
		Playing: pb,
		Stopper: pb,
		Volume:  pb,
		// words.txt of the command model: phrase ID → word (remote). No model means
		// nil: PhraseID returns -1 anyway, degrading to the stop word.
		CmdWords:       models.ReadCommandWords(cfg.StopwordDir),
		Models:         m,
		Chunk:          chunk,
		MicsN:          micsN,
		SpkN:           spkN,
		CapChans:       capChans,
		SpotterFeed:    cfg.SpotterFeed,
		Period:         time.Duration(chunk) * time.Second / time.Duration(capRate),
		HealReopen:     cfg.HealReopen,
		CommandContext: cfg.CommandContext,
		RNNTTimeout:    cfg.RNNTTimeout,
		VADHangover:    cfg.VADHangover,
		TurnDumpDir:    cfg.TurnDumpDir,
		TurnDumpMax:    cfg.TurnDumpMax,
		Stats:          st,

		VoiceprintTimeout:   cfg.VoiceprintTimeout,
		VoiceprintMaxSpeech: cfg.VoiceprintMaxSpeech,
		CAScore:             caReadable(caSt),
		SelfWake:            selfWake,
		SelfWakeLoopback:    cfg.SelfWakeLoopback,
		NoiseReducer:        nrMode,
		UplinkBeam:          cfg.UplinkBeam,
		Ultrasound:          usMeter,
	})
	pb.SetEmitter(eng.emit)
	ready := &devicev1.Ready{
		WakeEngine: devicev1.WakeEngine_WAKE_ENGINE_YANDEX_SPOTTER,
		VqeEngine:  devicev1.VqeEngine_VQE_ENGINE_YANDEX,
		WakeWords:  wakeWords(m),
		Models:     statuses,
	}
	log.Info("engine built", "chunk", chunk, "mics", micsN, "spk", spkN,
		"preroll_ms", eng.cfg.PrerollMs, "diag_every", eng.diagEvery, "wake_words", ready.WakeWords)
	return &engineParts{engine: eng, pb: pb, ring: ring, ready: ready}, nil
}
