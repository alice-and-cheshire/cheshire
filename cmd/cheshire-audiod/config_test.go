package main

import (
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/audio/alsa"
	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

func mapEnv(m map[string]string) envSource { return func(k string) string { return m[k] } }

func noFiles(string) bool { return false }

// Regression B13: CHESHIRE_PLAYBACK_HOLD_OPEN=0 turned hold-open on: the check was "not empty".
func TestParseBool(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	for v, want := range map[string]bool{
		"1": true, "true": true, "YES": true, "on": true,
		"0": false, "false": false, "no": false, "Off": false,
	} {
		if got := parseBool(log, "X", v, !want); got != want {
			t.Errorf("%q = %v, want %v", v, got, want)
		}
	}
	for _, def := range []bool{true, false} {
		if parseBool(log, "X", "", def) != def || parseBool(log, "X", "maybe", def) != def {
			t.Error("empty and garbage mean the default")
		}
	}
	cfg, err := loadConfig(log, mapEnv(map[string]string{"CHESHIRE_PLAYBACK_HOLD_OPEN": "0"}), noFiles)
	if err != nil || cfg.HoldOpen {
		t.Fatal("HOLD_OPEN=0 means off")
	}
}

// Midi without env: exactly the old defaults.
func TestMidiProfileDefaults(t *testing.T) {
	cfg, err := loadConfig(slog.New(slog.DiscardHandler), mapEnv(nil), func(p string) bool { return p == "/dev/fb0" })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Platform != platformMidi || cfg.VQEPreset != yevil.DefaultVQEPreset ||
		cfg.MultiConfPreset != yevil.StockMultiConfPreset || !slices.Equal(cfg.SpotterChannels, []int{0, 3, 4}) ||
		!slices.Equal(cfg.SpotterFeed, stockFeed) || cfg.CaptureDevice != alsa.CaptureDevice ||
		cfg.CaptureFormat != "s16" || cfg.CaptureShift != 16 || cfg.CaptureChannels != 0 ||
		cfg.PlaybackDevice != alsa.PlaybackDevice || cfg.HoldOpen || cfg.HealReopen || cfg.RNNT ||
		cfg.ExtraWake || !cfg.ContextCommands || !cfg.VADModel || !cfg.Intonation ||
		cfg.RNNTDir != defaultRNNTDir || cfg.RNNTTimeout != rnntTimeout {
		t.Fatalf("Midi: %+v", cfg)
	}
}

// Mini: what used to live in the start-audiod wrapper.
func TestMiniProfile(t *testing.T) {
	cfg, err := loadConfig(slog.New(slog.DiscardHandler), mapEnv(map[string]string{"CHESHIRE_VQE_PRESET": "yandexmini"}), noFiles)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Platform != platformMini || cfg.CaptureDevice != "dmicarray" || cfg.CaptureFormat != "s32" ||
		cfg.CaptureShift != 16 || cfg.CaptureChannels != 8 || cfg.MultiConfPreset != "Yandex yandexmini" ||
		!slices.Equal(cfg.SpotterChannels, []int{0, 4}) || len(cfg.SpotterFeed) != 2 ||
		cfg.SpotterFeed[1] != (feedChan{yevil.OutputMixed, 0}) {
		t.Fatalf("Mini: %+v", cfg)
	}
	if capturePeriod(cfg.VQEPreset, 768) != 256 || capturePeriod(yevil.DefaultVQEPreset, 3072) != 3072 {
		t.Fatal("capture period")
	}
	// The voiceprint is on by default on the Mini (it fit in memory, probe 2026-11-29).
	if !cfg.Voiceprint {
		t.Fatal("Mini: voiceprint is off")
	}
}

// Every field is overridden by env, as before.
func TestEnvOverridesProfile(t *testing.T) {
	cfg, err := loadConfig(slog.New(slog.DiscardHandler), mapEnv(map[string]string{
		"CHESHIRE_PLATFORM":         "mini",
		"CHESHIRE_YEVIL_LIB":        "/data/cheshire/lib/libyandex_evil.so",
		"CHESHIRE_CAPTURE":          "hw:0,2",
		"CHESHIRE_CAPTURE_FORMAT":   "s16",
		"CHESHIRE_CAPTURE_SHIFT":    "0",
		"CHESHIRE_CAPTURE_CHANNELS": "6",
		"CHESHIRE_CAPTURE_PERIOD":   "512",
		"CHESHIRE_SPOTTER_FEED":     "mixed,pm0,aec0",
		"CHESHIRE_SPOTTER_CHANNELS": "4,0,1",
		"CHESHIRE_SPOTTER_DIR":      "/data/quasar/data/spotter_model/x",
		"CHESHIRE_PLAYBACK":         "default",
		"CHESHIRE_HEAL_MODE":        "reopen",
		"CHESHIRE_EXTRA_WAKE":       "0",
		"CHESHIRE_CONTEXT_COMMANDS": "false",
		"CHESHIRE_COMMAND_CONTEXT":  "navi",
		"CHESHIRE_VAD_MODEL":        "0",
		"CHESHIRE_VAD_MODEL_DIR":    "/tmp/vad",
		"CHESHIRE_INTONATION":       "0",
		"CHESHIRE_RNNT":             "1",
		"CHESHIRE_RNNT_DIR":         "/tmp/rnnt",
		"CHESHIRE_RNNT_TIMEOUT_MS":  "1500",
		"CHESHIRE_OPUS_LIB":         "/data/cheshire/lib/libopus.so",
		"CHESHIRE_MULTICONF_PRESET": "Yandex cucumber",
		"CHESHIRE_STOPWORD_DIR":     "/tmp/cmd",
		"CHESHIRE_VQE_MODELS":       "/tmp/vqe",
	}), noFiles)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.CaptureDevice != "hw:0,2" || cfg.CaptureFormat != "s16" || cfg.CaptureShift != 0 ||
		cfg.CaptureChannels != 6 || cfg.CapturePeriod != 512 || len(cfg.SpotterFeed) != 3 ||
		!slices.Equal(cfg.SpotterChannels, []int{4, 0, 1}) || cfg.SpotterDir == "" ||
		cfg.PlaybackDevice != "default" || !cfg.HealReopen || cfg.ExtraWake || cfg.ContextCommands ||
		cfg.CommandContext != "navi" || cfg.VADModel || cfg.VADModelDir != "/tmp/vad" || cfg.Intonation ||
		!cfg.RNNT || cfg.RNNTDir != "/tmp/rnnt" || cfg.RNNTTimeout != 1500*time.Millisecond ||
		cfg.OpusLib == "" || cfg.YevilLib == "" || cfg.MultiConfPreset != "Yandex cucumber" ||
		cfg.StopwordDir != "/tmp/cmd" || cfg.VQEModels != "/tmp/vqe" {
		t.Fatalf("overrides: %+v", cfg)
	}
}

func TestConfigRejectsBadValues(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	if _, err := loadConfig(log, mapEnv(map[string]string{"CHESHIRE_SPOTTER_FEED": "pm9"}), noFiles); err == nil {
		t.Fatal("a bad feed is a build error, as before")
	}
	if _, err := loadConfig(log, mapEnv(map[string]string{"CHESHIRE_CAPTURE_FORMAT": "f32"}), noFiles); err == nil {
		t.Fatal("bad format")
	}
	cfg, err := loadConfig(log, mapEnv(map[string]string{
		"CHESHIRE_CAPTURE_SHIFT": "x", "CHESHIRE_SPOTTER_CHANNELS": "0,,4", "CHESHIRE_CAPTURE_CHANNELS": "-1"}), noFiles)
	if err != nil || cfg.CaptureShift != 16 || !slices.Equal(cfg.SpotterChannels, []int{0, 3, 4}) || cfg.CaptureChannels != 0 {
		t.Fatalf("garbage means the profile value: %+v %v", cfg, err)
	}
}

func TestDetectPlatform(t *testing.T) {
	has := func(paths ...string) func(string) bool {
		return func(p string) bool { return slices.Contains(paths, p) }
	}
	for _, tc := range []struct {
		env    map[string]string
		exists func(string) bool
		want   string
	}{
		{nil, has(), platformMidi},
		{nil, has("/dev/fb0", "/dev/i2c-0"), platformMidi},
		{nil, has("/dev/i2c-0"), platformMini},
		{map[string]string{"CHESHIRE_VQE_PRESET": "yandexmini"}, has("/dev/fb0"), platformMini},
		{map[string]string{"CHESHIRE_PLATFORM": "midi"}, has("/dev/i2c-0"), platformMidi},
		{map[string]string{"CHESHIRE_PLATFORM": "YandexMini"}, has(), platformMini},
	} {
		if got := detectPlatform(mapEnv(tc.env), tc.exists); got != tc.want {
			t.Errorf("%v: %s, want %s", tc.env, got, tc.want)
		}
	}
}

func TestParseSpotterFeed(t *testing.T) {
	feed, err := parseSpotterFeed("pm0,pm3,mixed,lb0,lb1,aec0,aec1")
	if err != nil || len(feed) != 7 || feed[1] != (feedChan{yevil.OutputProcessedMic, 3}) ||
		feed[4] != (feedChan{yevil.OutputLoopback, 1}) || feed[6] != (feedChan{yevil.OutputAECSpeech, 1}) {
		t.Fatalf("%v %v", feed, err)
	}
	for _, bad := range []string{"", "pm4", "pm", "mixed,", "lb2"} {
		if _, err := parseSpotterFeed(bad); err == nil {
			t.Errorf("%q must be rejected", bad)
		}
	}
}
