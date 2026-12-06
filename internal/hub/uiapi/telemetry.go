// telemetry.go — a flat snapshot of a station's telemetry for the UI (docs/ui-api.md, Telemetry):
// names match the proto fields, fields old firmware does not send are omitted.
package uiapi

import (
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/telemetry"
)

// Telemetry — the station's latest telemetry report.
type Telemetry struct {
	At                  time.Time `json:"at"`
	WifiRSSIDbm         int32     `json:"wifi_rssi_dbm"`
	WifiRxMbps          float32   `json:"wifi_rx_mbps"`
	WifiTxMbps          float32   `json:"wifi_tx_mbps"`
	WifiTxRetries       uint64    `json:"wifi_tx_retries"`
	WifiTxFailed        uint64    `json:"wifi_tx_failed"`
	SocTempC            float32   `json:"soc_temp_c"`
	CPULoad             float32   `json:"cpu_load"`
	CPUPercent          float32   `json:"cpu_percent"`
	MemAvailableBytes   uint64    `json:"mem_available_bytes"`
	DataFreeBytes       uint64    `json:"data_free_bytes,omitempty"`
	DataTotalBytes      uint64    `json:"data_total_bytes,omitempty"`
	UptimeSeconds       float64   `json:"uptime_seconds"`
	SystemUptimeSeconds *float64  `json:"system_uptime_seconds,omitempty"`
	IlluminanceLux      float32   `json:"illuminance_lux"`
	IlluminancePresent  bool      `json:"illuminance_present"`
	HubReconnects       uint32    `json:"hub_reconnects"`
	AudiodRestarts      uint32    `json:"audiod_restarts"`
	UplinkDropped       uint64    `json:"uplink_dropped"`
	LogsDropped         uint64    `json:"logs_dropped"`
	Processes           []Process `json:"processes,omitempty"`
	Audio               *Audio    `json:"audio,omitempty"`
}

// Process — a station process.
type Process struct {
	Name          string  `json:"name"`
	RSSBytes      uint64  `json:"rss_bytes"`
	CPUPercent    float32 `json:"cpu_percent"`
	UptimeSeconds float64 `json:"uptime_seconds"`
	Threads       uint32  `json:"threads"`
}

// Audio — the station's sound engine.
type Audio struct {
	StartedAt         *time.Time        `json:"started_at,omitempty"`
	ChunksPerSec      float32           `json:"chunks_per_sec"`
	Xruns             uint64            `json:"xruns"`
	LostChunks        uint64            `json:"lost_chunks"`
	BacklogMax        uint32            `json:"backlog_max"`
	TickAvgMs         float32           `json:"tick_avg_ms"`
	TickMaxMs         float32           `json:"tick_max_ms"`
	VqeMs             float32           `json:"vqe_ms"`
	SpotterMs         float32           `json:"spotter_ms"`
	StopwordMs        float32           `json:"stopword_ms"`
	MicRMS            float32           `json:"mic_rms"`
	SpeakerRMS        float32           `json:"speaker_rms"`
	AecRMS            float32           `json:"aec_rms"`
	NoiseFloor        float32           `json:"noise_floor"`
	MicHealth         []float32         `json:"mic_health,omitempty"`
	CarrierAlive      bool              `json:"carrier_alive"`
	Heals             uint32            `json:"heals"`
	SpotterSubmitted  uint64            `json:"spotter_submitted"`
	SpotterDropped    uint64            `json:"spotter_dropped"`
	StopwordSubmitted uint64            `json:"stopword_submitted"`
	StopwordDropped   uint64            `json:"stopword_dropped"`
	EmitDropped       uint64            `json:"emit_dropped"`
	Wakes             map[string]uint64 `json:"wakes"`
	WakeSubhits       map[string]uint64 `json:"wake_subhits"`
	TurnEnds          map[string]uint64 `json:"turn_ends"`
	VoiceCommands     map[string]uint64 `json:"voice_commands"`
	Faults            map[string]uint64 `json:"faults"`
	Interruptions     uint64            `json:"interruptions"`
	StreamsReaped     uint64            `json:"streams_reaped"`
	PlaybackErrors    uint64            `json:"playback_errors"`
	PlaybackUnderruns uint64            `json:"playback_underruns"`
	ActiveStreams     uint32            `json:"active_streams"`
	RnntDecodes       uint64            `json:"rnnt_decodes"`
	RnntFailures      uint64            `json:"rnnt_failures"`
	RnntLastMs        float32           `json:"rnnt_last_ms"`
	DoaLastDeg        float32           `json:"doa_last_deg"`
	// Turn models (AudioStats 37-51): fingerprint and gender/age, noise suppression, ultrasound,
	// counter-activation. Firmware without them sends zeros.
	Voiceprints           uint64            `json:"voiceprints"`
	VoiceprintFailures    uint64            `json:"voiceprint_failures"`
	VoiceprintLastMs      float32           `json:"voiceprint_last_ms"`
	SpeakerTraits         uint64            `json:"speaker_traits"`
	SpeakerTraitsFailures uint64            `json:"speaker_traits_failures"`
	NrTurns               uint64            `json:"nr_turns"`
	NrFailures            uint64            `json:"nr_failures"`
	NrTickMs              float32           `json:"nr_tick_ms"`
	UltrasoundBandDB      []float32         `json:"ultrasound_band_db,omitempty"`
	UltrasoundPeakHz      float32           `json:"ultrasound_peak_hz"`
	UltrasoundToneWindows uint64            `json:"ultrasound_tone_windows"`
	CAScores              uint64            `json:"ca_scores"`
	CAFailures            uint64            `json:"ca_failures"`
	CALastScore           float32           `json:"ca_last_score"`
	WakeRejections        map[string]uint64 `json:"wake_rejections"`
}

