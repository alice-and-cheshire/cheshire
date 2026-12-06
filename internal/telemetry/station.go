package telemetry

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"

	"go.opentelemetry.io/otel/metric"
)

// Stations is the telemetry of the speakers. Snapshots (levels, temperature, memory) are gauges
// from the station's last report while it is online; counters the station accumulates (xruns,
// wakes per word, reconnects) are hub Prometheus counters that grow by the difference between
// reports: rate() works on them, and a restart of audiod or cheshired gives no negative jump.
type Stations struct {
	online metric.Int64Gauge

	rssi, bitrate, retries, failed, temp, mem, uptime, lux    metric.Float64ObservableGauge
	cpuLoad, cpu, dataFree, dataTotal, muted, volume          metric.Float64ObservableGauge
	procRSS, procCPU, procUptime, procThreads                 metric.Float64ObservableGauge
	chunkRate, backlog, tick, stage, level, micHealth         metric.Float64ObservableGauge
	carrier, activeStreams, rnntLast, doa, modelState, fwInfo metric.Float64ObservableGauge
	models                                                    modelGauges // station_models.go

	counters map[string]metric.Int64Counter
	// turns: the counter of wakes without speech lives with the turn (Turns.AddFalseWakes), and
	// the station sends it in the report.
	turns *Turns

	// mu guards the snapshots for observable gauges: the callback reads them on every scrape. A
	// station no longer in the map leaves /metrics (a synchronous gauge would keep the last value
	// forever, and a disconnected speaker would "stay warm" in Grafana for weeks).
	mu       sync.Mutex
	stations map[string]*stationState
}

// stationCounters are the station's accumulated counters: instrument name → description. The
// keys of the AudioStats maps (word, detector, component, command) become attributes.
var stationCounters = map[string]string{
	"station.hub_reconnects":           "Station reconnects to the hub (cheshired counter)",
	"station.audiod_restarts":          "Times cheshired lost cheshire-audiod",
	"station.uplink.dropped":           "Uplink frames and events dropped by the station queue",
	"station.logs.dropped":             "Station log lines that did not fit a batch",
	"station.audio.xruns":              "Capture overruns in cheshire-audiod",
	"station.audio.lost_chunks":        "Capture chunks lost in cheshire-audiod",
	"station.audio.heals":              "Capture self-heals (reopen or exit)",
	"station.audio.spotter.submitted":  "Chunks submitted to the wake spotter",
	"station.audio.spotter.dropped":    "Chunks the wake spotter could not take",
	"station.audio.stopword.submitted": "Chunks submitted to the stop-word spotter",
	"station.audio.stopword.dropped":   "Chunks the stop-word spotter could not take",
	"station.audio.emit.dropped":       "Events and frames that did not fit the queue to cheshired",
	"station.audio.interruptions":      "TTS or media interrupted by a stop word or intonation",
	"station.audio.streams_reaped":     "Downlink streams reaped for lack of data",
	"station.audio.playback.errors":    "ALSA open/write errors",
	"station.audio.playback.underruns": "Playback underruns",
	"station.audio.rnnt.decodes":       "Local RNNT decodes",
	"station.audio.rnnt.failures":      "Failed local RNNT decodes",
	"station.audio.wakes":              "Confirmed wakes by word",
	"station.audio.wake_subhits":       "First-stage wake hits without confirmation, by word",
	"station.audio.turn_ends":          "How the station closed turns, by detector",
	"station.audio.voice_commands":     "Local remote-control words, by command",
	"station.audio.faults":             "Audio pipeline faults by component",
}

