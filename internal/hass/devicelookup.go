package hass

// devicelookup.go finds an HA device by its integration identifier: the Cheshire hub finds the
// device_id of a station it announced itself through MQTT discovery (identifiers
// [["mqtt", "cheshire_<node>"]]) and passes it to the conversation API, so HA executes «включи свет» without
// a room in the station's room. Registry reads only.

import (
	"context"
	"encoding/json"
	"fmt"
)

// DevicesByIdentifier maps identifiers of devices of one integration (domain,
// for example "mqtt") to HA device_id: the result's key is the identifier, the value the device_id. Unknown ones
// are left out of the result.
func (h *Client) DevicesByIdentifier(ctx context.Context, domain string, ids []string) (map[string]string, error) {
	if !h.Configured() {
		return nil, errNotConfigured
	}
	conn, err := h.wsDial(ctx, registryDeadline)
	if err != nil {
		return nil, err
	}
	defer conn.close()
	res, err := conn.exchange([]map[string]any{{"type": "config/device_registry/list"}})
	if err != nil {
		return nil, err
	}
	if !res[0].Success {
		return nil, fmt.Errorf("ha ws: device registry: %s", res[0].Error.Message)
	}
	return matchIdentifiers(res[0].Result, domain, ids)
}

func matchIdentifiers(raw json.RawMessage, domain string, ids []string) (map[string]string, error) {
	var list []struct {
		ID          string     `json:"id"`
		Identifiers [][]string `json:"identifiers"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("ha ws: device registry: %w", err)
	}
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	out := map[string]string{}
	for _, d := range list {
		for _, ident := range d.Identifiers {
			if len(ident) == 2 && ident[0] == domain && want[ident[1]] {
				out[ident[1]] = d.ID
			}
		}
	}
	return out, nil
}
