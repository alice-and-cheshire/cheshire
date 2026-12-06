package hub

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/hub/endspeech"
	"github.com/alice-and-cheshire/cheshire/internal/logging"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/tracing"
)

// clearHubEnv — the test sees only its own environment, not what is set in the shell.
// ConfigFromEnv — the hub's settings from the process environment (t.Setenv in tests).
func ConfigFromEnv() (Config, error) { return ConfigFrom(settings.Env) }

func clearHubEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"LISTEN_ADDR", "CHESHIRE_LOG_LEVEL", "CHESHIRE_HUB_VERSION", "SPEACHES_URL", "SPEACHES_MODEL",
		"TTS_URL", "TTS_VOICE", "HASS_URL", "HASS_TOKEN", "WEATHER_CITY",
		"CLAUDE_MODEL", "CLAUDE_EFFORT", "MQTT_BROKER", "MQTT_USERNAME", "MQTT_PASSWORD",
		"SPOTIFY_CLIENT_ID", "SPOTIFY_CLIENT_SECRET", "CHESHIRE_PUBLIC_URL", "SPOTIFY_DATA_DIR", "SOLOIST_API_KEY",
		"CHESHIRE_TURN_RETENTION", "UPDATE_MANIFEST_URL",
		"CHESHIRE_HUB_VAD_RATIO", "CHESHIRE_HUB_VAD_MIN", "CHESHIRE_HUB_VOICE_SHARE",
		"CHESHIRE_HUB_END_SILENCE_MS", "CHESHIRE_HUB_SPEECH_RUN_MS",
		"CHESHIRE_PHRASE_DIR", "CHESHIRE_SELFTEST_INTERVAL", "CHESHIRE_DND_VOLUME", "CHESHIRE_DND_SCHEDULE",
		"CHESHIRE_VOICE_DIR", "CHESHIRE_VOICE_THRESHOLD", "CHESHIRE_VOICE_MARGIN",
		"CHESHIRE_CHILD_SCORE", "CHESHIRE_CHILD_BY_VOICE",
		"STT_URL", "STT_MODEL", "STT_API_KEY", "STT_LANGUAGE", "STT_PROMPT", "TTS_PROVIDER", "TTS_MODEL", "TTS_API_KEY",
		"TTS_SAMPLE_RATE", "TTS_LANGUAGE", "LLM_PROVIDER", "LLM_API_KEY", "LLM_MODEL", "LLM_EFFORT", "LLM_BASE_URL",
		"ANTHROPIC_API_KEY", "NEBIUS_API_KEY", "MODEL", "TOKENFACTORY_BASE_URL",
	} {
		t.Setenv(k, "")
	}
	t.Setenv("CHESHIRE_STATIONS", "A1:Спальня:bedroom:tok")
	t.Setenv("SPEACHES_URL", "http://stt.example.lan/v1")
	t.Setenv("TTS_URL", "ws://tts.example.lan/v1/audio/speech/stream")
}

func TestConfigFromEnvDefaults(t *testing.T) {
	clearHubEnv(t)
	cfg, err := ConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	// Nothing of anyone else's by default: no city, no updates address.
	if cfg.ListenAddr != ":9090" || cfg.HomeCity != "" || cfg.ManifestURL != "" {
		t.Fatalf("defaults: %+v", cfg)
	}
	if cfg.endSilence != endspeech.Defaults() {
		t.Fatalf("end-of-speech detector: %+v", cfg.endSilence)
	}
	if cfg.ChildScore != defaultChildScore || cfg.ChildByVoiceOff {
		t.Fatalf("child mode: %v %v", cfg.ChildScore, cfg.ChildByVoiceOff)
	}
}

func TestConfigFromEnvOverrides(t *testing.T) {
	clearHubEnv(t)
	t.Setenv("WEATHER_CITY", "Москва")
	t.Setenv("CHESHIRE_HUB_END_SILENCE_MS", "2500")
	t.Setenv("CHESHIRE_HUB_VAD_RATIO", "2.5")
	t.Setenv("CHESHIRE_TURN_RETENTION", "720h")
	cfg, err := ConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HomeCity != "Москва" {
		t.Fatalf("city: %+v", cfg)
	}
	if cfg.TurnRetention != 720*time.Hour {
		t.Fatalf("journal retention: %v", cfg.TurnRetention)
	}
	if cfg.endSilence.EndSilenceMs != 2500 || cfg.endSilence.Ratio != 2.5 || cfg.endSilence.Min != endspeech.Defaults().Min {
		t.Fatalf("detector: %+v", cfg.endSilence)
	}
}