func (s *Stations) init(b *builder, turns *Turns) {
	s.turns = turns
	s.stations = map[string]*stationState{}
	s.online = b.intGauge("station.online", "Whether the station has a live gRPC session", "")
	s.rssi = b.gauge("station.wifi.rssi", "Wi-Fi signal", "dBm")
	s.bitrate = b.gauge("station.wifi.bitrate", "Wi-Fi link bitrate", "Mbit/s")
	s.retries = b.gauge("station.wifi.tx_retries", "Cumulative Wi-Fi TX retries reported by the station driver", "")
	s.failed = b.gauge("station.wifi.tx_failed", "Cumulative failed Wi-Fi TX transmissions reported by the station driver", "")
	s.temp = b.gauge("station.soc.temperature", "SoC temperature", "Cel")
	s.mem = b.gauge("station.memory.available", "Available memory", "By")
	s.uptime = b.gauge("station.uptime", "Time since the station booted (old firmware: cheshired uptime)", "s")
	s.lux = b.gauge("station.illuminance", "Ambient light", "lx")
	s.cpuLoad = b.gauge("station.cpu.load", "1-minute load average", "")
	s.cpu = b.gauge("station.cpu", "CPU utilisation over the report interval, all cores", "%")
	s.dataFree = b.gauge("station.data.free", "Free space on /data", "By")
	s.dataTotal = b.gauge("station.data.total", "Size of /data", "By")
	s.muted = b.gauge("station.muted", "Microphone muted (1)", "")
	s.volume = b.gauge("station.volume", "Volume level 0..100", "")
	s.procRSS = b.gauge("station.process.rss", "Resident memory of a firmware process", "By")
	s.procCPU = b.gauge("station.process.cpu", "CPU of a firmware process over the report interval", "%")
	s.procUptime = b.gauge("station.process.uptime", "Uptime of a firmware process", "s")
	s.procThreads = b.gauge("station.process.threads", "Threads of a firmware process", "")
	s.chunkRate = b.gauge("station.audio.chunk_rate", "Capture chunks per second", "")
	s.backlog = b.gauge("station.audio.backlog_max", "Largest capture backlog in the diagnostic window", "")
	s.tick = b.gauge("station.audio.tick", "Audio loop tick time (stat avg|max)", "ms")
	s.stage = b.gauge("station.audio.stage", "Per-chunk processing time by stage (vqe|spotter|stopword)", "ms")
	s.level = b.gauge("station.audio.level", "Signal RMS in int16 units (signal mic|speaker|aec|noise_floor)", "")
	s.micHealth = b.gauge("station.audio.mic_health", "VQE microphone health confidence 0..1, by microphone index", "")
	s.carrier = b.gauge("station.audio.carrier_alive", "PDM carrier alive on reference channels (Mini)", "")
	s.activeStreams = b.gauge("station.audio.active_streams", "Playback streams open on the station", "")
	s.rnntLast = b.gauge("station.audio.rnnt.last", "Last local RNNT decode time", "ms")
	s.doa = b.gauge("station.audio.doa", "Last direction of arrival", "deg")
	s.modelState = b.gauge("station.model.state", "Model state in cheshire-audiod: 1 for the current state", "")
	s.fwInfo = b.gauge("station.firmware.info", "Firmware version of a connected station (value 1)", "")
	s.models.init(b)
	s.counters = map[string]metric.Int64Counter{}
	for _, set := range []map[string]string{stationCounters, modelCounters} {
		for name, desc := range set {
			s.counters[name] = b.counter(name, desc)
		}
	}
}

func (s *Stations) observables() []metric.Observable {
	return append(s.models.observables(),
		s.rssi, s.bitrate, s.retries, s.failed, s.temp, s.mem, s.uptime, s.lux,
		s.cpuLoad, s.cpu, s.dataFree, s.dataTotal, s.muted, s.volume,
		s.procRSS, s.procCPU, s.procUptime, s.procThreads,
		s.chunkRate, s.backlog, s.tick, s.stage, s.level, s.micHealth,
		s.carrier, s.activeStreams, s.rnntLast, s.doa, s.modelState, s.fwInfo,
	)
}

// stationState is the station's last snapshot (for gauges) and the base of its accumulated counters.
type stationState struct {
	tm       *stationv1.Telemetry
	firmware string
	live     bool // online: gauges are reported only then
	counters counterBase
}

