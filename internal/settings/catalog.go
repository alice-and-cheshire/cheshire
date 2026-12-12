package settings

// catalog.go: what settings exist at all. The catalog is read by the storage (what to import from
// the environment on first start, what to encrypt), the UI settings page (group, type,
// description, where the value comes from) and the documentation. Keys are registered in init()
// of the keys_*.go files: each branch has its own file, and nobody edits a shared list at the same time.

import (
	"fmt"
	"slices"
	"strings"
	"sync"
)

// Type says how to read and show the value.
type Type string

const (
	TypeString   Type = "string"
	TypeURL      Type = "url"
	TypeInt      Type = "int"
	TypeFloat    Type = "float"
	TypeBool     Type = "bool"
	TypeDuration Type = "duration"
	// TypeEnum is one of Key.Options.
	TypeEnum Type = "enum"
	// TypeText is multi-line or structured text (station registry, DND schedule, JSON).
	TypeText Type = "text"
)

// Groups of the settings page. A new group is a new constant here.
const (
	GroupBootstrap     = "bootstrap"     // environment only: address, database, encryption key, logs
	GroupSpeech        = "speech"        // STT and TTS
	GroupLLM           = "llm"           // the agent's model, web search
	GroupHome          = "home"          // city, coordinates, time zone
	GroupHomeAssistant = "homeassistant" // Home Assistant and its MQTT broker
	GroupStations      = "stations"      // station registry, updates
	GroupVoice         = "voice"         // voice recognition, child mode
	GroupBehaviour     = "behaviour"     // end of utterance, "do not disturb", self-check
	GroupMusic         = "music"         // Spotify
	GroupIntegrations  = "integrations"  // MCP servers and built-in tools
	GroupGitHub        = "github"        // problem reports as GitHub issues
	GroupAuth          = "auth"          // UI login, OIDC
	GroupObservability = "observability" // turn log, OTLP
)

// UI pages where a key is edited. Providers and integrations are pages of their own with their
// own rules (provider test, an address change wipes the key, reconnecting the HA MCP server);
// the "Settings" page keeps the rest.
const (
	PageSettings     = "settings"
	PageProviders    = "providers"
	PageIntegrations = "integrations"
)

// Key describes one setting.
type Key struct {
	// Name is the environment variable name and the key in the storage.
	Name  string
	Group string
	Type  Type
	// Default is the default value as a string (for the UI and docs); "" means none.
	Default string
	// Options are the allowed values of TypeEnum.
	Options []string
	// Doc is one English sentence for the UI and docs/architecture.md.
	Doc string
	// Secret: the value is not shown and is stored encrypted.
	Secret bool
	// Bootstrap: environment only; needed before the storage opens and never written there.
	Bootstrap bool
	// EnvOnly: environment only as well, but for another reason: the value grants more power
	// than a UI administrator has (a command on the hub's machine), so only whoever edits the
	// deployment edits it. A database row with such a key is not read, and the UI does not save it.
	EnvOnly bool
	// Aliases are old names of the same key; the new name wins (settings.String and others).
	Aliases []string
}

// FromEnvOnly reports whether the key is read only from the environment (Bootstrap or EnvOnly).
func (k Key) FromEnvOnly() bool { return k.Bootstrap || k.EnvOnly }

// Page is the UI page where the key is edited: model, speech and search on "Providers", Home
// Assistant, Spotify and GitHub on "Integrations", the rest on "Settings".
func (k Key) Page() string {
	switch k.Group {
	case GroupLLM, GroupSpeech:
		return PageProviders
	case GroupHomeAssistant, GroupMusic, GroupGitHub:
		return PageIntegrations
	}
	return PageSettings
}

// Importable reports whether the key can move from the environment to the database (cheshire-hub
// settings import-env): not environment-only, not login (the login mode and OIDC stay in the
// deployment on purpose: a mistake in them made from the UI locks the administrator out) and not
// the station registry (it has its own import, into the stations table). The refusal reason is
// for the command's output; "" means it can.
func (k Key) Importable() (reason string) {
	switch {
	case k.Bootstrap:
		return "bootstrap"
	case k.EnvOnly:
		return "env-only"
	case k.Group == GroupAuth:
		return "auth"
	case k.Name == "CHESHIRE_STATIONS":
		return "stations"
	}
	return ""
}

var (
	catalogMu sync.RWMutex
	catalog   = map[string]Key{}
	aliasOf   = map[string]string{}
)

// Register adds keys to the catalog. A repeated name or old name panics: that is a bug in the
// program, not in the configuration, and the very first test catches it.
func Register(keys ...Key) {
	catalogMu.Lock()
	defer catalogMu.Unlock()
	for _, k := range keys {
		if k.Name == "" || strings.TrimSpace(k.Name) != k.Name {
			panic(fmt.Sprintf("settings: bad key name %q", k.Name))
		}
		if _, dup := catalog[k.Name]; dup {
			panic("settings: duplicate key " + k.Name)
		}
		if owner, dup := aliasOf[k.Name]; dup {
			panic("settings: key " + k.Name + " is already an alias of " + owner)
		}
		for _, a := range k.Aliases {
			if _, dup := catalog[a]; dup {
				panic("settings: alias " + a + " of " + k.Name + " is a key")
			}
			if owner, dup := aliasOf[a]; dup {
				panic("settings: alias " + a + " of " + k.Name + " already belongs to " + owner)
			}
			aliasOf[a] = k.Name
		}
		if k.Type == "" {
			k.Type = TypeString
		}
		catalog[k.Name] = k
	}
}

// Get returns the description of a key by name.
func Get(name string) (Key, bool) {
	catalogMu.RLock()
	defer catalogMu.RUnlock()
	k, ok := catalog[name]
	return k, ok
}

// All returns all keys by group, and by name within a group.
func All() []Key {
	catalogMu.RLock()
	out := make([]Key, 0, len(catalog))
	for _, k := range catalog {
		out = append(out, k)
	}
	catalogMu.RUnlock()
	slices.SortFunc(out, func(a, b Key) int {
		if c := strings.Compare(a.Group, b.Group); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}
