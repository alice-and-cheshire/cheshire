package hass

// config.go says where the home is and how to get in: one reading of HASS_URL and HASS_TOKEN for everyone who needs HA
// from settings (the hub, the agent, built-in MCP servers).

import (
	"errors"
	"strings"

	"github.com/alice-and-cheshire/cheshire/internal/settings"
)

// ErrNoURL means a token is set but no address.
var ErrNoURL = errors.New(settings.HassURL + " is required when " + settings.HassToken + " is set")

// Config is the Home Assistant address and token. An empty Token means no HA.
type Config struct {
	// URL is the base address without a trailing /.
	URL string
	// Token is a long-lived token without surrounding spaces.
	Token string
}

// ConfigFrom reads HASS_URL and HASS_TOKEN from src. A token without an address gives ErrNoURL (Config is still
// filled with what was read).
func ConfigFrom(src settings.Source) (Config, error) {
	c := Config{
		URL:   strings.TrimRight(settings.String(src, settings.HassURL, ""), "/"),
		Token: settings.String(src, settings.HassToken, ""),
	}
	if c.Token != "" && c.URL == "" {
		return c, ErrNoURL
	}
	return c, nil
}