// SetStationOnline records whether a registry station has a live session. An offline station
// leaves all telemetry gauges: its last snapshot is stale.
func (s *Stations) SetStationOnline(ctx context.Context, station string, online bool) {
	s.online.Record(ctx, int64(boolValue(online)), attrs("station", station))
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.stationLocked(station)
	st.live = online
	if !online {
		st.tm = nil
	}
}

// SetStationFirmware records the firmware of a connected station (Hello).
func (s *Stations) SetStationFirmware(_ context.Context, station, version string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stationLocked(station).firmware = version
}

func (s *Stations) stationLocked(station string) *stationState {
	st := s.stations[station]
	if st == nil {
		st = &stationState{counters: counterBase{}}
		s.stations[station] = st
	}
	return st
}

// RecordStationTelemetry takes a station report: a snapshot for gauges and the increments of its counters.
func (s *Stations) RecordStationTelemetry(ctx context.Context, station string, tm *stationv1.Telemetry) {
	if tm == nil {
		return
	}
	s.mu.Lock()
	st := s.stationLocked(station)
	st.tm = tm
	deltas := st.counters.update(tm)
	s.mu.Unlock()
	for _, d := range deltas {
		if c := s.counters[d.name]; c != nil && d.n > 0 {
			kv := []string{"station", station}
			if d.key != "" {
				kv = append(kv, d.label, d.key)
			}
			c.Add(ctx, int64(d.n), attrs(kv...))
		}
	}
	s.turns.AddFalseWakes(ctx, station, int64(tm.GetFalseWakes()))
}

// newFirmware: the station sends the fields that came with system_uptime, so its zeros in the
// Wi-Fi and illuminance counters are real measurements, not "no field yet".
func newFirmware(tm *stationv1.Telemetry) bool { return tm.GetSystemUptime() != nil }

func (s *Stations) observe(_ context.Context, obs metric.Observer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for name, st := range s.stations {
		if !st.live {
			continue
		}
		if st.firmware != "" {
			obs.ObserveFloat64(s.fwInfo, 1, attrs("station", name, "version", st.firmware))
		}
		if st.tm != nil {
			s.observeTelemetry(obs, name, st.tm)
		}
	}
	return nil
}

