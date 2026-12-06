package mcpserver

// settings.go: the built-in servers by settings, i.e. which are on (registry records for the
// hub). The keys are in keys_integrations.go.

import (
	"strings"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/hass"
	"github.com/alice-and-cheshire/cheshire/internal/mcpreg"
	"github.com/alice-and-cheshire/cheshire/internal/settings"
)

// HomeAssistantID is the registry record id of the Home Assistant MCP server.
const HomeAssistantID = "home-assistant"

// EnableKey is the setting that switches a built-in server on, and its default value.
func EnableKey(name string) (key string, def bool) {
	return "CHESHIRE_MCP_" + strings.ToUpper(name), true
}

// Registrations are the registry records the hub computes from the settings (Origin builtin): the
// Home Assistant MCP server if HASS_TOKEN is set, and all built-in servers, the disabled ones
// too, so the UI can show which setting turns them on.
func Registrations(src settings.Source) ([]mcpreg.Server, error) {
	var out []mcpreg.Server
	ha, err := hass.ConfigFrom(src)
	if err != nil {
		return nil, err
	}
	if ha.Token != "" {
		out = append(out, HomeAssistant(ha.URL, ha.Token))
	}
	for _, b := range builtins {
		key, def := EnableKey(b.Name)
		on, err := settings.Bool(src, key, def)
		if err != nil {
			return nil, err
		}
		out = append(out, mcpreg.Server{
			ID: b.Name, Title: b.Title, Transport: mcpreg.TransportBuiltin, Builtin: b.Name,
			Enabled: on, SendTurnContext: true, SharePerson: true,
			TimeoutMS: int(b.Timeout / time.Millisecond), Origin: mcpreg.OriginBuiltin,
		})
	}
	return out, nil
}

// HomeAssistant is the record of the HA MCP server (the mcp_server integration, Assist API):
// HA's devices, scenes and to-do lists (HassListAddItem, HassListCompleteItem,
// HassListRemoveItem, todo__get_items). HA serves it stateless over Streamable HTTP without the
// GET stream (DisableSSE); a call waits up to 30 s.
func HomeAssistant(baseURL, token string) mcpreg.Server {
	return mcpreg.Server{
		ID: HomeAssistantID, Title: "Home Assistant", Transport: mcpreg.TransportHTTP,
		URL: baseURL + "/api/mcp", Headers: map[string]string{"Authorization": "Bearer " + token},
		DisableSSE: true, Enabled: true, TimeoutMS: 30000, Origin: mcpreg.OriginBuiltin,
	}
}
