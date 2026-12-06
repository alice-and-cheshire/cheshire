package main

// providers.go — who answers turns, recognises and synthesises speech. A file of the PROVIDERS
// branch (docs/architecture.md §6, §8, docs/providers.md): the model and speech clients are built
// from settings (internal/providers); the UI's providers page has its own routes.

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/alice-and-cheshire/cheshire/internal/httpjson"
	"github.com/alice-and-cheshire/cheshire/internal/hub"
	"github.com/alice-and-cheshire/cheshire/internal/providers"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
	"github.com/alice-and-cheshire/cheshire/internal/speech"

	"google.golang.org/adk/v2/model"
)

// providerSet — the built providers.
type providerSet struct {
	// LLM — the agent's model (agent.Config.Model).
	LLM model.LLM
	STT speech.Transcriber
	TTS speech.Synthesizer
	// Routes — its own routes (provider check from the UI); nil if none.
	Routes routes
	// config, info — how the providers were chosen: the hub gets what it shows from them (hubConfig).
	config providers.Config
	info   providers.Info
}

// checkProviders — the provider values make sense. hub.ConfigFrom calls it at start and in the
// admin check (checkHubConfig): a value it cannot parse stops the start with the same "bad hub
// configuration" line and rejects the settings edit, as when hub.ConfigFrom parsed the providers
// itself (plan step 4); openProviders then parses them again and no longer fails.
func checkProviders(src settings.Source) error {
	_, err := providers.Resolve(src)
	return err
}

// openProviders — providers from settings. An unconfigured provider does not stop the start
// (WARN with the variable's name, fallback phrases, a banner on the providers page); a value
// that cannot be parsed does. Saving from the UI works if the settings source is the store
// (providers.SettingsWriter); without it the page only shows and checks.
func openProviders(ctx context.Context, log *slog.Logger, src settings.Source) (providerSet, error) {
	set, err := providers.FromSettings(ctx, log, src)
	if err != nil {
		return providerSet{}, err
	}
	writer, _ := src.(providers.SettingsWriter)
	reader, _ := src.(providers.SettingsReader)
	api := &providers.API{Settings: src, Writer: writer, Reader: reader, Running: set.Info, Log: log}
	h := api.Handler()
	return providerSet{
		LLM:    set.LLM,
		STT:    set.STT,
		TTS:    set.TTS,
		config: set.Config,
		info:   set.Info,
		Routes: func(mux *http.ServeMux, protect func(http.Handler) http.Handler) {
			guarded := protect(httpjson.Guard(h))
			mux.Handle("/ui/api/providers", guarded)
			mux.Handle("/ui/api/providers/", guarded)
		},
	}, nil
}

// hubConfig — providers for the hub: speech clients go into the dependencies, and into the
// settings go the addresses and models for the UI and the journal, the phrase cache voice,
// ProviderStatus and the model check for the self-test. Before, hub.ConfigFrom chose this itself
// by the same rules (plan step 4); the model check has its own client, as it did then.
func (p providerSet) hubConfig(cfg *hub.Config, deps *hub.Deps) {
	c := p.config
	deps.STT, deps.TTS = p.STT, p.TTS
	cfg.SpeachesURL = c.STT.URL
	cfg.SpeachesModel = c.STT.Model
	cfg.TTSURL = c.TTS.URL
	// Phrase cache key: for streaming speech it is the voice, as before (the cache on the volume stays valid).
	cfg.TTSVoice = c.TTS.CacheVoice()
	cfg.LLMModel = c.LLM.Model
	cfg.LLMEffort = c.LLM.Effort
	cfg.Providers = hub.ProviderStatus{LLM: p.info.LLM.Provider, NotConfigured: p.info.Missing()}
	cfg.LLMCheck = providers.CheckLLM(providers.NewLLM(c.LLM, providers.ModelTimeout))
}
