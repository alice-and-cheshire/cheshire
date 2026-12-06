// Package turnmeta says where a turn comes from: station, room, person. The hub knows this from
// the turn context (internal/hub), and an MCP server that needs it gets it in the _meta of the
// tool call under the key Key (docs/architecture.md §5.4). The package has no dependencies: the
// hub, the MCP client and the servers in cmd/cheshire-mcp all import it.
package turnmeta

import (
	"encoding/json"
	"fmt"
)

// Key is the key in the _meta of a tools/call request. The prefix is the project's reverse
// domain name, as the MCP specification requires for custom keys.
const Key = "io.github.alice-and-cheshire/turn"

// Turn is the turn context for a tool. Empty fields are not sent.
type Turn struct {
	// DeviceID, Station, Room: the station of the turn (station registry).
	DeviceID string `json:"device_id,omitempty"`
	Station  string `json:"station,omitempty"`
	Room     string `json:"room,omitempty"`
	// PersonID, Person: who is speaking (recognised by voice); empty when not recognised or the
	// server is not allowed to know (MCPServer.SharePerson).
	PersonID string `json:"person_id,omitempty"`
	Person   string `json:"person,omitempty"`
	// Child: the turn is in child mode.
	Child bool `json:"child,omitempty"`
	// TimeZone is the home IANA zone (HOME_TIMEZONE); Language is the reply language (BCP 47).
	TimeZone string `json:"time_zone,omitempty"`
	Language string `json:"language,omitempty"`
}

// Empty reports whether the turn knows nothing about itself (a call outside a turn).
func (t Turn) Empty() bool { return t == Turn{} }

// WithoutPerson is the same turn without the person, for servers not allowed to know it.
func (t Turn) WithoutPerson() Turn {
	t.PersonID, t.Person, t.Child = "", "", false
	return t
}

// Map is the value for _meta[Key].
func (t Turn) Map() map[string]any {
	out := map[string]any{}
	data, _ := json.Marshal(t)
	_ = json.Unmarshal(data, &out)
	return out
}

// From reads the Turn from a request's _meta (server side); false when the key is absent.
func From(meta map[string]any) (Turn, bool, error) {
	raw, ok := meta[Key]
	if !ok {
		return Turn{}, false, nil
	}
	data, err := json.Marshal(raw)
	if err != nil {
		return Turn{}, true, fmt.Errorf("turnmeta: %w", err)
	}
	var t Turn
	if err := json.Unmarshal(data, &t); err != nil {
		return Turn{}, true, fmt.Errorf("turnmeta: %w", err)
	}
	return t, true, nil
}
