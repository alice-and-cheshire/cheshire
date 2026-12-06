// config.go — the hub's settings, collected in one place. Before, main.go read them mixed with
// building the dependencies, the same thing (HASS_URL, WEATHER_CITY) was read twice, and there
// were two HA clients. Now settings are read once, an error in them stops the start with the
// key's name, and a test checks the whole parse.
//
// The source is settings.Source: the environment (settings.Env) or the environment over the store
// (docs/architecture.md §3). internal/providers chooses speech and the model in
// cmd/cheshire-hub/providers.go: it fills their Config fields (addresses, the phrase cache voice,
// ProviderStatus, LLMCheck) and puts the STT and TTS clients into Deps. Settings that others read
// (providers, built-in tools, Home Assistant) main checks with its own checks in ConfigFrom
// (cmd/cheshire-hub/hubconfig.go).
// Config is settings only; everything live (store, station registry, clients, music, agent) the
// hub gets in New through Deps (deps.go).
package hub

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/hub/endspeech"
	"github.com/alice-and-cheshire/cheshire/internal/people"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
)

// Defaults are only what does not depend on someone else's network. The STT, TTS and Home
// Assistant addresses, the home city and coordinates are different for everyone: the environment
// sets them, and without the required ones the hub does not start (an error with the variable's
// name is better than someone else's address).
const (
	defaultListenAddr  = ":9090"
	defaultSpotifyData = "/data/cheshire/spotify"
	// Phrase and voice cache on the same PVC as Spotify: the hub has no other.
	defaultPhraseDir     = "/data/cheshire/spotify/phrases"
	defaultSelfTestEvery = 5 * time.Minute
	// Voice profiles, memory and labels without a store (and where they are imported from once).
	defaultVoiceDir = "/data/cheshire/spotify/voices"
	// The turn journal in the database: 90 days. Enough to investigate a strange answer, and the
	// home's voices do not pile up for years.
	defaultTurnRetention = 90 * 24 * time.Hour
)

// Config — the hub's settings. ConfigFrom fills them, and main fills speech and the model for the
// UI (cmd/cheshire-hub/providers.go); dependencies are in Deps.
type Config struct {
	ListenAddr string
	// Version — the hub image version (UI, service.version of traces).
	Version string

	// Speech and model (main fills them from the providers, cmd/cheshire-hub/providers.go): STT
	// and TTS addresses, the recognition model for the journal, the voice for the phrase cache.
	SpeachesURL   string
	SpeachesModel string
	TTSURL        string
	TTSVoice      string
	// LLMModel and LLMEffort — what the UI shows until a turn has named the model itself.
	LLMModel  string
	LLMEffort string
	// Providers — which model provider is chosen and what is missing (UI, self-test);
	// LLMCheck — a cheap model check for the self-test (key accepted, server alive), nil if none.
	Providers ProviderStatus
	LLMCheck  func(context.Context) error

	// HomeCity — the home city (WEATHER_CITY): the agent's prompt names it, and weather questions
	// without a named city are about it; empty if not set.
	HomeCity string

	MQTT        MQTTConfig
	Spotify     SpotifyConfig
	ManifestURL string
	// TurnRetention — how long the turn journal lives in the database (CHESHIRE_TURN_RETENTION); 0 — forever.
	TurnRetention time.Duration
	// TraceContent — the turn's utterance and answer on its span (trace input and output in
	// Langfuse); main sets it from OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT (tracing.CaptureContent).
	TraceContent bool

	// PhraseDir — the fixed-phrase cache (phrases.go); empty means memory only.
	PhraseDir string
	// SelfTestEvery — the TTS → STT self-test period (selftest.go); 0 means off.
	SelfTestEvery time.Duration
	// VoiceDir — voice profiles, memory and schedule labels as files (internal/people) when there
	// is no store (Deps.People); empty means memory only. With a store this is the directory they
	// are imported from once.
	VoiceDir string
	// VoiceThreshold, VoiceMargin — the similarity threshold and the lead over the second profile; 0 — defaults.
	VoiceThreshold, VoiceMargin float64
	// ChildScore — the age classifier confidence at which an unknown voice goes in child mode
	// (childmode.go); 0 means the default. ChildByVoiceOff — the mode only by the profile flag
	// (CHESHIRE_CHILD_BY_VOICE=false).
	ChildScore      float64
	ChildByVoiceOff bool
	// DNDVolume — the volume ceiling in do-not-disturb (dnd.go); 0 means 25.
	DNDVolume int
	// DNDSchedule — do-not-disturb windows by room, name or device_id (lowercase).
	DNDSchedule map[string]DNDWindow

	// endSilence — the hub's end-of-speech detector; zero means the defaults.
	endSilence endspeech.Config
}

