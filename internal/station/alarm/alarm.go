// Package alarm is the speaker's ring: a timer, an alarm or a reminder rings on
// the station itself until stopped, without the hub and without TTS. On 2026-11-29 the hub's TTS
// was down for several hours and the alarms were silent: the speaker only blinked its display,
// and the only sound was the hub's phrase.
//
// Controller is the state machine of one ring: volume fade-in, a ceiling on
// duration, ducking under speech, stop and "snooze". It generates the sound
// itself (internal/station/ringtone) and hands it in frames to Output: on the speaker that is the IPC
// with audiod (the ALERT channel, plays over everything), in tests a fake. The clock is replaceable:
// the caller moves time through Pump, so the one-minute ceiling and the thirty-second
// fade-in are tested without waiting.
package alarm

import (
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/station/timers"
)

// By is who ended the ring (AlarmStopped.by).
type By string

const (
	ByButton  By = "button"
	ByVoice   By = "voice"
	ByHub     By = "hub"
	ByTimeout By = "timeout"
)

// DefaultSnooze is "snooze" without a duration: 9 minutes, as on the stock firmware and on every alarm clock in the world.
const DefaultSnooze = 9 * time.Minute

// CapFor is how long to ring if nobody stops it. A kitchen timer is heard right away
// or not at all; an alarm has to wake a sleeping person.
func CapFor(kind string) time.Duration {
	if kind == timers.KindAlarm {
		return 10 * time.Minute
	}
	return time.Minute
}

// Ring is what rings.
type Ring struct {
	Rec     timers.Record
	Snoozed bool      // a repeated ring after "snooze"
	Started time.Time // when it started ringing
}

// Outcome is how the ring ended.
type Outcome struct {
	By     By
	Snooze time.Duration // > 0 means snoozed for this long
}

// Snoozed reports whether the ring was snoozed rather than stopped.
func (o Outcome) Snoozed() bool { return o.Snooze > 0 }

// Envelope is the ring's volume over time: from the fraction Start of the speaker's current volume to
// full over Ramp. An alarm that blares at full volume right away scares, and a quiet one
// that does not grow does not wake.
type Envelope struct {
	Start float64
	Ramp  time.Duration
}

// DefaultEnvelope goes from 30% to full over half a minute.
var DefaultEnvelope = Envelope{Start: 0.3, Ramp: 30 * time.Second}

// Gain is the volume multiplier elapsed after the ring started, 0..1.
func (e Envelope) Gain(elapsed time.Duration) float64 {
	if e.Ramp <= 0 || elapsed >= e.Ramp {
		return 1
	}
	if elapsed <= 0 {
		return e.Start
	}
	return e.Start + (1-e.Start)*float64(elapsed)/float64(e.Ramp)
}
