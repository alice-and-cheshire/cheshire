package agent

import (
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/hass"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
)

// homeLocation is the home zone from HOME_TIMEZONE; without it the process zone (usually
// UTC).
func homeLocation(src settings.Source) (*time.Location, error) {
	tz := settings.String(src, "HOME_TIMEZONE", "")
	if tz == "" {
		return time.Local, nil
	}
	l, err := time.LoadLocation(tz)
	if err != nil {
		return nil, fmt.Errorf("%w: bad HOME_TIMEZONE: %v", errEnv, err)
	}
	return l, nil
}

// ConfigFrom builds the agent from the hub's settings (environment over the store, docs/architecture.md §3):
// home zone, conversation, web search and the HA client. There is no model in it: internal/providers
// chooses it and the hub puts it into Config.Model (plan step 4). The hub takes HA tools from the
// MCP registry (internal/mcpclient), like the tools of external servers (weather, rates and the rest).
func ConfigFrom(log *slog.Logger, src settings.Source) (Config, error) {
	loc, err := homeLocation(src)
	if err != nil {
		return Config{}, err
	}
	idle, err := durationFrom(src, "ALICE_CONVERSATION_IDLE", 10*time.Minute)
	if err != nil {
		return Config{}, err
	}
	maxSearches, err := intFrom(src, "ALICE_MAX_SEARCHES", 3)
	if err != nil {
		return Config{}, err
	}

	// Tools and HA share one client: both are LAN-or-fast calls with small
	// payloads; the model gets its own longer one below.
	httpc := &http.Client{Timeout: 20 * time.Second}
	ha, err := hass.ConfigFrom(src)
	if err != nil {
		return Config{}, fmt.Errorf("%w: %w", errEnv, err)
	}
	cfg := Config{
		Home:        &hass.Client{URL: ha.URL, Token: ha.Token, HTTP: httpc},
		Location:    loc,
		Idle:        idle,
		MaxSearches: maxSearches,
		Log:         log,
	}
	if key := settings.String(src, "TAVILY_API_KEY", ""); key != "" {
		search, err := (&Tavily{Key: key, Depth: settings.String(src, "TAVILY_SEARCH_DEPTH", "fast"), HTTP: httpc}).Tool()
		if err != nil {
			return Config{}, fmt.Errorf("web_search tool: %w", err)
		}
		cfg.Tools = append(cfg.Tools, search)
	} else {
		log.Warn("TAVILY_API_KEY is empty: no web search")
	}
	return cfg, nil
}

// durationFrom and intFrom parse optional values and return an error instead
// of exiting: a library must not kill the process.
func durationFrom(src settings.Source, key string, def time.Duration) (time.Duration, error) {
	d, err := settings.Duration(src, key, def)
	if err != nil {
		return 0, fmt.Errorf("%w: bad duration %v", errEnv, err)
	}
	return d, nil
}

func intFrom(src settings.Source, key string, def int) (int, error) {
	n, err := settings.Int(src, key, def)
	if err != nil {
		return 0, fmt.Errorf("%w: bad integer %v", errEnv, err)
	}
	return n, nil
}