func (s *Stations) observeTelemetry(obs metric.Observer, name string, tm *stationv1.Telemetry) {
	g := func(inst metric.Float64ObservableGauge, v float64, kv ...string) {
		obs.ObserveFloat64(inst, v, attrs(append([]string{"station", name}, kv...)...))
	}
	fresh := newFirmware(tm)
	if tm.GetWifiRssiDbm() != 0 {
		g(s.rssi, float64(tm.GetWifiRssiDbm()))
	}
	if tm.GetWifiRxMbps() > 0 {
		g(s.bitrate, float64(tm.GetWifiRxMbps()), "direction", "rx")
	}
	if tm.GetWifiTxMbps() > 0 {
		g(s.bitrate, float64(tm.GetWifiTxMbps()), "direction", "tx")
	}
	// Old firmware does not send the counters: only bitrate tells zero from "no fields" there.
	// New firmware always sends them, and idling without traffic (bitrate 0) is a report too.
	if fresh || tm.GetWifiRxMbps() > 0 || tm.GetWifiTxMbps() > 0 {
		g(s.retries, float64(tm.GetWifiTxRetries()))
		g(s.failed, float64(tm.GetWifiTxFailed()))
	}
	if tm.GetSocTempC() > 0 {
		g(s.temp, float64(tm.GetSocTempC()))
	}
	if tm.GetMemAvailableBytes() > 0 {
		g(s.mem, float64(tm.GetMemAvailableBytes()))
	}
	// uptime (6) is the lifetime of cheshired; a speaker reboot shows in system_uptime.
	if up := tm.GetSystemUptime(); up != nil {
		g(s.uptime, up.AsDuration().Seconds())
	} else if up := tm.GetUptime(); up != nil {
		g(s.uptime, up.AsDuration().Seconds())
	}
	// A dark room is 0 lx, and that is a measurement: the "> 0" filter froze the gauge at the
	// last bright value. Whether there is a sensor is told by illuminance_present (Mini has none).
	if tm.GetIlluminancePresent() || !fresh && tm.GetIlluminanceLux() > 0 {
		g(s.lux, float64(tm.GetIlluminanceLux()))
	}
	if fresh {
		g(s.cpuLoad, float64(tm.GetCpuLoad()))
		g(s.cpu, float64(tm.GetCpuPercent()))
		g(s.muted, boolValue(tm.GetMuted()))
		g(s.volume, float64(tm.GetVolume()))
		if tm.GetDataTotalBytes() > 0 {
			g(s.dataFree, float64(tm.GetDataFreeBytes()))
			g(s.dataTotal, float64(tm.GetDataTotalBytes()))
		}
	}
	for _, p := range tm.GetProcesses() {
		proc := labelValue(p.GetName())
		g(s.procRSS, float64(p.GetRssBytes()), "process", proc)
		g(s.procCPU, float64(p.GetCpuPercent()), "process", proc)
		g(s.procUptime, p.GetUptime().AsDuration().Seconds(), "process", proc)
		g(s.procThreads, float64(p.GetThreads()), "process", proc)
	}
	for _, md := range tm.GetModels() {
		for _, state := range []stationv1.ModelState{
			stationv1.ModelState_MODEL_STATE_ACTIVE, stationv1.ModelState_MODEL_STATE_DISABLED,
			stationv1.ModelState_MODEL_STATE_ABSENT, stationv1.ModelState_MODEL_STATE_FAILED,
		} {
			g(s.modelState, boolValue(md.GetState() == state), "model", labelValue(md.GetName()), "state", ModelStateName(state))
		}
	}
	a := tm.GetAudio()
	if a == nil {
		return
	}
	g(s.chunkRate, float64(a.GetChunksPerSec()))
	g(s.backlog, float64(a.GetBacklogMax()))
	g(s.tick, float64(a.GetTickAvgMs()), "stat", "avg")
	g(s.tick, float64(a.GetTickMaxMs()), "stat", "max")
	g(s.stage, float64(a.GetVqeMs()), "stage", "vqe")
	g(s.stage, float64(a.GetSpotterMs()), "stage", "spotter")
	g(s.stage, float64(a.GetStopwordMs()), "stage", "stopword")
	g(s.level, float64(a.GetMicRms()), "signal", "mic")
	g(s.level, float64(a.GetSpeakerRms()), "signal", "speaker")
	g(s.level, float64(a.GetAecRms()), "signal", "aec")
	g(s.level, float64(a.GetNoiseFloor()), "signal", "noise_floor")
	for i, v := range a.GetMicHealth() {
		g(s.micHealth, float64(v), "mic", strconv.Itoa(i))
	}
	g(s.carrier, boolValue(a.GetCarrierAlive()))
	g(s.activeStreams, float64(a.GetActiveStreams()))
	g(s.rnntLast, float64(a.GetRnntLastMs()))
	g(s.doa, float64(a.GetDoaLastDeg()))
	s.models.observe(g, a)
}

// ModelStateName returns the model state as a short string (metrics, UI).
func ModelStateName(s stationv1.ModelState) string {
	switch s {
	case stationv1.ModelState_MODEL_STATE_ACTIVE:
		return "active"
	case stationv1.ModelState_MODEL_STATE_DISABLED:
		return "disabled"
	case stationv1.ModelState_MODEL_STATE_ABSENT:
		return "absent"
	case stationv1.ModelState_MODEL_STATE_FAILED:
		return "failed"
	}
	return "unknown"
}

// labelValue turns a firmware name into an attribute value: only [a-z0-9_:.-], at most 32 long.
// The firmware sends fixed names; a strange one must not multiply series.
func labelValue(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == ':', r == '.', r == '-':
			b.WriteRune(r)
		}
		if b.Len() >= 32 {
			break
		}
	}
	if b.Len() == 0 {
		return "unknown"
	}
	return b.String()
}

