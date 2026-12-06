package main

import (
	"strings"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/settings"
)

// main checks integrations and HA, not hub.ConfigFrom: a bad value is still rejected with the
// key's name, and the errors come after the providers in the same order.
func TestHubChecks(t *testing.T) {
	for _, c := range []struct{ key, value, want string }{
		{"HASS_TOKEN", "secret", "HASS_URL: required when HASS_TOKEN is set"},
		{"CHESHIRE_MCP_UI_STDIO", "maybe", "CHESHIRE_MCP_UI_STDIO"},
		{"CHESHIRE_MCP_SERVERS", "[", "CHESHIRE_MCP_SERVERS"},
	} {
		t.Run(c.key, func(t *testing.T) {
			err := checkHubConfig(settings.Map{c.key: c.value})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("error %v, want %q", err, c.want)
			}
		})
	}
	err := checkHubConfig(settings.Map{"HASS_TOKEN": "t", "CHESHIRE_MCP_CALC": "maybe", "LLM_PROVIDER": "bogus"})
	msg := err.Error()
	i, j, k := strings.Index(msg, "LLM_PROVIDER"), strings.Index(msg, "CHESHIRE_MCP_CALC"), strings.Index(msg, "HASS_URL")
	if i < 0 || j < 0 || k < 0 || i > j || j > k {
		t.Fatalf("error order: %q", msg)
	}
	if err := checkHubConfig(settings.Map{"HASS_URL": "http://ha.example.lan:8123", "HASS_TOKEN": "t"}); err != nil {
		t.Fatalf("HA with an address: %v", err)
	}
}