// defaultDNDVolume — the volume ceiling at night (quiet.DefaultVolumeCap).
const defaultDNDVolume = 25

// DNDWindow — a do-not-disturb window in minutes from midnight; across midnight From > To.
type DNDWindow struct{ From, To int }

// parseDNDSchedule — "bedroom=23:00-07:00;study=22:30-06:30": the key is a room, a station name
// or a device_id.
func parseDNDSchedule(s string) (map[string]DNDWindow, error) {
	out := map[string]DNDWindow{}
	for i, ent := range strings.Split(s, ";") {
		ent = strings.TrimSpace(ent)
		if ent == "" {
			continue
		}
		key, span, ok := strings.Cut(ent, "=")
		from, to, ok2 := strings.Cut(span, "-")
		if !ok || !ok2 || strings.TrimSpace(key) == "" {
			return nil, fmt.Errorf("CHESHIRE_DND_SCHEDULE entry %d: want station=HH:MM-HH:MM", i+1)
		}
		f, err1 := parseClock(from)
		t, err2 := parseClock(to)
		if err := errors.Join(err1, err2); err != nil || f == t {
			return nil, fmt.Errorf("CHESHIRE_DND_SCHEDULE entry %d: bad window %q", i+1, span)
		}
		out[strings.ToLower(strings.TrimSpace(key))] = DNDWindow{From: f, To: t}
	}
	return out, nil
}

func parseClock(s string) (int, error) {
	t, err := time.Parse("15:04", strings.TrimSpace(s))
	if err != nil {
		return 0, err
	}
	return t.Hour()*60 + t.Minute(), nil
}

// ProviderStatus — what the providers chose, without keys: the self-test and the UI name the model
// provider and what is missing. main fills it (cmd/cheshire-hub/providers.go).
type ProviderStatus struct {
	// LLM — the model provider: anthropic, openai or none.
	LLM string
	// NotConfigured — what is missing, by kind: {"llm": "LLM_API_KEY …"}; empty means all configured.
	NotConfigured map[string]string
}

// MQTTConfig — the broker of the hub's HA face; an empty Broker turns it off.
type MQTTConfig struct {
	Broker, Username, Password string
}

// SpotifyConfig — Spotify linking and Soloist. Without ClientID/ClientSecret there is no music;
// without PublicURL linked accounts play, but a new link cannot be started.
// PublicURL — CHESHIRE_PUBLIC_URL: the link callback is it + /spotify/callback.
type SpotifyConfig struct {
	ClientID, ClientSecret, PublicURL, DataDir string
	SoloistKey                                 string
}