// SetReport — the station's latest report, received at `at`, in its overview row: the snapshot,
// models, update state.
func (s *Station) SetReport(at time.Time, tm *stationv1.Telemetry) {
	s.Telemetry = TelemetryOf(at, tm)
	for _, m := range tm.GetModels() {
		s.Models = append(s.Models, Model{Name: m.GetName(), Family: m.GetFamily(),
			State: telemetry.ModelStateName(m.GetState()), Detail: m.GetDetail()})
	}
	s.UpdateState = tm.GetUpdateState()
}

// TelemetryOf — the UI snapshot from a report received at `at`.
func TelemetryOf(at time.Time, tm *stationv1.Telemetry) *Telemetry {
	v := &Telemetry{
		At: at.UTC(), WifiRSSIDbm: tm.GetWifiRssiDbm(), WifiRxMbps: tm.GetWifiRxMbps(), WifiTxMbps: tm.GetWifiTxMbps(),
		WifiTxRetries: tm.GetWifiTxRetries(), WifiTxFailed: tm.GetWifiTxFailed(), SocTempC: tm.GetSocTempC(),
		CPULoad: tm.GetCpuLoad(), CPUPercent: tm.GetCpuPercent(), MemAvailableBytes: tm.GetMemAvailableBytes(),
		DataFreeBytes: tm.GetDataFreeBytes(), DataTotalBytes: tm.GetDataTotalBytes(),
		UptimeSeconds: tm.GetUptime().AsDuration().Seconds(), IlluminanceLux: tm.GetIlluminanceLux(),
		IlluminancePresent: tm.GetIlluminancePresent(), HubReconnects: tm.GetHubReconnects(),
		AudiodRestarts: tm.GetAudiodRestarts(), UplinkDropped: tm.GetUplinkDropped(), LogsDropped: tm.GetLogsDropped(),
	}
	if up := tm.GetSystemUptime(); up != nil {
		v.SystemUptimeSeconds = new(up.AsDuration().Seconds())
	}
	for _, p := range tm.GetProcesses() {
		v.Processes = append(v.Processes, Process{Name: p.GetName(), RSSBytes: p.GetRssBytes(),
			CPUPercent: p.GetCpuPercent(), UptimeSeconds: p.GetUptime().AsDuration().Seconds(), Threads: p.GetThreads()})
	}
	a := tm.GetAudio()
	if a == nil {
		return v
	}
	v.Audio = &Audio{
		ChunksPerSec: a.GetChunksPerSec(), Xruns: a.GetXruns(), LostChunks: a.GetLostChunks(), BacklogMax: a.GetBacklogMax(),
		TickAvgMs: a.GetTickAvgMs(), TickMaxMs: a.GetTickMaxMs(), VqeMs: a.GetVqeMs(), SpotterMs: a.GetSpotterMs(),
		StopwordMs: a.GetStopwordMs(), MicRMS: a.GetMicRms(), SpeakerRMS: a.GetSpeakerRms(), AecRMS: a.GetAecRms(),
		NoiseFloor: a.GetNoiseFloor(), MicHealth: a.GetMicHealth(), CarrierAlive: a.GetCarrierAlive(), Heals: a.GetHeals(),
		SpotterSubmitted: a.GetSpotterSubmitted(), SpotterDropped: a.GetSpotterDropped(),
		StopwordSubmitted: a.GetStopwordSubmitted(), StopwordDropped: a.GetStopwordDropped(), EmitDropped: a.GetEmitDropped(),
		Wakes: orEmpty(a.GetWakes()), WakeSubhits: orEmpty(a.GetWakeSubhits()), TurnEnds: orEmpty(a.GetTurnEnds()),
		VoiceCommands: orEmpty(a.GetVoiceCommands()), Faults: orEmpty(a.GetFaults()),
		Interruptions: a.GetInterruptions(), StreamsReaped: a.GetStreamsReaped(), PlaybackErrors: a.GetPlaybackErrors(),
		PlaybackUnderruns: a.GetPlaybackUnderruns(), ActiveStreams: a.GetActiveStreams(), RnntDecodes: a.GetRnntDecodes(),
		RnntFailures: a.GetRnntFailures(), RnntLastMs: a.GetRnntLastMs(), DoaLastDeg: a.GetDoaLastDeg(),
		Voiceprints: a.GetVoiceprints(), VoiceprintFailures: a.GetVoiceprintFailures(), VoiceprintLastMs: a.GetVoiceprintLastMs(),
		SpeakerTraits: a.GetSpeakerTraits(), SpeakerTraitsFailures: a.GetSpeakerTraitsFailures(),
		NrTurns: a.GetNrTurns(), NrFailures: a.GetNrFailures(), NrTickMs: a.GetNrTickMs(),
		UltrasoundBandDB: a.GetUltrasoundBandDb(), UltrasoundPeakHz: a.GetUltrasoundPeakHz(),
		UltrasoundToneWindows: a.GetUltrasoundToneWindows(), CAScores: a.GetCaScores(), CAFailures: a.GetCaFailures(),
		CALastScore: a.GetCaLastScore(), WakeRejections: orEmpty(a.GetWakeRejections()),
	}
	if s := a.GetStartedAt(); s != nil {
		v.Audio.StartedAt = new(s.AsTime().UTC())
	}
	return v
}

func orEmpty(m map[string]uint64) map[string]uint64 {
	if m == nil {
		return map[string]uint64{}
	}
	return m
}
