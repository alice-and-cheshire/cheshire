// config.go: audiod settings: the platform profile in code plus overrides from
// env, parsed and validated once when the engine is built.
//
// Before profiles all Mini settings lived in the external start-audiod wrapper script on
// the speaker itself (docs/mini-port.md) and were lost when it was reset. Now the Mini
// profile is here; env still overrides every field, as before, so
// existing wrappers work unchanged.
package main

import (
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/audio/alsa"
	"github.com/alice-and-cheshire/cheshire/internal/audio/biotraits"
	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

// Speaker platforms: Yandex's code names.
const (
	platformMidi = "cucumber"
	platformMini = "yandexmini"
)

// defaultVoiceprintDir is the ECAPA body/head of the stock firmware (bio_lingware): present on both
// the Midi and the Mini (docs/alice-models.md).
const defaultVoiceprintDir = "/system/vendor/quasar/bio_lingware/tflite-online-ecapa-tdnn-frontend"

// defaultRNNTDir is the local ASR model downloaded by the stock firmware.
const defaultRNNTDir = "/data/quasar/data/custom_asr_lingware_models/bf55b62d-61f1-4b10-bda8-d2f5f75b4c79"

// audiodConfig is everything that used to be read from env in place.
type audiodConfig struct {
	Platform string // cucumber | yandexmini

	YevilLib        string // CHESHIRE_YEVIL_LIB
	VQEPreset       string // CHESHIRE_VQE_PRESET
	VQEModels       string // CHESHIRE_VQE_MODELS
	MultiConfPreset string // CHESHIRE_MULTICONF_PRESET
	// SpotterDir is the «Алиса» directory (CHESHIRE_SPOTTER_DIR); "" means the stock one or
	// the model downloaded by the firmware (models.ResolveSpotter).
	SpotterDir string
	// SpotterFeed/SpotterChannels are the feed of «Алиса» and its channels
	// (CHESHIRE_SPOTTER_FEED, CHESHIRE_SPOTTER_CHANNELS). The extra wake words take
	// the same channels: they listen to the same feed.
	SpotterFeed     []feedChan
	SpotterChannels []int
	StopwordDir     string // CHESHIRE_STOPWORD_DIR; "" means the stock or downloaded one

	CaptureDevice string // CHESHIRE_CAPTURE
	// CaptureChannels is CHESHIRE_CAPTURE_CHANNELS; 0 means the preset's mics+reference.
	CaptureChannels int
	CaptureFormat   string // CHESHIRE_CAPTURE_FORMAT: s16 | s32
	CaptureShift    int    // CHESHIRE_CAPTURE_SHIFT
	// CapturePeriod is CHESHIRE_CAPTURE_PERIOD; 0 means by preset (capturePeriod).
	CapturePeriod int

	OpusLib        string // CHESHIRE_OPUS_LIB
	PlaybackDevice string // CHESHIRE_PLAYBACK
	HoldOpen       bool   // CHESHIRE_PLAYBACK_HOLD_OPEN

	HealReopen bool // CHESHIRE_HEAL_MODE=reopen

	ExtraWake       bool   // CHESHIRE_EXTRA_WAKE
	ContextCommands bool   // CHESHIRE_CONTEXT_COMMANDS
	CommandContext  string // CHESHIRE_COMMAND_CONTEXT
	VADModel        bool   // CHESHIRE_VAD_MODEL
	VADModelDir     string // CHESHIRE_VAD_MODEL_DIR
	Intonation      bool   // CHESHIRE_INTONATION
	RNNT            bool   // CHESHIRE_RNNT
	RNNTDir         string // CHESHIRE_RNNT_DIR
	RNNTTimeout     time.Duration
	VADHangover     time.Duration // CHESHIRE_VAD_HANGOVER_MS
	TurnDumpDir     string        // CHESHIRE_TURN_DUMP_DIR: recording turns per channel (turndump.go)
	UplinkBeam      bool          // CHESHIRE_UPLINK_BEAM: in silence the hub gets the array beam (uplink.go)
	TurnDumpMax     int           // CHESHIRE_TURN_DUMP_MAX
	// Voiceprint is the ECAPA voiceprint of an utterance in SpeechEnded (CHESHIRE_VOICEPRINT).
	Voiceprint        bool
	VoiceprintDir     string        // CHESHIRE_VOICEPRINT_DIR
	VoiceprintTimeout time.Duration // CHESHIRE_VOICEPRINT_TIMEOUT_MS
	// VoiceprintMaxSpeech is how much speech from its start goes into the voiceprint (CHESHIRE_VOICEPRINT_MAX_MS).
	VoiceprintMaxSpeech time.Duration
	// SpeakerTraits is sex and age from the voiceprint (CHESHIRE_SPEAKER_TRAITS): only
	// where the voiceprint is computed.
	SpeakerTraits    bool
	SpeakerTraitsDir string // CHESHIRE_SPEAKER_TRAITS_DIR, bio_lingware
	// CAScore is the counter-activation score in WakeDetected (CHESHIRE_CA_SCORE).
	CAScore bool
	// SelfWakeGuard rejects «Алиса» from the speaker's own loudspeaker (CHESHIRE_SELF_WAKE_GUARD).
	SelfWakeGuard bool
	// SelfWakeLoopback is which VQE reference channel the watchdog listens to (CHESHIRE_SELF_WAKE_LOOPBACK):
	// Midi 1 (ch5; ch4 is ultrasound and silent under music), Mini 0 (ch6).
	SelfWakeLoopback int
	// NoiseReducer is the VQE neural noise reducer on the turn's audio (CHESHIRE_NR=off|blend|wet).
	NoiseReducer nrMode
	// UltrasoundTelemetry is the passive ultrasound meter (CHESHIRE_ULTRASOUND_TELEMETRY).
	UltrasoundTelemetry bool
}

// profile returns the platform defaults. Midi is as it always was; Mini is
// taken from the working start-audiod wrapper (docs/mini-port.md, "Current Mini 1 wrapper (start-audiod)").
func profile(platform string) audiodConfig {
	c := audiodConfig{
		Platform:        platformMidi,
		VQEPreset:       yevil.DefaultVQEPreset,
		MultiConfPreset: yevil.StockMultiConfPreset,
		SpotterFeed:     stockFeed,
		SpotterChannels: []int{0, 3, 4},
		CaptureDevice:   alsa.CaptureDevice,
		CaptureFormat:   "s16",
		CaptureShift:    16,
		PlaybackDevice:  alsa.PlaybackDevice,
		// «Яндекс» and «Ясмина» are first stage only, without the NPU verifier of «Алиса»:
		// «Ясмина» fired on ordinary conversation 10 times an evening (Midi,
		// 2026-11-28). They are turned on explicitly, CHESHIRE_EXTRA_WAKE=1.
		ExtraWake:       false,
		ContextCommands: true,
		VADModel:        true,
		Intonation:      true,
		RNNTDir:         defaultRNNTDir,
		RNNTTimeout:     rnntTimeout,
		VADHangover:     vadHangover,
		// Midi: in silence the hub hears the pm3 beam, not AEC (uplink.go, recordings of 2026-12-01).
		UplinkBeam: true,
		// The voiceprint is on where there is a model (the rootfs of both speakers); without the files it is
		// ABSENT and costs nothing.
		Voiceprint:          true,
		VoiceprintDir:       defaultVoiceprintDir,
		VoiceprintTimeout:   voiceprintTimeout,
		VoiceprintMaxSpeech: voiceprintMaxSpeech,
		// The classifiers (10 and 6 KB) add nothing visible to memory and cost
		// ~0.1 ms per utterance on both speakers: on wherever there is a voiceprint.
		SpeakerTraits:    true,
		SpeakerTraitsDir: biotraits.DefaultDir,
		// The library computes counter-activation on every word anyway: reading it costs
		// ~0.2 ms once per «Алиса».
		CAScore: true,
		// The watchdog is a second «Алиса» spotter only while music plays.
		SelfWakeGuard:    true,
		SelfWakeLoopback: 1,
		// Blend with the noise reducer: on synthetic data best or equal in 4 of 5 cases, the Midi
		// tick with it is ~23 ms of 32 (noise_reducer.go). CHESHIRE_NR=off turns it off.
		NoiseReducer: nrBlend,
		// Ultrasound telemetry: 4 FFTs of 2048 every 100 ms on its own thread (~1% of a core),
		// the audio thread only copies the chunk. It only watches, decides nothing and emits nothing.
		UltrasoundTelemetry: true,
	}
	if platform == platformMini {
		c.Platform = platformMini
		c.VQEPreset = platformMini
		// The stock firmware opens the dmicarray PCM: a route plugin with ×8 microphone gain;
		// raw hw:0,2 is 18 dB quieter than the models expect. And only S32: in S16
		// the driver returns dead data.
		c.CaptureDevice = "dmicarray"
		c.CaptureFormat = "s32"
		c.CaptureChannels = 8 // 4 mics + 2 unknown + 2 reference
		c.MultiConfPreset = "Yandex yandexmini"
		// The Mini model: 1×type-0 + 1×type-4 → [PM0, Mixed] on channels {0,4};
		// other combinations fail to create the spotter.
		c.SpotterFeed = []feedChan{{yevil.OutputProcessedMic, 0}, {yevil.OutputMixed, 0}}
		c.SpotterChannels = []int{0, 4}
		// The Mini has no noise reducer: neither a model file nor a mode in the yandexmini preset
		// (DUMMY in all modes), and the Mini tick is ~12 ms of 16 anyway. CHESHIRE_NR is
		// ignored here (loadConfig).
		c.NoiseReducer = nrOff
		c.UplinkBeam = false // channels were not compared on the Mini
		// The Mini's reference is ch6-7 at the end of capture: the first of them is what plays.
		c.SelfWakeLoopback = 0
		// 48 kHz capture: Nyquist is 24 kHz, there is almost no ultrasound; the env switched on would
		// still hit the rate limit (buildUltrasound).
		c.UltrasoundTelemetry = false
		// The voiceprint is on here too (it was off until 2026-11-29: memory had not been measured).
		// ECAPA probe on Mini 1: the model loads in 18-20 ms and adds
		// 3-8 MB to the process (libtflite is already mapped by yevil), a 1.2 s utterance takes 75 ms
		// of one A53, 8.8 s takes 0.67 s; MemAvailable stayed at 130-145 MB the whole time ("free
		// ~50 MB" excludes the reclaimable page cache). On the Mini libtflite.so lives only in
		// /data/cheshire/lib next to libyandex_evil.so: sharedTFLite finds it.
		// Turn it off with CHESHIRE_VOICEPRINT=0.
		// Memory does not grow with the utterance length, although the head is replanned for every new
		// length: 400 utterances from 1 to 12 s give RSS 12.3-12.9 MB (ecapa-check -soak, 2026-11-29).
	}
	return c
}

// envSource is the env to parse (a map in tests).
type envSource func(string) string

// detectPlatform checks CHESHIRE_PLATFORM, then the VQE preset of the Mini wrappers, then the hardware:
// only the Midi has a framebuffer ring (cheshired decides the same way).
func detectPlatform(env envSource, exists func(string) bool) string {
	switch strings.ToLower(strings.TrimSpace(env("CHESHIRE_PLATFORM"))) {
	case "mini", platformMini:
		return platformMini
	case "midi", platformMidi:
		return platformMidi
	}
	if env("CHESHIRE_VQE_PRESET") == platformMini {
		return platformMini
	}
	if exists("/dev/fb0") {
		return platformMidi
	}
	if exists("/dev/i2c-0") {
		return platformMini
	}
	return platformMidi
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// loadConfig returns the platform profile with the env overrides. An error only on
// values the engine would not build with anyway.
func loadConfig(log *slog.Logger, env envSource, exists func(string) bool) (audiodConfig, error) {
	c := profile(detectPlatform(env, exists))
	str := func(name string, dst *string) {
		if v := env(name); v != "" {
			*dst = v
		}
	}
	flag := func(name string, dst *bool) { *dst = parseBool(log, name, env(name), *dst) }
	var errs []string
	num := func(name string, dst *int) {
		v := env(name)
		if v == "" {
			return
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			// as before, garbage means the profile value, but no longer silently
			log.Warn("env: not a non-negative integer, using default", "name", name, "value", v, "default", *dst)
			return
		}
		*dst = n
	}
	str("CHESHIRE_YEVIL_LIB", &c.YevilLib)
	str("CHESHIRE_VQE_PRESET", &c.VQEPreset)
	str("CHESHIRE_VQE_MODELS", &c.VQEModels)
	str("CHESHIRE_MULTICONF_PRESET", &c.MultiConfPreset)
	str("CHESHIRE_SPOTTER_DIR", &c.SpotterDir)
	str("CHESHIRE_STOPWORD_DIR", &c.StopwordDir)
	if v := env("CHESHIRE_SPOTTER_FEED"); v != "" {
		feed, err := parseSpotterFeed(v)
		if err != nil {
			errs = append(errs, err.Error())
		} else {
			c.SpotterFeed = feed
		}
	}
	if v := env("CHESHIRE_SPOTTER_CHANNELS"); v != "" {
		if ch, ok := parseInts(v); ok {
			c.SpotterChannels = ch
		} else {
			log.Warn("env: not a list of integers, using default", "name", "CHESHIRE_SPOTTER_CHANNELS", "value", v)
		}
	}
	str("CHESHIRE_CAPTURE", &c.CaptureDevice)
	num("CHESHIRE_CAPTURE_CHANNELS", &c.CaptureChannels)
	str("CHESHIRE_CAPTURE_FORMAT", &c.CaptureFormat)
	num("CHESHIRE_CAPTURE_SHIFT", &c.CaptureShift)
	num("CHESHIRE_CAPTURE_PERIOD", &c.CapturePeriod)
	str("CHESHIRE_OPUS_LIB", &c.OpusLib)
	str("CHESHIRE_PLAYBACK", &c.PlaybackDevice)
	flag("CHESHIRE_PLAYBACK_HOLD_OPEN", &c.HoldOpen)
	c.HealReopen = env("CHESHIRE_HEAL_MODE") == "reopen"
	flag("CHESHIRE_EXTRA_WAKE", &c.ExtraWake)
	flag("CHESHIRE_CONTEXT_COMMANDS", &c.ContextCommands)
	str("CHESHIRE_COMMAND_CONTEXT", &c.CommandContext)
	flag("CHESHIRE_VAD_MODEL", &c.VADModel)
	str("CHESHIRE_VAD_MODEL_DIR", &c.VADModelDir)
	flag("CHESHIRE_INTONATION", &c.Intonation)
	flag("CHESHIRE_RNNT", &c.RNNT)
	str("CHESHIRE_RNNT_DIR", &c.RNNTDir)
	ms := int(c.RNNTTimeout / time.Millisecond)
	num("CHESHIRE_RNNT_TIMEOUT_MS", &ms)
	c.RNNTTimeout = time.Duration(ms) * time.Millisecond
	hangMs := int(c.VADHangover / time.Millisecond)
	num("CHESHIRE_VAD_HANGOVER_MS", &hangMs)
	c.VADHangover = time.Duration(max(hangMs, 0)) * time.Millisecond
	str("CHESHIRE_TURN_DUMP_DIR", &c.TurnDumpDir)
	// A directory flag: on the Midi audiod's env is set by the stock launcher from /system, and without restarting it
	// the variable cannot be changed. If the directory exists, turns are written there; delete it and recording is off.
	if c.TurnDumpDir == "" && exists(turnDumpFlagDir) {
		c.TurnDumpDir = turnDumpFlagDir
	}
	c.TurnDumpMax = 40
	num("CHESHIRE_TURN_DUMP_MAX", &c.TurnDumpMax)
	flag("CHESHIRE_VOICEPRINT", &c.Voiceprint)
	str("CHESHIRE_VOICEPRINT_DIR", &c.VoiceprintDir)
	vpMs := int(c.VoiceprintTimeout / time.Millisecond)
	num("CHESHIRE_VOICEPRINT_TIMEOUT_MS", &vpMs)
	c.VoiceprintTimeout = time.Duration(vpMs) * time.Millisecond
	vpMax := int(c.VoiceprintMaxSpeech / time.Millisecond)
	num("CHESHIRE_VOICEPRINT_MAX_MS", &vpMax)
	c.VoiceprintMaxSpeech = time.Duration(vpMax) * time.Millisecond
	flag("CHESHIRE_UPLINK_BEAM", &c.UplinkBeam)
	flag("CHESHIRE_CA_SCORE", &c.CAScore)
	flag("CHESHIRE_SELF_WAKE_GUARD", &c.SelfWakeGuard)
	num("CHESHIRE_SELF_WAKE_LOOPBACK", &c.SelfWakeLoopback)
	if v := env("CHESHIRE_NR"); v != "" {
		switch m, ok := parseNRMode(v); {
		case !ok:
			log.Warn("env: CHESHIRE_NR is off|blend|wet, using default", "value", v, "default", c.NoiseReducer)
		case c.Platform == platformMini && m != nrOff:
			log.Warn("noise reducer: unsupported on platform, CHESHIRE_NR ignored", "platform", c.Platform)
		default:
			c.NoiseReducer = m
		}
	}
	flag("CHESHIRE_ULTRASOUND_TELEMETRY", &c.UltrasoundTelemetry)
	flag("CHESHIRE_SPEAKER_TRAITS", &c.SpeakerTraits)
	str("CHESHIRE_SPEAKER_TRAITS_DIR", &c.SpeakerTraitsDir)
	if _, err := alsa.ParseFormat(c.CaptureFormat); err != nil {
		errs = append(errs, err.Error())
	}
	if len(errs) > 0 {
		return c, fmt.Errorf("audiod settings: %s", strings.Join(errs, "; "))
	}
	return c, nil
}

// parseBool accepts 1/true/yes/on and 0/false/no/off; empty means the default, garbage means the default with
// a warning. Flags used to be compared with "0"/"1" or "not empty" in place:
// CHESHIRE_PLAYBACK_HOLD_OPEN=0 turned hold-open on.
func parseBool(log *slog.Logger, name, raw string, def bool) bool {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "":
		return def
	case "yes", "on":
		return true
	case "no", "off":
		return false
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		log.Warn("env: not a boolean, using default", "name", name, "value", v, "default", def)
		return def
	}
	return b
}

// parseInts turns "0,3,4" into []int; an empty element or garbage is refused.
func parseInts(s string) ([]int, bool) {
	var out []int
	for _, f := range strings.Split(s, ",") {
		n, err := strconv.Atoi(f)
		if err != nil || n < 0 {
			return nil, false
		}
		out = append(out, n)
	}
	return out, true
}

// parseSpotterFeed parses the feed spec from env: pm0..pm3 (processed mic),
// mixed (2/0), lb0/lb1 (loopback reference), aec0/aec1.
func parseSpotterFeed(s string) ([]feedChan, error) {
	var out []feedChan
	for _, f := range strings.Split(s, ",") {
		switch {
		case f == "mixed":
			out = append(out, feedChan{yevil.OutputMixed, 0})
		case f == "lb0":
			out = append(out, feedChan{yevil.OutputLoopback, 0})
		case f == "lb1":
			out = append(out, feedChan{yevil.OutputLoopback, 1})
		case f == "aec0":
			out = append(out, feedChan{yevil.OutputAECSpeech, 0})
		case f == "aec1":
			out = append(out, feedChan{yevil.OutputAECSpeech, 1})
		case strings.HasPrefix(f, "pm") && len(f) == 3 && f[2] >= '0' && f[2] <= '3':
			out = append(out, feedChan{yevil.OutputProcessedMic, int(f[2] - '0')})
		default:
			return nil, fmt.Errorf("feed channel %q: pm0..pm3, mixed, lb0, lb1, aec0, aec1", f)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("empty spotter feed")
	}
	return out, nil
}

// capturePeriod is the ALSA capture period. Usually equal to the VQE chunk. The Mini's PDM driver holds a buffer
// of only 1024 frames, and the shorter the period, the earlier the read thread sees data and the more
// margin it has before a loss: 16 ms at a period of 256 versus 10.7 ms at 512. 256 is also what the native
// firmware uses (quasar.cfg, audioDevice.periodSize).
func capturePeriod(preset string, chunk int) int {
	if preset == platformMini {
		return 256
	}
	return chunk
}

// turnDumpFlagDir: turn recording is on if this directory exists (turndump.go).
const turnDumpFlagDir = "/data/cheshire/turndump"
