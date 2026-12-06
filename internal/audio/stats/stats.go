// Package stats holds the audio path counters for telemetry (AudioStats). The counters
// accumulate from the start of the audiod process, not the cheshired session: the engine
// is rebuilt on every connection, while the hub computes the difference between snapshots
// and sees a reset from started_at. The methods are safe from any thread and on nil,
// since engine tests build it without telemetry.
package stats

import (
	"math"
	"sync"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

// Collector holds the accumulated counters.
type Collector struct {
	mu        sync.Mutex
	startedAt time.Time

	spotterSubmitted, spotterDropped uint64
	stopSubmitted, stopDropped       uint64
	emitDropped                      uint64
	interruptions                    uint64
	rnntDecodes, rnntFailures        uint64
	rnntLastMs                       float32
	doaLast                          float32
	voiceprints                      VoiceprintStats
	traits, traitsFailures           uint64
	caScores, caFailures             uint64
	caLast                           float32
	nrTurns, nrFailures              uint64

	wakes, subhits, turnEnds, commands, faults, rejections map[string]uint64
}

// New returns the counters of a process started at startedAt.
func New(startedAt time.Time) *Collector {
	return &Collector{
		startedAt:  startedAt,
		wakes:      map[string]uint64{},
		subhits:    map[string]uint64{},
		turnEnds:   map[string]uint64{},
		commands:   map[string]uint64{},
		faults:     map[string]uint64{},
		rejections: map[string]uint64{},
	}
}

func (c *Collector) with(f func()) {
	if c == nil {
		return
	}
	c.mu.Lock()
	f()
	c.mu.Unlock()
}

// Wake: a confirmed wake word.
func (c *Collector) Wake(word string) { c.with(func() { c.wakes[word]++ }) }

// WakeSubhit: the spotter's first stage without confirmation: false candidates and
// half-heard «Алиса», otherwise visible only in the debug log.
func (c *Collector) WakeSubhit(word string) { c.with(func() { c.subhits[word]++ }) }

// TurnEnd: how a turn was closed (turn.Detector).
func (c *Collector) TurnEnd(detector string) { c.with(func() { c.turnEnds[detector]++ }) }

// VoiceCommand: a remote word fired.
func (c *Collector) VoiceCommand(command string) { c.with(func() { c.commands[command]++ }) }

// Fault: a component failure (every one, not only those sent to the hub).
func (c *Collector) Fault(component string) { c.with(func() { c.faults[component]++ }) }

// Interruption: the stop word or intonation interrupted a playing answer/music.
func (c *Collector) Interruption() { c.with(func() { c.interruptions++ }) }

// SpotterFed: a chunk into the wake spotter; dropped means its queue was full.
func (c *Collector) SpotterFed(dropped bool) {
	c.with(func() {
		c.spotterSubmitted++
		if dropped {
			c.spotterDropped++
		}
	})
}

// StopwordFed: a chunk into the command model; dropped means the queue was full.
func (c *Collector) StopwordFed(dropped bool) {
	c.with(func() {
		c.stopSubmitted++
		if dropped {
			c.stopDropped++
		}
	})
}

// EmitDropped: a message did not fit into the queue to cheshired; returns the total.
func (c *Collector) EmitDropped() uint64 {
	var n uint64
	c.with(func() { c.emitDropped++; n = c.emitDropped })
	return n
}

// RNNT: one local ASR decode.
func (c *Collector) RNNT(d time.Duration, ok bool) {
	c.with(func() {
		c.rnntDecodes++
		if !ok {
			c.rnntFailures++
		}
		c.rnntLastMs = Ms(d)
	})
}

// VoiceprintStats are the voiceprints since start (AudioStats.voiceprints…, and the line
// of the diagnostic window in the log).
type VoiceprintStats struct {
	Computed, Failed uint64
	LastMs           float32
}

// Voiceprint: one voiceprint of an utterance, computed or not (error, timeout).
func (c *Collector) Voiceprint(d time.Duration, ok bool) {
	c.with(func() {
		if ok {
			c.voiceprints.Computed++
		} else {
			c.voiceprints.Failed++
		}
		c.voiceprints.LastMs = Ms(d)
	})
}

// Voiceprints returns a snapshot of the voiceprint counters.
func (c *Collector) Voiceprints() VoiceprintStats {
	var v VoiceprintStats
	c.with(func() { v = c.voiceprints })
	return v
}

// SpeakerTraits: gender and age of one utterance, computed or the classifier failed.
func (c *Collector) SpeakerTraits(ok bool) {
	c.with(func() {
		if ok {
			c.traits++
		} else {
			c.traitsFailures++
		}
	})
}

// Counteractivation: the counter-activation score of a confirmed word, or a failure.
func (c *Collector) Counteractivation(score float32, ok bool) {
	c.with(func() {
		if !ok {
			c.caFailures++
			return
		}
		c.caScores++
		c.caLast = score
	})
}

// WakeRejected: a confirmed word after which no turn opened (reason:
// self_playback, the word came from our own speaker).
func (c *Collector) WakeRejected(reason string) { c.with(func() { c.rejections[reason]++ }) }

// NoiseReducerTurn: a turn for which the neural noise suppressor was turned on.
func (c *Collector) NoiseReducerTurn() { c.with(func() { c.nrTurns++ }) }

// NoiseReducerFailure: a failure after which the noise suppressor is off.
func (c *Collector) NoiseReducerFailure() { c.with(func() { c.nrFailures++ }) }

// DoA: the direction of the last wake.
func (c *Collector) DoA(deg float32) { c.with(func() { c.doaLast = deg }) }

// Snapshot is the accumulated part of AudioStats; the caller fills in the diagnostic
// window. The maps are copied: the snapshot goes to another thread.
func (c *Collector) Snapshot() *stationv1.AudioStats {
	s := &stationv1.AudioStats{}
	c.with(func() {
		s.StartedAt = timestamppb.New(c.startedAt)
		s.SpotterSubmitted, s.SpotterDropped = c.spotterSubmitted, c.spotterDropped
		s.StopwordSubmitted, s.StopwordDropped = c.stopSubmitted, c.stopDropped
		s.EmitDropped = c.emitDropped
		s.Interruptions = c.interruptions
		s.RnntDecodes, s.RnntFailures, s.RnntLastMs = c.rnntDecodes, c.rnntFailures, c.rnntLastMs
		s.DoaLastDeg = c.doaLast
		s.Voiceprints, s.VoiceprintFailures = c.voiceprints.Computed, c.voiceprints.Failed
		s.VoiceprintLastMs = c.voiceprints.LastMs
		s.SpeakerTraits, s.SpeakerTraitsFailures = c.traits, c.traitsFailures
		s.CaScores, s.CaFailures, s.CaLastScore = c.caScores, c.caFailures, c.caLast
		s.WakeRejections = clone(c.rejections)
		s.NrTurns, s.NrFailures = c.nrTurns, c.nrFailures
		s.Wakes = clone(c.wakes)
		s.WakeSubhits = clone(c.subhits)
		s.TurnEnds = clone(c.turnEnds)
		s.VoiceCommands = clone(c.commands)
		s.Faults = clone(c.faults)
	})
	return s
}

func clone(m map[string]uint64) map[string]uint64 {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]uint64, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Ms is a duration in milliseconds with tenths (as in the log).
func Ms(d time.Duration) float32 {
	return float32(math.Round(d.Seconds()*10000) / 10)
}

// Step is the mean and maximum duration of an audio thread step over the diagnostic window.
type Step struct {
	sum, max time.Duration
	n        int
}

// Add records one measurement.
func (s *Step) Add(d time.Duration) {
	s.sum += d
	s.n++
	s.max = max(s.max, d)
}

// AvgMs is the mean over the window.
func (s *Step) AvgMs() float32 {
	if s.n == 0 {
		return 0
	}
	return Ms(s.sum / time.Duration(s.n))
}

// MaxMs is the maximum over the window.
func (s *Step) MaxMs() float32 { return Ms(s.max) }

// Window is the diagnostic window in audio thread ticks: ~target for any tick
// length (32 ms on the Midi, 16 ms on the Mini). The window used to be 625 ticks: 10 s on the
// Mini and 20 s on the Midi.
func Window(period, target time.Duration) int {
	if period <= 0 {
		return 1
	}
	return max(int((target+period/2)/period), 1)
}
