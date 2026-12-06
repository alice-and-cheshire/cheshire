// views.go — what the UI JSON API returns (docs/ui-api.md): the overview of the hub and stations,
// telemetry history, station log lines, voice recordings. The hub builds them (ReadModel); here is
// only the shape of the response.
package uiapi

import (
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

// Overview — GET /ui/api/overview.
type Overview struct {
	At       time.Time `json:"at"`
	Hub      HubInfo   `json:"hub"`
	Stations []Station `json:"stations"`
	Spotify  Spotify   `json:"spotify"`
}

// HubInfo — the hub block in the overview.
type HubInfo struct {
	Version           string     `json:"version"`
	StartedAt         time.Time  `json:"started_at"`
	BundleVersion     string     `json:"bundle_version"`
	STTModel          string     `json:"stt_model"`
	TTSURL            string     `json:"tts_url"`
	LLMModel          string     `json:"llm_model"`
	LLMEffort         string     `json:"llm_effort"`
	MQTTConnected     bool       `json:"mqtt_connected"`
	HAConnected       bool       `json:"ha_connected"`
	InventoryAt       *time.Time `json:"inventory_at,omitempty"`
	InventoryEntities int        `json:"inventory_entities"`
	TurnStore         string     `json:"turn_store"`
	// SelfTest — the latest TTS → STT self-test; omitted until there has been one.
	SelfTest *SelfTest `json:"selftest,omitempty"`
	// PhraseCache — the fixed-phrase cache for when there is no synthesis.
	PhraseCache PhraseCache `json:"phrase_cache"`
	// TTSFallbacks — how many times synthesis was replaced since start: cached | generic | earcon.
	TTSFallbacks map[string]int `json:"tts_fallbacks"`
}

// PhraseCache — the fixed-phrase cache.
type PhraseCache struct {
	Cached   int        `json:"cached"`
	Total    int        `json:"total"`
	WarmedAt *time.Time `json:"warmed_at,omitempty"`
}

// SelfTest — the result of one hub self-test (overview.hub.selftest).
type SelfTest struct {
	At          time.Time `json:"at"`
	OK          bool      `json:"ok"`
	TTSOK       bool      `json:"tts_ok"`
	STTOK       bool      `json:"stt_ok"`
	RoundtripOK bool      `json:"roundtrip_ok"`
	TTSMS       float64   `json:"tts_ms"`
	STTMS       float64   `json:"stt_ms"`
	Heard       string    `json:"heard,omitempty"`
	Error       string    `json:"error,omitempty"`
	// Providers (docs/providers.md): who was checked, what is not configured (kind → variable).
	TTSProvider   string            `json:"tts_provider,omitempty"`
	STTProvider   string            `json:"stt_provider,omitempty"`
	LLMProvider   string            `json:"llm_provider,omitempty"`
	NotConfigured map[string]string `json:"not_configured,omitempty"`
	// LLMOK — the model answers a cheap check (key, server); nil means not checked.
	LLMOK *bool   `json:"llm_ok,omitempty"`
	LLMMS float64 `json:"llm_ms,omitempty"`
	// Warning — the check passed with a caveat (the model is not in the server's /models).
	Warning string `json:"warning,omitempty"`
}

// Station — a station row in the overview.
type Station struct {
	DeviceID        string     `json:"device_id"`
	Name            string     `json:"name"`
	Room            string     `json:"room"`
	Platform        string     `json:"platform,omitempty"`
	Online          bool       `json:"online"`
	ConnectedSince  *time.Time `json:"connected_since,omitempty"`
	LastSeen        *time.Time `json:"last_seen,omitempty"`
	BootID          string     `json:"boot_id,omitempty"`
	Firmware        string     `json:"firmware,omitempty"`
	Outdated        bool       `json:"outdated"`
	UpdateOfferedAt *time.Time `json:"update_offered_at,omitempty"`
	UpdateState     string     `json:"update_state,omitempty"`
	State           string     `json:"state,omitempty"`
	Volume          *uint32    `json:"volume,omitempty"`
	Muted           *bool      `json:"muted,omitempty"`
	WakeWords       []string   `json:"wake_words,omitempty"`
	LastTurn        *LastTurn  `json:"last_turn,omitempty"`
	Telemetry       *Telemetry `json:"telemetry,omitempty"`
	Models          []Model    `json:"models,omitempty"`
	Timers          []Timer    `json:"timers"`
	// Ringing — what is ringing right now (new firmware); empty means nothing.
	Ringing []Ringing `json:"ringing"`
	DND     DND       `json:"dnd"`
	// Noise — what noise plays on the station (white | pink | brown); SleepAt — when the sleep timer turns the sound off.
	Noise   string     `json:"noise,omitempty"`
	SleepAt *time.Time `json:"sleep_at,omitempty"`
	// HADeviceID — the station's device_id in the HA registry; omitted until found.
	HADeviceID string `json:"ha_device_id,omitempty"`
}

// DND — a station's do-not-disturb.
type DND struct {
	On        bool   `json:"on"`
	VolumeCap uint32 `json:"volume_cap"`
	Schedule  string `json:"schedule,omitempty"` // the CHESHIRE_DND_SCHEDULE window, "23:00-07:00"
}

// LastTurn — the station's last turn.
type LastTurn struct {
	ID      string    `json:"id"`
	At      time.Time `json:"at"`
	Route   string    `json:"route"`
	TotalMS float64   `json:"total_ms"`
}

// Model — a model on the station and its state.
type Model struct {
	Name   string `json:"name"`
	Family string `json:"family,omitempty"`
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
}

// Timer — a station schedule.
type Timer struct {
	ID       string    `json:"id"`
	Kind     string    `json:"kind"`
	Label    string    `json:"label,omitempty"`
	FiresAt  time.Time `json:"fires_at"`
	Weekdays []uint32  `json:"weekdays,omitempty"` // alarm repeat: 1 is Monday … 7 is Sunday
	Ringing  bool      `json:"ringing,omitempty"`
	// Owner — who set it (recognised by voice); "" if unknown.
	Owner string `json:"owner,omitempty"`
}

// Ringing — what is ringing on the station.
type Ringing struct {
	ID      string    `json:"id"`
	Kind    string    `json:"kind"`
	Label   string    `json:"label,omitempty"`
	Since   time.Time `json:"since"`
	Snoozed bool      `json:"snoozed"` // a repeat ring after a snooze
	// Owner — who set it (recognised by voice); "" if unknown.
	Owner string `json:"owner,omitempty"`
}

// Spotify — the music block in the overview.
type Spotify struct {
	Configured bool       `json:"configured"`
	Linked     bool       `json:"linked"`
	UpdatedAt  *time.Time `json:"updated_at,omitempty"`
	// Accounts — linked accounts (the accounts themselves are at /ui/api/spotify/accounts).
	Accounts int             `json:"accounts"`
	Streams  []SpotifyStream `json:"streams"`
}

// SpotifyStream — a soloist/pulse bundle: a station's (the default account) or an account's personal
// bundle (personal; device_id is the station it plays to, or empty).
type SpotifyStream struct {
	DeviceID      string `json:"device_id"`
	AccountID     string `json:"account_id,omitempty"`
	Device        string `json:"device,omitempty"`
	Personal      bool   `json:"personal,omitempty"`
	Running       bool   `json:"running"`
	Playing       string `json:"playing,omitempty"`
	FramesSent    int64  `json:"frames_sent"`
	FramesDropped int64  `json:"frames_dropped"`
	Restarts      int64  `json:"restarts"`
}

// StateName — the station's state as a UI word; "" if unknown.
func StateName(s stationv1.State) string {
	switch s {
	case stationv1.State_STATE_IDLE:
		return "idle"
	case stationv1.State_STATE_LISTENING:
		return "listening"
	case stationv1.State_STATE_THINKING:
		return "thinking"
	case stationv1.State_STATE_SPEAKING:
		return "speaking"
	case stationv1.State_STATE_MUTED:
		return "muted"
	case stationv1.State_STATE_ERROR:
		return "error"
	}
	return ""
}

// HistoryPoint — a point of a station's telemetry history (GET /ui/api/stations/{id}/history).
type HistoryPoint struct {
	At             time.Time `json:"at"`
	WifiRSSIDbm    int32     `json:"wifi_rssi_dbm"`
	WifiTxMbps     float32   `json:"wifi_tx_mbps"`
	WifiRxMbps     float32   `json:"wifi_rx_mbps"`
	WifiTxRetries  uint64    `json:"wifi_tx_retries"`
	WifiTxFailed   uint64    `json:"wifi_tx_failed"`
	CPUPercent     float32   `json:"cpu_percent"`
	CPULoad        float32   `json:"cpu_load"`
	SocTempC       float32   `json:"soc_temp_c"`
	MemAvailable   uint64    `json:"mem_available_bytes"`
	MicRMS         *float32  `json:"mic_rms,omitempty"`
	NoiseFloor     *float32  `json:"noise_floor,omitempty"`
	AecRMS         *float32  `json:"aec_rms,omitempty"`
	TickMaxMs      *float32  `json:"tick_max_ms,omitempty"`
	Xruns          *uint64   `json:"xruns,omitempty"`
	LostChunks     *uint64   `json:"lost_chunks,omitempty"`
	IlluminanceLux *float32  `json:"illuminance_lux,omitempty"`
}

// NewHistoryPoint — a history point from a telemetry report received at `at`.
func NewHistoryPoint(at time.Time, tm *stationv1.Telemetry) HistoryPoint {
	p := HistoryPoint{
		At: at.UTC(), WifiRSSIDbm: tm.GetWifiRssiDbm(), WifiTxMbps: tm.GetWifiTxMbps(), WifiRxMbps: tm.GetWifiRxMbps(),
		WifiTxRetries: tm.GetWifiTxRetries(), WifiTxFailed: tm.GetWifiTxFailed(), CPUPercent: tm.GetCpuPercent(),
		CPULoad: tm.GetCpuLoad(), SocTempC: tm.GetSocTempC(), MemAvailable: tm.GetMemAvailableBytes(),
	}
	if tm.GetIlluminancePresent() || tm.GetIlluminanceLux() > 0 {
		p.IlluminanceLux = new(tm.GetIlluminanceLux())
	}
	if a := tm.GetAudio(); a != nil {
		p.MicRMS, p.NoiseFloor, p.AecRMS, p.TickMaxMs = new(a.GetMicRms()), new(a.GetNoiseFloor()), new(a.GetAecRms()), new(a.GetTickMaxMs())
		p.Xruns, p.LostChunks = new(a.GetXruns()), new(a.GetLostChunks())
	}
	return p
}

// LogLine — a station log line (GET /ui/api/logs).
type LogLine struct {
	At       time.Time `json:"at"`
	DeviceID string    `json:"device_id"`
	Station  string    `json:"station"`
	Process  string    `json:"process"`
	Level    string    `json:"level"`
	Text     string    `json:"text"`
}

// LogsKeep — how many lines the hub keeps (the ceiling of limit in GET /ui/api/logs).
const LogsKeep = 2000

// Enrollment — a voice recording in progress.
type Enrollment struct {
	DeviceID  string    `json:"device_id"`
	Station   string    `json:"station"`
	Name      string    `json:"name"`
	Samples   int       `json:"samples"`
	Needed    int       `json:"needed"`
	StartedAt time.Time `json:"started_at"`
}
