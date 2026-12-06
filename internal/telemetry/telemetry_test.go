package telemetry

import (
	"context"
	"io"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func scrape(t *testing.T, m *Metrics) string {
	t.Helper()
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	body, err := io.ReadAll(rec.Result().Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// value returns the value of series name with the labels substring in /metrics; -1 when absent.
func value(body, name, labels string) float64 {
	re := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(name) + `\{([^}]*)\} (\S+)$`)
	for _, m := range re.FindAllStringSubmatch(body, -1) {
		if strings.Contains(m[1], labels) {
			v, _ := strconv.ParseFloat(m[2], 64)
			return v
		}
	}
	return -1
}

func newMetrics(t *testing.T) *Metrics {
	t.Helper()
	m, err := New("cheshire-test")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Shutdown(context.Background()) })
	return m
}

func TestFeatureMetrics(t *testing.T) {
	m := newMetrics(t)
	ctx := context.Background()
	m.Features().AddTTSFallback(ctx, "Спальня", "earcon")
	m.Features().SetPhraseCache(ctx, 20, 2)
	m.Features().RecordSelfTest(ctx, "tts", true, 300*time.Millisecond)
	m.Features().RecordSelfTest(ctx, "roundtrip", false, time.Second)
	m.Features().SetSelfTestRun(ctx, time.Unix(1700000000, 0))
	m.Features().SetDND(ctx, "Спальня", true)
	m.Features().AddDNDDropped(ctx, "Спальня", "notify")
	m.Features().SetAlarmsRinging(ctx, "Спальня", 1)
	m.Features().AddAlarmStopped(ctx, "Спальня", "alarm", "voice", true)
	m.Features().AddAlarmControl(ctx, "Спальня", "snooze", "voice")
	m.Features().AddNotification(ctx, "Спальня", "spoken")
	m.Features().AddSpeakerMatch(ctx, "Спальня", "known")
	m.Features().SetVoiceProfiles(ctx, 2)
	m.Features().AddEnrollment(ctx, "saved")
	m.Features().AddSleepTimer(ctx, "Спальня", "set")
	m.Features().AddNoise(ctx, "Спальня", "pink")

	body := scrape(t, m)
	for _, c := range []struct {
		name, labels string
		want         float64
	}{
		{"cheshire_hub_tts_fallback_total", `kind="earcon"`, 1},
		{"cheshire_hub_phrase_cache_entries", `state="missing"`, 2},
		{"cheshire_hub_selftest_ok", `stage="tts"`, 1},
		{"cheshire_hub_selftest_ok", `stage="roundtrip"`, 0},
		{"cheshire_hub_selftest_latency_seconds", `stage="tts"`, 0.3},
		{"cheshire_hub_dnd_active", `station="Спальня"`, 1},
		{"cheshire_hub_dnd_dropped_total", `kind="notify"`, 1},
		{"cheshire_hub_alarms_ringing", `station="Спальня"`, 1},
		{"cheshire_hub_alarms_stopped_total", `snoozed="true"`, 1},
		{"cheshire_hub_alarm_controls_total", `action="snooze"`, 1},
		{"cheshire_hub_notifications_total", `outcome="spoken"`, 1},
		{"cheshire_hub_speaker_matches_total", `result="known"`, 1},
		{"cheshire_hub_voice_enrollments_total", `outcome="saved"`, 1},
		{"cheshire_hub_sleep_timer_total", `event="set"`, 1},
		{"cheshire_hub_noise_streams_total", `color="pink"`, 1},
	} {
		if got := value(body, c.name, c.labels); got != c.want {
			t.Errorf("%s{%s} = %v, want %v", c.name, c.labels, got, c.want)
		}
	}
	for _, name := range []string{"cheshire_hub_selftest_last_run_timestamp_seconds", "cheshire_hub_voice_profiles"} {
		if !strings.Contains(body, name+" ") && !strings.Contains(body, name+"{") {
			t.Errorf("no %s", name)
		}
	}
}

