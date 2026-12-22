// diag.go: the diagnostics window (~10 s on any platform): one log line and
// an AudioStats snapshot for cheshired. Needed both when bringing up a new platform
// (the S16/S32 format, the channel layout and the spotter map show in the RMS of the microphones and
// the reference, docs/mini-port.md) and in daily life: telemetry goes to the hub.
package main

import (
	"errors"
	"fmt"
	"slices"
	"time"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/dsp"
	"github.com/alice-and-cheshire/cheshire/internal/audio/output"
	"github.com/alice-and-cheshire/cheshire/internal/audio/stats"
	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

// diagWindow holds the audio thread's probes for the current window.
type diagWindow struct {
	start                 time.Time
	tick, vqe, spot, stop stats.Step
	// RMS of the latest VQE outputs (float → int16 equivalent): if the microphones are alive
	// but the VQE outputs are quiet, the problem is in the VQE input scale or the channel map, not in
	// the spotter. aecRMS -1 means there is no AEC channel.
	outRMS [3]float64
	aecRMS int
	// wake_miss.go: unconfirmed «Алиса» stages under music, confirmed words under music
	nearMiss, wakeMedia uint32
}

// diagnose ends the window: snapshot, log, deafness probe, window reset.
func (e *engine) diagnose(b *tickBuffers, now time.Time) {
	e.logMicHealth()
	var cs captureStats
	if p, ok := e.cap.(interface{ stats() captureStats }); ok {
		cs = p.stats()
	}
	w := &e.diag
	st := e.stats.Snapshot()
	if elapsed := now.Sub(w.start).Seconds(); elapsed > 0 {
		st.ChunksPerSec = float32(float64(e.diagEvery) / elapsed)
	}
	st.Xruns, st.LostChunks, st.BacklogMax = cs.xruns, cs.lost, uint32(cs.backlog)
	st.TickAvgMs, st.TickMaxMs = w.tick.AvgMs(), w.tick.MaxMs()
	st.VqeMs, st.SpotterMs, st.StopwordMs = w.vqe.AvgMs(), w.spot.AvgMs(), w.stop.AvgMs()
	st.MicRms, st.SpeakerRms = float32(dsp.RMS16(b.mics)), float32(dsp.RMS16(b.spk))
	st.AecRms = float32(max(w.aecRMS, 0))
	st.NoiseFloor = float32(e.noiseFloor)
	st.MicHealth = slices.Clone(e.lastMicHealth)
	st.CarrierAlive = e.healMon.CarrierAlive()
	st.Heals = uint32(e.healLimiter().Count())
	st.NrTickMs = e.nrWindow(cs.lost, float64(e.period)/float64(time.Millisecond))
	if us, ok := e.us.window(); ok {
		st.UltrasoundBandDb = us.bandDB[:]
		st.UltrasoundPeakHz, st.UltrasoundToneWindows = us.peakHz, us.tones
	}
	if p, ok := e.playing.(interface{ Stats() output.Stats }); ok {
		o := p.Stats()
		st.StreamsReaped, st.PlaybackErrors, st.PlaybackUnderruns = o.Reaped, o.Errors, o.Underruns
		st.ActiveStreams = uint32(o.Active)
	}
	e.emit(&devicev1.FromAudio{Msg: &devicev1.FromAudio_Stats{Stats: st}})
	vp := e.stats.Voiceprints()
	e.log.Info("audio: window",
		"chunks_per_sec", st.ChunksPerSec, "xruns", cs.xruns, "lost", cs.lost, "backlog", cs.backlog,
		"tick_ms", st.TickAvgMs, "tick_max_ms", st.TickMaxMs,
		"vqe_ms", st.VqeMs, "spotter_ms", st.SpotterMs, "stop_ms", st.StopwordMs,
		"mic_rms", int(st.MicRms), "spk_rms", int(st.SpeakerRms),
		"out10", int(w.outRMS[0]), "out13", int(w.outRMS[1]), "outX", int(w.outRMS[2]), "aec0", w.aecRMS,
		"floor", int(e.noiseFloor),
		"sub", st.SpotterSubmitted, "drop", st.SpotterDropped,
		"stop_sub", st.StopwordSubmitted, "stop_drop", st.StopwordDropped, "emit_drop", st.EmitDropped,
		"vp", vp.Computed, "vp_fail", vp.Failed, "vp_ms", vp.LastMs,
		"traits", st.SpeakerTraits, "traits_fail", st.SpeakerTraitsFailures,
		"ca", st.CaScores, "ca_fail", st.CaFailures, "ca_last", st.CaLastScore,
		"self_wake_rejected", st.WakeRejections[rejectSelfPlayback], "near", w.nearMiss, "wake_media", w.wakeMedia,
		"nr_turns", st.NrTurns, "nr_fail", st.NrFailures, "nr_tick_ms", st.NrTickMs,
		"us_db", fmt.Sprint(st.UltrasoundBandDb), "us_peak_hz", int(st.UltrasoundPeakHz), "us_tone", st.UltrasoundToneWindows)
	*w = diagWindow{start: now, outRMS: w.outRMS, aecRMS: w.aecRMS}

	// S32 probe (Mini): RMS per channel in int32 units: sample alignment and
	// live channels; deafness is judged by it too.
	if p, ok := e.cap.(interface {
		WideRMS() ([]float64, []float64)
	}); ok {
		if ac, dc := p.WideRMS(); ac != nil {
			// Once every 6 windows: a long line, and the Mini's log lives on NAND.
			if b.chunks%(6*e.diagEvery) == 0 {
				e.log.Info("capture: s32 channels", "ac_rms", fmt.Sprint(ac), "mean", fmt.Sprint(dc))
			}
			e.healCheck(ac)
		}
	}
}

// Diagnostics is an optional interface on top of the main VQE: old firmware and
// the fake in tests do not have to implement these symbols.
type vqeDiagnostics interface {
	MicHealth() ([]float32, error)
	Doa() (float32, error)
}

func (e *engine) directionDegrees() (float32, bool) {
	diag, ok := e.vqe.(vqeDiagnostics)
	if !ok {
		return 0, false
	}
	degrees, err := diag.Doa()
	if err != nil {
		if !errors.Is(err, yevil.ErrUnavailable) {
			e.log.Warn("VQE DoA", "err", err)
		}
		return 0, false
	}
	return degrees, true
}

func (e *engine) logMicHealth() {
	diag, ok := e.vqe.(vqeDiagnostics)
	if !ok {
		return
	}
	health, err := diag.MicHealth()
	if err != nil {
		if !errors.Is(err, yevil.ErrUnavailable) {
			e.log.Warn("VQE mic health", "err", err)
		}
		return
	}
	// As in the stock YandexVqeC Engine: the event is needed when the state changes,
	// not twice a second on unchanged data (the Mini's log lives on NAND).
	if len(health) > 0 && !slices.Equal(e.lastMicHealth, health) {
		e.lastMicHealth = append(e.lastMicHealth[:0], health...)
		e.log.Info("VQE mic health", "confidence", health)
	}
}