// ConfigFrom reads the hub's settings from src. The error names the key: a pod with a typo in the
// deployment must not start silently with some default. checks — checks of settings the hub does
// not read itself, from main: providers (plan step 4), built-in tools and Home Assistant; their
// errors go where they were while ConfigFrom parsed them: after numbers and durations, before
// child mode.
func ConfigFrom(src settings.Source, checks ...func(settings.Source) error) (Config, error) {
	var errs []error
	num := func(key string, def float64) float64 {
		v, err := settings.Float(src, key, def)
		errs = append(errs, err)
		return v
	}
	dur := func(key string, def time.Duration) time.Duration {
		v, err := settings.Duration(src, key, def)
		if err == nil && v < 0 {
			err = fmt.Errorf("%s: negative duration", key)
		}
		errs = append(errs, err)
		return v
	}
	str := func(key, def string) string { return settings.String(src, key, def) }
	cfg := Config{
		ListenAddr: str("LISTEN_ADDR", defaultListenAddr),
		Version:    str("CHESHIRE_HUB_VERSION", ""),
		HomeCity:   str("WEATHER_CITY", ""),
		MQTT: MQTTConfig{
			Broker:   str("MQTT_BROKER", ""),
			Username: str("MQTT_USERNAME", ""),
			Password: settings.Raw(src, "MQTT_PASSWORD"),
		},
		Spotify: SpotifyConfig{
			ClientID:     str("SPOTIFY_CLIENT_ID", ""),
			ClientSecret: str("SPOTIFY_CLIENT_SECRET", ""),
			// SPOTIFY_AUTH_HOST (removed, settings.Retired) is the fallback while CHESHIRE_PUBLIC_URL is
			// empty: a deployment that sets only it keeps both the callback and the music.
			PublicURL:  strings.TrimRight(str("CHESHIRE_PUBLIC_URL", str("SPOTIFY_AUTH_HOST", "")), "/"),
			DataDir:    str("SPOTIFY_DATA_DIR", defaultSpotifyData),
			SoloistKey: str("SOLOIST_API_KEY", ""),
		},
		ManifestURL:    str("UPDATE_MANIFEST_URL", ""),
		PhraseDir:      str("CHESHIRE_PHRASE_DIR", defaultPhraseDir),
		SelfTestEvery:  dur("CHESHIRE_SELFTEST_INTERVAL", defaultSelfTestEvery),
		TurnRetention:  dur("CHESHIRE_TURN_RETENTION", defaultTurnRetention),
		VoiceDir:       str("CHESHIRE_VOICE_DIR", defaultVoiceDir),
		VoiceThreshold: num("CHESHIRE_VOICE_THRESHOLD", people.DefaultThreshold),
		VoiceMargin:    num("CHESHIRE_VOICE_MARGIN", people.DefaultMargin),
		ChildScore:     num("CHESHIRE_CHILD_SCORE", defaultChildScore),
	}
	for _, check := range checks {
		errs = append(errs, check(src))
	}
	byVoice, err := settings.Bool(src, "CHESHIRE_CHILD_BY_VOICE", true)
	errs = append(errs, err)
	cfg.ChildByVoiceOff = !byVoice
	if cfg.ChildScore <= 0 || cfg.ChildScore > 1 {
		errs = append(errs, fmt.Errorf("CHESHIRE_CHILD_SCORE: want (0,1], got %v", cfg.ChildScore))
	}
	cfg.DNDVolume, err = settings.Int(src, "CHESHIRE_DND_VOLUME", defaultDNDVolume)
	if err == nil && (cfg.DNDVolume < 0 || cfg.DNDVolume > 100) {
		err = fmt.Errorf("CHESHIRE_DND_VOLUME: want 0..100, got %d", cfg.DNDVolume)
	}
	errs = append(errs, err)
	if cfg.VoiceThreshold <= 0 || cfg.VoiceThreshold > 1 || cfg.VoiceMargin < 0 || cfg.VoiceMargin >= 1 {
		errs = append(errs, fmt.Errorf("CHESHIRE_VOICE_THRESHOLD/CHESHIRE_VOICE_MARGIN: want (0,1] and [0,1), got %v, %v",
			cfg.VoiceThreshold, cfg.VoiceMargin))
	}
	cfg.DNDSchedule, err = parseDNDSchedule(settings.Raw(src, "CHESHIRE_DND_SCHEDULE"))
	errs = append(errs, err)
	es, err := endspeech.ConfigFrom(src)
	errs = append(errs, err)
	cfg.endSilence = es
	if err := errors.Join(errs...); err != nil {
		return Config{}, err
	}
	return cfg, nil
}