func TestMetricsExposeOperationalSignals(t *testing.T) {
	m := newMetrics(t)
	ctx := context.Background()
	m.Stations().SetStationOnline(ctx, "Спальня", true)
	m.Spotify().RecordSpotifySend(ctx, "Спальня", 120*time.Millisecond)
	m.Spotify().AddSpotifyFrames(ctx, "Спальня", "dropped", 2)
	m.Spotify().AddSpotifyRestart(ctx, "Спальня", "stalled")
	m.Turns().RecordTurn(ctx, Turn{Station: "Спальня", Route: "llm", Total: 2 * time.Second, TokensOut: 12, Model: "claude-haiku-5-5"})
	m.Stations().RecordStationTelemetry(ctx, "Спальня", &stationv1.Telemetry{
		WifiRssiDbm: -50, WifiRxMbps: 121.5, WifiTxRetries: 42, SocTempC: 51.5,
		MemAvailableBytes: 123456, Uptime: durationpb.New(time.Hour),
	})
	m.Turns().RecordSTT(ctx, "whisper", "openai", 400*time.Millisecond, false)
	m.Turns().RecordTTS(ctx, "stream", 300*time.Millisecond, false)
	m.Turns().RecordLLM(ctx, "claude-haiku-5-5", time.Second, false)
	m.Turns().RecordTool(ctx, "get_weather", 300*time.Millisecond, true)
	m.Turns().AddTurnCancel(ctx, "Спальня", "barge_in")
	m.Ops().SetBundleVersion(ctx, "20261129-1")
	m.Ops().SetMQTTConnected(ctx, true)
	m.Ops().RecordInventoryRefresh(ctx, true)

	body := scrape(t, m)
	for _, want := range []string{
		"cheshire_station_online", "cheshire_spotify_send_duration_seconds",
		"cheshire_spotify_frames_total", "cheshire_spotify_stream_restarts_total",
		"cheshire_hub_turns_total", "cheshire_hub_llm_tokens_total",
		"cheshire_station_wifi_rssi", "cheshire_station_wifi_bitrate",
		"cheshire_station_wifi_tx_retries", "cheshire_station_memory_available_bytes",
		"cheshire_station_soc_temperature_celsius", "cheshire_station_uptime_seconds",
		"cheshire_hub_stt_duration_seconds", "cheshire_hub_tts_first_pcm_duration_seconds",
		"cheshire_hub_llm_duration_seconds", "cheshire_hub_tool_errors_total",
		"cheshire_hub_turn_cancels_total", "cheshire_ota_bundle_info", "cheshire_mqtt_connected",
		"cheshire_ha_inventory_age_seconds",
		`station="Спальня"`, `direction="rx"`, `reason="barge_in"`, `tool="get_weather"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("%q not in /metrics", want)
		}
	}
}

// A disconnected station leaves the telemetry gauges, while online stays at zero: an old snapshot
// must not pass itself off as fresh.
func TestOfflineStationLeavesTelemetryGauges(t *testing.T) {
	m := newMetrics(t)
	ctx := context.Background()
	m.Stations().SetStationOnline(ctx, "Спальня", true)
	m.Stations().SetStationFirmware(ctx, "Спальня", "20261129-1")
	m.Stations().RecordStationTelemetry(ctx, "Спальня", &stationv1.Telemetry{SocTempC: 40})
	body := scrape(t, m)
	if value(body, "cheshire_station_soc_temperature_celsius", `station="Спальня"`) != 40 ||
		value(body, "cheshire_station_firmware_info", `version="20261129-1"`) != 1 {
		t.Fatalf("online station missing from the gauges:\n%s", body)
	}
	m.Stations().SetStationOnline(ctx, "Спальня", false)
	body = scrape(t, m)
	if value(body, "cheshire_station_soc_temperature_celsius", `station="Спальня"`) != -1 ||
		value(body, "cheshire_station_firmware_info", `station="Спальня"`) != -1 {
		t.Fatal("offline station stayed in the gauges")
	}
	if value(body, "cheshire_station_online", `station="Спальня"`) != 0 {
		t.Fatal("online is not 0")
	}
}

// A dark room is 0 lx, and that is a measurement; with new firmware the Wi-Fi counters arrive even
// without bitrate.
func TestZeroReadingsOfNewFirmwareAreMeasurements(t *testing.T) {
	m := newMetrics(t)
	ctx := context.Background()
	m.Stations().SetStationOnline(ctx, "Спальня", true)
	m.Stations().RecordStationTelemetry(ctx, "Спальня", &stationv1.Telemetry{
		IlluminanceLux: 0, IlluminancePresent: true, WifiTxRetries: 7,
		SystemUptime: durationpb.New(2 * time.Hour), Uptime: durationpb.New(time.Minute),
	})
	body := scrape(t, m)
	if value(body, "cheshire_station_illuminance", `station="Спальня"`) != 0 {
		t.Fatalf("dark room not reflected:\n%s", body)
	}
	if value(body, "cheshire_station_wifi_tx_retries", `station="Спальня"`) != 7 {
		t.Fatal("retries without bitrate not reflected")
	}
	if value(body, "cheshire_station_uptime_seconds", `station="Спальня"`) != 7200 {
		t.Fatal("uptime is not system_uptime")
	}
}

// Station counters: the increment between reports, a reset when audiod restarts (a new
// started_at) or when the value goes down; the first value is only the base.
func TestStationCountersAddDeltasAndSurviveResets(t *testing.T) {
	m := newMetrics(t)
	ctx := context.Background()
	m.Stations().SetStationOnline(ctx, "Спальня", true)
	epoch1 := timestamppb.New(time.Unix(1000, 0))
	epoch2 := timestamppb.New(time.Unix(2000, 0))
	report := func(epoch *timestamppb.Timestamp, xruns, alisa uint64, reconnects uint32, up time.Duration) {
		m.Stations().RecordStationTelemetry(ctx, "Спальня", &stationv1.Telemetry{
			Uptime: durationpb.New(up), HubReconnects: reconnects,
			Audio: &stationv1.AudioStats{StartedAt: epoch, Xruns: xruns, Wakes: map[string]uint64{"alisa": alisa}},
		})
	}
	report(epoch1, 10, 5, 3, time.Hour)    // base
	report(epoch1, 12, 7, 4, time.Hour+30) // +2, +2, +1
	report(epoch2, 1, 1, 4, time.Hour+60)  // audiod restarted: +1, +1
	report(epoch2, 3, 1, 1, time.Minute)   // cheshired restarted: reconnects +1
	body := scrape(t, m)
	if v := value(body, "cheshire_station_audio_xruns_total", `station="Спальня"`); v != 5 {
		t.Fatalf("xruns %v, want 5", v)
	}
	if v := value(body, "cheshire_station_audio_wakes_total", `word="alisa"`); v != 3 {
		t.Fatalf("wakes %v, want 3", v)
	}
	if v := value(body, "cheshire_station_hub_reconnects_total", `station="Спальня"`); v != 2 {
		t.Fatalf("reconnects %v, want 2", v)
	}
}

func TestModelStateAndProcesses(t *testing.T) {
	m := newMetrics(t)
	ctx := context.Background()
	m.Stations().SetStationOnline(ctx, "Спальня", true)
	m.Stations().RecordStationTelemetry(ctx, "Спальня", &stationv1.Telemetry{
		Models:    []*stationv1.ModelStatus{{Name: "alisa", State: stationv1.ModelState_MODEL_STATE_ACTIVE}},
		Processes: []*stationv1.ProcessStats{{Name: "cheshire-audiod", RssBytes: 1 << 20, Threads: 9}},
	})
	body := scrape(t, m)
	if value(body, "cheshire_station_model_state", `model="alisa",`+`state="active"`) != 1 &&
		value(body, "cheshire_station_model_state", `state="active"`) != 1 {
		t.Fatalf("model not active:\n%s", body)
	}
	if value(body, "cheshire_station_model_state", `state="failed"`) != 0 {
		t.Fatal("other state is not 0")
	}
	if value(body, "cheshire_station_process_threads", `process="cheshire-audiod"`) != 9 {
		t.Fatal("processes")
	}
}

func TestNilMetricsAreNoop(t *testing.T) {
	var m *Metrics
	ctx := context.Background()
	m.Stations().SetStationOnline(ctx, "test", true)
	m.Spotify().AddSpotifyFrames(ctx, "test", "sent", 1)
	m.Spotify().RecordSpotifySend(ctx, "test", time.Millisecond)
	m.Spotify().AddSpotifyRestart(ctx, "test", "kick")
	m.Turns().RecordTurn(ctx, Turn{Station: "test"})
	m.Stations().RecordStationTelemetry(ctx, "test", &stationv1.Telemetry{})
	m.Turns().RecordSTT(ctx, "whisper", "openai", time.Second, true)
	m.Ops().AddMQTTDrop(ctx, "queue_full")
	m.Ops().RecordSessionEnd(ctx, "test", "eof", time.Second)
	recordAll(ctx, m)                                            // every group and every method
	if _, err := m.Meter("test").Int64Counter("x"); err != nil { // empty Meter
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	if rec.Code != 404 {
		t.Fatalf("/metrics on nil: %d, want 404", rec.Code)
	}
	if err := m.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}

// Turn models (AudioStats 37-51): counters are increments, snapshots only when the model worked.
func TestStationModelMetrics(t *testing.T) {
	m := newMetrics(t)
	ctx := context.Background()
	m.Stations().SetStationOnline(ctx, "Midi", true)
	epoch := timestamppb.New(time.Unix(1000, 0))
	report := func(n uint64) {
		m.Stations().RecordStationTelemetry(ctx, "Midi", &stationv1.Telemetry{Uptime: durationpb.New(time.Hour), Audio: &stationv1.AudioStats{
			StartedAt: epoch, Voiceprints: 10 + n, VoiceprintLastMs: 67, SpeakerTraits: 10 + n, NrTurns: 4 + n, NrTickMs: 23.5,
			UltrasoundBandDb: []float32{-31, -40, -52}, UltrasoundPeakHz: 21000, UltrasoundToneWindows: 7 + 3*n,
			CaScores: 5 + n, CaLastScore: 10.5, WakeRejections: map[string]uint64{"self_playback": 1 + n},
		}})
	}
	report(0)
	report(2)
	body := scrape(t, m)
	for _, c := range []struct {
		name, labels string
		want         float64
	}{
		{"cheshire_station_audio_voiceprints_total", `station="Midi"`, 2},
		{"cheshire_station_audio_speaker_traits_total", `station="Midi"`, 2},
		{"cheshire_station_audio_nr_turns_total", `station="Midi"`, 2},
		{"cheshire_station_audio_ultrasound_tone_windows_total", `station="Midi"`, 6},
		{"cheshire_station_audio_ca_scores_total", `station="Midi"`, 2},
		{"cheshire_station_audio_wake_rejections_total", `reason="self_playback"`, 2},
		{"cheshire_station_audio_ultrasound_band_db", `band="23-30k"`, -40},
		{"cheshire_station_audio_ultrasound_peak_hertz", `station="Midi"`, 21000},
		{"cheshire_station_audio_ca_last", `station="Midi"`, 10.5},
		{"cheshire_station_audio_nr_tick_milliseconds", `station="Midi"`, 23.5},
	} {
		if v := value(body, c.name, c.labels); v != c.want {
			t.Errorf("%s{%s} = %v, want %v", c.name, c.labels, v, c.want)
		}
	}
	// Firmware without the models: no snapshots.
	m.Stations().RecordStationTelemetry(ctx, "Midi", &stationv1.Telemetry{Audio: &stationv1.AudioStats{StartedAt: epoch}})
	body = scrape(t, m)
	if v := value(body, "cheshire_station_audio_ca_last", `station="Midi"`); v != -1 {
		t.Fatalf("ca_last without a score: %v", v)
	}
}
