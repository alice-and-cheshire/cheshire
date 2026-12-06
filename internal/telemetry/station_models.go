package telemetry

// station_models.go: Alice's models around a turn (AudioStats 37-51): the voice print and the
// gender/age from it, the wake word counter-activation and the "speaker woke itself" guard, the
// VQE neural noise suppressor and the passive ultrasound meter. Counters use the same
// between-report increment as the other station counters (counterBase), snapshots are gauges,
// and only when the model on the station did something: firmware without it has zeros in these
// fields, not measurements.

import (
	"strconv"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"

	"go.opentelemetry.io/otel/metric"
)

// modelCounters are the accumulated counters of the turn models: instrument name → description.
var modelCounters = map[string]string{
	"station.audio.voiceprints":             "Turn voiceprints computed by the station (ECAPA)",
	"station.audio.voiceprint.failures":     "Turn voiceprints that failed, timed out or found the worker busy",
	"station.audio.speaker_traits":          "Age/gender estimates computed from the turn voiceprint",
	"station.audio.speaker_traits.failures": "Age/gender estimates that failed",
	"station.audio.nr.turns":                "Turns whose uplink went through the VQE neural noise reducer",
	"station.audio.nr.failures":             "Noise reducer failures that switched it off until restart",
	"station.audio.ultrasound.tone_windows": "100 ms windows with a tone 15+ dB above its neighbours above 18 kHz",
	"station.audio.ca.scores":               "Counteractivation scores read on a confirmed wake",
	"station.audio.ca.failures":             "Counteractivation scores that failed",
	"station.audio.wake_rejections":         "Wakes dropped by the station, by reason (self_playback)",
}

// ultrasoundBands are the bands of AudioStats.ultrasound_band_db in order.
var ultrasoundBands = []string{"18-23k", "23-30k", "30-45k"}

// modelGauges are the turn model snapshots from the last report.
type modelGauges struct {
	voiceprintLast, nrTick, ultrasoundBand, ultrasoundPeak, caLast metric.Float64ObservableGauge
}

func (g *modelGauges) init(b *builder) {
	g.voiceprintLast = b.gauge("station.audio.voiceprint.last", "Time of the last turn voiceprint", "ms")
	g.nrTick = b.gauge("station.audio.nr.tick", "Average audio tick in turns with the noise reducer, over the report window", "ms")
	g.ultrasoundBand = b.gauge("station.audio.ultrasound.band_db", "Ultrasound band level against 2-8 kHz in dB, by band, window average", "")
	g.ultrasoundPeak = b.gauge("station.audio.ultrasound.peak", "Strongest peak above 18 kHz in the window (0 = no tone)", "Hz")
	g.caLast = b.gauge("station.audio.ca.last", "Last counteractivation score of a wake (higher = louder and closer)", "")
}

func (g *modelGauges) observables() []metric.Observable {
	return []metric.Observable{g.voiceprintLast, g.nrTick, g.ultrasoundBand, g.ultrasoundPeak, g.caLast}
}

// observe records the turn model snapshots; set writes a station gauge with attributes.
func (g *modelGauges) observe(set func(metric.Float64ObservableGauge, float64, ...string), a *stationv1.AudioStats) {
	if a.GetVoiceprints() > 0 {
		set(g.voiceprintLast, float64(a.GetVoiceprintLastMs()))
	}
	if a.GetNrTurns() > 0 {
		set(g.nrTick, float64(a.GetNrTickMs()))
	}
	if bands := a.GetUltrasoundBandDb(); len(bands) > 0 {
		for i, db := range bands {
			name := "band" + strconv.Itoa(i)
			if i < len(ultrasoundBands) {
				name = ultrasoundBands[i]
			}
			set(g.ultrasoundBand, float64(db), "band", name)
		}
		set(g.ultrasoundPeak, float64(a.GetUltrasoundPeakHz()))
	}
	if a.GetCaScores() > 0 {
		set(g.caLast, float64(a.GetCaLastScore()))
	}
}

// modelDeltas adds the turn model counter increments; add is the shared base accounting (counterBase.update).
func modelDeltas(a *stationv1.AudioStats, reset bool, add func(name, label, key string, v uint64, reset bool)) {
	for name, v := range map[string]uint64{
		"station.audio.voiceprints":             a.GetVoiceprints(),
		"station.audio.voiceprint.failures":     a.GetVoiceprintFailures(),
		"station.audio.speaker_traits":          a.GetSpeakerTraits(),
		"station.audio.speaker_traits.failures": a.GetSpeakerTraitsFailures(),
		"station.audio.nr.turns":                a.GetNrTurns(),
		"station.audio.nr.failures":             a.GetNrFailures(),
		"station.audio.ultrasound.tone_windows": a.GetUltrasoundToneWindows(),
		"station.audio.ca.scores":               a.GetCaScores(),
		"station.audio.ca.failures":             a.GetCaFailures(),
	} {
		add(name, "", "", v, reset)
	}
	n := 0
	for key, v := range a.GetWakeRejections() {
		if n >= maxMapKeys {
			break
		}
		n++
		add("station.audio.wake_rejections", "reason", labelValue(key), v, reset)
	}
}
