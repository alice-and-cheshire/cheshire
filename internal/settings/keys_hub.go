package settings

// keys_hub.go: settings of the hub itself: home, stations, voices, turn behaviour, music, turn
// log. internal/hub parses them (config.go), the agent the home time zone and HA.

// Home Assistant keys: hass.ConfigFrom reads the address and token, the integrations page edits
// them together.
const (
	HassURL   = "HASS_URL"
	HassToken = "HASS_TOKEN"
	// HAAutomations lets the assistant write HA automations and scripts by voice; read on every
	// turn, so it needs no restart.
	HAAutomations = "CHESHIRE_HA_AUTOMATIONS"
)

func init() {
	Register(
		// Home Assistant ("Integrations" page).
		Key{Name: HassURL, Group: GroupHomeAssistant, Type: TypeURL,
			Doc: "Home Assistant base URL; required when HASS_TOKEN is set."},
		Key{Name: HassToken, Group: GroupHomeAssistant, Secret: true,
			Doc: "Home Assistant long-lived access token; empty turns smart-home features off."},
		Key{Name: "MQTT_BROKER", Group: GroupHomeAssistant, Type: TypeURL,
			Doc: "MQTT broker for Home Assistant discovery (tcp://host:1883); empty turns it off."},
		Key{Name: "MQTT_USERNAME", Group: GroupHomeAssistant, Doc: "MQTT user name."},
		Key{Name: "MQTT_PASSWORD", Group: GroupHomeAssistant, Secret: true, Doc: "MQTT password."},
		Key{Name: HAAutomations, Group: GroupHomeAssistant, Type: TypeBool, Default: "false",
			Doc: "The assistant creates and deletes its own HA automations and scripts by voice (ha_automation); needs an admin HA token."},

		// Home.
		Key{Name: "WEATHER_CITY", Group: GroupHome,
			Doc: "Home city: the agent's prompt names it, and weather tools get it for questions that name no city; empty means the agent asks."},
		Key{Name: "HOME_TIMEZONE", Group: GroupHome,
			Doc: "IANA time zone of home (Europe/Berlin); empty means the process time zone."},

		// Stations.
		Key{Name: "CHESHIRE_STATIONS", Group: GroupStations, Type: TypeText, Secret: true,
			Doc: "Station registry id:name:room:token;… (env only deployments); when set it overrides the stored registry."},
		Key{Name: "UPDATE_MANIFEST_URL", Group: GroupStations, Type: TypeURL,
			Doc: "URL of the signed station update manifest; empty turns updates off."},

		// Voices and children.
		Key{Name: "CHESHIRE_VOICE_THRESHOLD", Group: GroupVoice, Type: TypeFloat, Default: "0.8",
			Doc: "Cosine similarity a voice needs to be recognised, (0,1]."},
		Key{Name: "CHESHIRE_VOICE_MARGIN", Group: GroupVoice, Type: TypeFloat, Default: "0.05",
			Doc: "Lead over the second-best profile, [0,1)."},
		Key{Name: "CHESHIRE_CHILD_SCORE", Group: GroupVoice, Type: TypeFloat, Default: "0.8",
			Doc: "Age classifier confidence that puts an unknown voice into child mode, (0,1]."},
		Key{Name: "CHESHIRE_CHILD_BY_VOICE", Group: GroupVoice, Type: TypeBool, Default: "true",
			Doc: "Child mode by the age classifier; false means only by the profile flag."},

		// Turns and modes.
		Key{Name: "CHESHIRE_HUB_VAD_RATIO", Group: GroupBehaviour, Type: TypeFloat, Default: "3",
			Doc: "End of speech: frame energy over the noise floor that counts as speech."},
		Key{Name: "CHESHIRE_HUB_VAD_MIN", Group: GroupBehaviour, Type: TypeFloat, Default: "60",
			Doc: "End of speech: minimal energy of speech."},
		Key{Name: "CHESHIRE_HUB_VOICE_SHARE", Group: GroupBehaviour, Type: TypeFloat, Default: "0.25",
			Doc: "End of speech: share of the wake word's loudness that still counts as speech."},
		Key{Name: "CHESHIRE_HUB_END_SILENCE_MS", Group: GroupBehaviour, Type: TypeInt, Default: "3000",
			Doc: "End of speech: silence that closes a turn, ms."},
		Key{Name: "CHESHIRE_HUB_SPEECH_RUN_MS", Group: GroupBehaviour, Type: TypeInt, Default: "120",
			Doc: "End of speech: continuous speech that counts, ms."},
		Key{Name: "CHESHIRE_DND_VOLUME", Group: GroupBehaviour, Type: TypeInt, Default: "25",
			Doc: "Volume cap in do-not-disturb mode, 0..100."},
		Key{Name: "CHESHIRE_DND_SCHEDULE", Group: GroupBehaviour, Type: TypeText,
			Doc: "Do-not-disturb windows by room, name or device id: bedroom=23:00-07:00;…"},
		Key{Name: "CHESHIRE_SELFTEST_INTERVAL", Group: GroupBehaviour, Type: TypeDuration, Default: "5m",
			Doc: "Period of the TTS → STT self-test; 0 turns it off."},

		// Music ("Integrations" page).
		Key{Name: "SPOTIFY_CLIENT_ID", Group: GroupMusic, Doc: "Spotify app client id."},
		Key{Name: "SPOTIFY_CLIENT_SECRET", Group: GroupMusic, Secret: true, Doc: "Spotify app client secret."},
		Key{Name: "SOLOIST_API_KEY", Group: GroupMusic, Secret: true, Doc: "Soloist API key of the Premium account."},

		// Turn log: in the hub database. ClickHouse is only where to import it from once
		// (cheshire-hub import turns-clickhouse); after the import these keys can be removed.
		Key{Name: "CHESHIRE_TURN_RETENTION", Group: GroupObservability, Type: TypeDuration, Default: "2160h",
			Doc: "How long the turn journal is kept in the database (2160h = 90 days); 0 keeps it forever."},
		Key{Name: "CLICKHOUSE_URL", Group: GroupObservability, Type: TypeURL,
			Doc: "ClickHouse HTTP URL of an old turn table (otel.cheshire_turns), read only by `cheshire-hub import turns-clickhouse`."},
		Key{Name: "CLICKHOUSE_USER", Group: GroupObservability, Doc: "ClickHouse user for the one-time turn import (SELECT on the turn table)."},
		Key{Name: "CLICKHOUSE_PASSWORD", Group: GroupObservability, Secret: true, Doc: "ClickHouse password for the one-time turn import."},
	)
}