func TestConfigFromEnvErrors(t *testing.T) {
	for _, c := range []struct{ key, value, want string }{
		{"CHESHIRE_HUB_END_SILENCE_MS", "soon", "CHESHIRE_HUB_END_SILENCE_MS"},
		{"CHESHIRE_HUB_VAD_RATIO", "0", "CHESHIRE_HUB_VAD_RATIO must be positive"},
		{"CHESHIRE_HUB_SPEECH_RUN_MS", "-5", "must be positive"},
		{"CHESHIRE_CHILD_SCORE", "1.5", "CHESHIRE_CHILD_SCORE"},
		{"CHESHIRE_CHILD_BY_VOICE", "maybe", "CHESHIRE_CHILD_BY_VOICE"},
	} {
		t.Run(c.key+"="+c.value, func(t *testing.T) {
			clearHubEnv(t)
			t.Setenv(c.key, c.value)
			_, err := ConfigFromEnv()
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %v, want %q", err, c.want)
			}
		})
	}
}

// The session's trace level is the same as the hub logger's (tracing.LevelTrace) and the speaker daemons'.
func TestLevelTrace(t *testing.T) {
	for name, level := range map[string]slog.Level{"tracing": tracing.LevelTrace, "logging": logging.LevelTrace,
		"logging.ParseLevel": logging.ParseLevel("trace")} {
		if level != levelTrace {
			t.Errorf("trace: hub %v, %s %v", levelTrace, name, level)
		}
	}
}

func TestConfigFeatures(t *testing.T) {
	clearHubEnv(t)
	cfg, err := ConfigFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PhraseDir != defaultPhraseDir || cfg.SelfTestEvery != defaultSelfTestEvery || cfg.DNDVolume != defaultDNDVolume ||
		len(cfg.DNDSchedule) != 0 || cfg.TurnRetention != defaultTurnRetention {
		t.Fatalf("defaults: %+v", cfg)
	}
	t.Setenv("CHESHIRE_DND_SCHEDULE", "bedroom=23:00-07:00")
	t.Setenv("CHESHIRE_SELFTEST_INTERVAL", "0")
	if cfg, err = ConfigFromEnv(); err != nil || cfg.DNDSchedule["bedroom"] != (DNDWindow{From: 23 * 60, To: 7 * 60}) || cfg.SelfTestEvery != 0 {
		t.Fatalf("set: %+v %v", cfg.DNDSchedule, err)
	}
	for k, v := range map[string]string{
		"CHESHIRE_DND_SCHEDULE": "bedroom=23-07", "CHESHIRE_DND_VOLUME": "150", "CHESHIRE_SELFTEST_INTERVAL": "-1m",
	} {
		t.Run(k, func(t *testing.T) {
			clearHubEnv(t)
			t.Setenv(k, v)
			if _, err := ConfigFromEnv(); err == nil || !strings.Contains(err.Error(), k) {
				t.Fatalf("%s=%s: %v", k, v, err)
			}
		})
	}
}

// ConfigFrom reads only settings: the hub gets the station registry and the store in Deps (main
// builds them from the store), so CHESHIRE_STATIONS is neither needed nor checked here.
func TestConfigFromSettingsOnly(t *testing.T) {
	env := settings.Map{"SPEACHES_URL": "http://stt.example.lan/v1", "TTS_URL": "ws://tts.example.lan/v1/audio/speech/stream"}
	if _, err := ConfigFrom(env); err != nil {
		t.Fatal(err)
	}
	if _, err := ConfigFrom(settings.Layered(env, settings.Map{"CHESHIRE_STATIONS": "broken"})); err != nil {
		t.Fatalf("the registry is not ConfigFrom's business: %v", err)
	}
}

// The Spotify callback is CHESHIRE_PUBLIC_URL; the removed SPOTIFY_AUTH_HOST is the fallback while it is absent.
func TestSpotifyPublicURL(t *testing.T) {
	env := settings.Map{"SPEACHES_URL": "http://stt.example.lan/v1", "TTS_URL": "ws://tts.example.lan/v1/audio/speech/stream",
		"SPOTIFY_AUTH_HOST": "https://spotify.example.lan/"}
	cfg, err := ConfigFrom(env)
	if err != nil || cfg.Spotify.PublicURL != "https://spotify.example.lan" {
		t.Fatalf("fallback address: %q %v", cfg.Spotify.PublicURL, err)
	}
	env["CHESHIRE_PUBLIC_URL"] = "https://hub.example.lan"
	if cfg, err = ConfigFrom(env); err != nil || cfg.Spotify.PublicURL != "https://hub.example.lan" {
		t.Fatalf("public address: %q %v", cfg.Spotify.PublicURL, err)
	}
}