// maxMapKeys caps the keys of one station counter map: protection against a series explosion.
const maxMapKeys = 32

// counterBase holds the previous values of a station's accumulated counters and their epochs. A
// reset shows in the epoch (AudioStats.started_at: audiod restarted; cheshired's uptime went down)
// or in a value lower than before: then the increment is the value itself (counting from zero
// after the reset). The first value is only the base: a restarted hub must not claim everything
// the station accumulated before it.
type counterBase map[string]uint64

type counterDelta struct {
	name, label, key string
	n                uint64
}

const (
	epochAudio    = "\x00audio_started"
	epochCheshire = "\x00cheshired_uptime"
)

func (b counterBase) update(tm *stationv1.Telemetry) []counterDelta {
	var out []counterDelta
	cheshiredUp := uint64(tm.GetUptime().AsDuration() / time.Second)
	prevUp, knownUp := b[epochCheshire]
	cheshiredReset := knownUp && cheshiredUp < prevUp
	b[epochCheshire] = cheshiredUp
	add := func(name, label, key string, v uint64, reset bool) {
		k := name + "\x00" + key
		prev, known := b[k]
		b[k] = v
		switch {
		case !known:
			return
		case reset || v < prev:
			out = append(out, counterDelta{name, label, key, v})
		default:
			out = append(out, counterDelta{name, label, key, v - prev})
		}
	}
	add("station.hub_reconnects", "", "", uint64(tm.GetHubReconnects()), cheshiredReset)
	add("station.audiod_restarts", "", "", uint64(tm.GetAudiodRestarts()), cheshiredReset)
	add("station.uplink.dropped", "", "", tm.GetUplinkDropped(), cheshiredReset)
	add("station.logs.dropped", "", "", tm.GetLogsDropped(), cheshiredReset)

	a := tm.GetAudio()
	if a == nil {
		return out
	}
	epoch := uint64(a.GetStartedAt().AsTime().UnixNano())
	prevEpoch, knownEpoch := b[epochAudio]
	reset := knownEpoch && prevEpoch != epoch
	b[epochAudio] = epoch
	for name, v := range map[string]uint64{
		"station.audio.xruns":              a.GetXruns(),
		"station.audio.lost_chunks":        a.GetLostChunks(),
		"station.audio.heals":              uint64(a.GetHeals()),
		"station.audio.spotter.submitted":  a.GetSpotterSubmitted(),
		"station.audio.spotter.dropped":    a.GetSpotterDropped(),
		"station.audio.stopword.submitted": a.GetStopwordSubmitted(),
		"station.audio.stopword.dropped":   a.GetStopwordDropped(),
		"station.audio.emit.dropped":       a.GetEmitDropped(),
		"station.audio.interruptions":      a.GetInterruptions(),
		"station.audio.streams_reaped":     a.GetStreamsReaped(),
		"station.audio.playback.errors":    a.GetPlaybackErrors(),
		"station.audio.playback.underruns": a.GetPlaybackUnderruns(),
		"station.audio.rnnt.decodes":       a.GetRnntDecodes(),
		"station.audio.rnnt.failures":      a.GetRnntFailures(),
	} {
		add(name, "", "", v, reset)
	}
	for _, mp := range []struct {
		name, label string
		m           map[string]uint64
	}{
		{"station.audio.wakes", "word", a.GetWakes()},
		{"station.audio.wake_subhits", "word", a.GetWakeSubhits()},
		{"station.audio.turn_ends", "detector", a.GetTurnEnds()},
		{"station.audio.voice_commands", "command", a.GetVoiceCommands()},
		{"station.audio.faults", "component", a.GetFaults()},
	} {
		n := 0
		for key, v := range mp.m {
			if n >= maxMapKeys {
				break
			}
			n++
			add(mp.name, mp.label, labelValue(key), v, reset)
		}
	}
	modelDeltas(a, reset, add)
	return out
}
