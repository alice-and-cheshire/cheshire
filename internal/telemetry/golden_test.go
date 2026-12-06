package telemetry

// golden_test.go: a snapshot of /metrics after calling every recording method. Series names,
// units, descriptions and labels are the contract with the Grafana dashboards
// (services/grafana-dashboards). Restructuring the package must not change a single line; an
// intended edit is `go test ./internal/telemetry -run TestSeriesGolden -update` and a review of
// the diff.

import (
	"context"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/golden"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// volatile are series whose value depends on the test's clock: the snapshot keeps the name and labels.
var volatile = regexp.MustCompile(`(?m)^(cheshire_ha_inventory_age_seconds\{[^}]*\}) \S+$`)

func TestSeriesGolden(t *testing.T) {
	m := newMetrics(t)
	recordAll(context.Background(), m)
	got := volatile.ReplaceAllString(scrape(t, m), "$1 X")

	golden.Check(t, filepath.Join("testdata", "series.golden.txt"), []byte(got))
}

// recordAll calls every recording method at least once, with the labels the hub sends.
func recordAll(ctx context.Context, m *Metrics) {
	const st = "Спальня"
	// Turn.
	m.Turns().RecordTurn(ctx, Turn{Station: st, Route: "llm", STTBackend: "whisper", STT: 400 * time.Millisecond,
		Agent: 1500 * time.Millisecond, FirstSentence: 2 * time.Second, FirstAudio: 2200 * time.Millisecond,
		Total: 4 * time.Second, Model: "claude-haiku-5-5", TokensIn: 1200, TokensCached: 800, TokensOut: 40})
	m.Turns().RecordTurn(ctx, Turn{Station: st, Route: "local", Failed: true, STTBackend: "rnnt", STT: time.Second, Total: time.Second})
	m.Turns().RecordSTT(ctx, "whisper", "openai", 400*time.Millisecond, false)
	m.Turns().RecordSTT(ctx, "rnnt", "station", 0, true)
	m.Turns().RecordTTS(ctx, "stream", 300*time.Millisecond, false)
	m.Turns().RecordTTS(ctx, "openai", 0, true)
	m.Turns().RecordLLM(ctx, "claude-haiku-5-5", time.Second, false)
	m.Turns().RecordLLM(ctx, "", 0, true)
	m.Turns().RecordTool(ctx, "get_weather", 300*time.Millisecond, true)
	m.Turns().RecordTool(ctx, "timer", 20*time.Millisecond, false)
	m.Turns().RecordUtterance(ctx, st, 1700*time.Millisecond)
	m.Turns().AddTurnCancel(ctx, st, "barge_in")
	m.Turns().AddTurnEnd(ctx, st, "neural_vad", "station")
	m.Turns().AddTurnEnd(ctx, st, "", "hub")
	m.Turns().AddFollowup(ctx, st, "opened")
	m.Turns().AddFollowup(ctx, st, "used")
	m.Turns().AddFalseWakes(ctx, st, 2)
	m.Turns().AddLocalIntent(ctx, st)

	// Spotify.
	m.Spotify().AddSpotifyFrames(ctx, st, "sent", 100)
	m.Spotify().AddSpotifyFrames(ctx, st, "dropped", 2)
	m.Spotify().RecordSpotifySend(ctx, st, 3*time.Millisecond)
	m.Spotify().AddSpotifyRestart(ctx, st, "stalled")
	m.Spotify().AddSoloistCrash(ctx, st, "soloist")

	// Housekeeping.
	m.Ops().SetBundleVersion(ctx, "20261129-1")
	m.Ops().AddUpdateOffer(ctx, st)
	m.Ops().AddManifestFailure(ctx)
	m.Ops().AddStationLogLines(ctx, st, "cheshired", "warn", 3)
	m.Ops().AddStationLogLines(ctx, st, "", "error", 1)
	m.Ops().SetMQTTConnected(ctx, true)
	m.Ops().AddMQTTDrop(ctx, "queue_full")
	m.Ops().RecordInventoryRefresh(ctx, true)
	m.Ops().RecordInventoryRefresh(ctx, false)
	m.Ops().RecordSessionEnd(ctx, st, "eof", 2*time.Hour)
	m.Ops().AddAnnouncement(ctx, st, "timer")
	m.Ops().AddTimerFired(ctx, st, "alarm")
	m.Ops().AddTimerFired(ctx, st, "")

	// What the hub does by itself.
	m.Features().AddTTSFallback(ctx, st, "earcon")
	m.Features().SetPhraseCache(ctx, 20, 2)
	m.Features().RecordSelfTest(ctx, "tts", true, 300*time.Millisecond)
	m.Features().RecordSelfTest(ctx, "roundtrip", false, time.Second)
	m.Features().SetSelfTestRun(ctx, time.Unix(1700000000, 0))
	m.Features().SetDND(ctx, st, true)
	m.Features().AddDNDDropped(ctx, st, "notify")
	m.Features().SetAlarmsRinging(ctx, st, 1)
	m.Features().AddAlarmStopped(ctx, st, "alarm", "voice", true)
	m.Features().AddAlarmStopped(ctx, st, "", "", false)
	m.Features().AddAlarmControl(ctx, st, "snooze", "voice")
	m.Features().AddNotification(ctx, st, "spoken")
	m.Features().AddSpeakerMatch(ctx, st, "known")
	m.Features().AddSpeakerTraits(ctx, st, true, false)
	m.Features().AddChildMode(ctx, st, "voice")
	m.Features().AddPersonalMemory(ctx, "saved")
	m.Features().SetVoiceProfiles(ctx, 2)
	m.Features().AddEnrollment(ctx, "saved")
	m.Features().AddSleepTimer(ctx, st, "set")
	m.Features().AddNoise(ctx, st, "pink")

	// Stations: online with firmware, two reports (the second one increments the counters) and
	// one station that went offline.
	m.Stations().SetStationOnline(ctx, st, true)
	m.Stations().SetStationFirmware(ctx, st, "20261129-1")
	m.Stations().RecordStationTelemetry(ctx, st, stationReport(0))
	m.Stations().RecordStationTelemetry(ctx, st, stationReport(1))
	m.Stations().SetStationOnline(ctx, "Кухня", true)
	m.Stations().RecordStationTelemetry(ctx, "Кухня", &stationv1.Telemetry{SocTempC: 40, WifiRxMbps: 50})
	m.Stations().SetStationOnline(ctx, "Кухня", false)
}

// stationReport is a station report with every field; n grows the accumulated counters.
func stationReport(n uint64) *stationv1.Telemetry {
	return &stationv1.Telemetry{
		WifiRssiDbm: -50, SocTempC: 51.5, CpuLoad: 0.7, MemAvailableBytes: 123456, IlluminanceLux: 12,
		Uptime: durationpb.New(time.Hour + time.Duration(n)*time.Minute), FalseWakes: uint32(n),
		WifiRxMbps: 121.5, WifiTxMbps: 72, WifiTxRetries: 42 + n, WifiTxFailed: 3,
		SystemUptime: durationpb.New(2 * time.Hour), CpuPercent: 35, DataFreeBytes: 1 << 20, DataTotalBytes: 1 << 24,
		Processes: []*stationv1.ProcessStats{{Name: "cheshire-audiod", RssBytes: 1 << 22, CpuPercent: 20,
			Uptime: durationpb.New(time.Hour), Threads: 9}},
		Models: []*stationv1.ModelStatus{{Name: "alisa", State: stationv1.ModelState_MODEL_STATE_ACTIVE},
			{Name: "ecapa", State: stationv1.ModelState_MODEL_STATE_FAILED}},
		Muted: true, Volume: 40, HubReconnects: uint32(1 + n), AudiodRestarts: uint32(n), UplinkDropped: 5 + n, LogsDropped: n,
		IlluminancePresent: true,
		Audio: &stationv1.AudioStats{
			StartedAt: timestamppb.New(time.Unix(1000, 0)), ChunksPerSec: 62.5, Xruns: 10 + n, LostChunks: 1 + n,
			BacklogMax: 3, TickAvgMs: 4.5, TickMaxMs: 12, VqeMs: 1.5, SpotterMs: 2, StopwordMs: 0.5,
			MicRms: 300, SpeakerRms: 120, AecRms: 80, NoiseFloor: 40, MicHealth: []float32{0.9, 0.8},
			CarrierAlive: true, Heals: uint32(n), SpotterSubmitted: 1000 + n, SpotterDropped: n,
			StopwordSubmitted: 900 + n, StopwordDropped: n, EmitDropped: n,
			Wakes: map[string]uint64{"alisa": 5 + n}, WakeSubhits: map[string]uint64{"alisa": 9 + 2*n},
			TurnEnds: map[string]uint64{"neural_vad": 4 + n}, VoiceCommands: map[string]uint64{"Стоп!": 1 + n},
			Faults: map[string]uint64{"vqe": n}, Interruptions: 2 + n, StreamsReaped: n, PlaybackErrors: n,
			PlaybackUnderruns: 7 + n, ActiveStreams: 1, RnntDecodes: 30 + n, RnntFailures: n, RnntLastMs: 210,
			DoaLastDeg: 90, Voiceprints: 10 + n, VoiceprintFailures: n, VoiceprintLastMs: 67,
			SpeakerTraits: 10 + n, SpeakerTraitsFailures: n, NrTurns: 4 + n, NrFailures: n, NrTickMs: 23.5,
			UltrasoundBandDb: []float32{-31, -40, -52}, UltrasoundPeakHz: 21000, UltrasoundToneWindows: 7 + 3*n,
			CaScores: 5 + n, CaFailures: n, CaLastScore: 10.5, WakeRejections: map[string]uint64{"self_playback": 1 + n},
		},
	}
}
