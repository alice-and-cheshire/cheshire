// Package heal self-heals the station's audio path: it recognises real
// deafness of the PDM capture, limits how often healing happens, clears an abandoned dmix
// and catches a write stuck in ALSA. The decisions here are pure (the clock and file
// system are injected); the actions (reopen the PCM, exit the process) are
// done by the caller, so the doctrine can be tested without a station.
package heal

// Context (docs/mini1-led-registers.md, 2026-10-26): the amlogic capture on the
// Mini flips between GOOD and BAD; in BAD the microphones are ~10 times quieter, and the reference channels
// sit in DC saturation without a carrier. BUT: a live turn at 15:15 in the "BAD" phase gave
// real STT: the stock firmware skips channels 4-5 (unknown slots) entirely, VQE gets
// the reference from the last channels, and the spotter on pm0 works. A dead carrier
// ≠ deafness. So only the real symptom is healed: the carrier is dead AND the
// microphones are dead (AC RMS of all mic channels ~zero: the mute slider,
// a dead PDM); then the station hears nothing at all. A carrier with live
// microphones only gives an advisory log on state change: a metric, not a trigger.
const (
	// LoopCarrierMin is the minimum reference AC RMS for "the loop is alive".
	LoopCarrierMin = 1e8
	// MicDeadAC: a mic channel AC RMS below this means a dead microphone. Silence in a live
	// room without stream restarts is 0.7–3.5×10⁶ (2026-11-06, docs/mini-port.md);
	// the former 5×10⁵ was too close to it.
	MicDeadAC = 1e5
	// BadDiags is how many deaf probes in a row (~10 s each) before healing.
	BadDiags = 2
)

// Monitor holds the deafness probe state between diagnostic windows. The zero
// value with MicsN/SpkN set is ready to use.
type Monitor struct {
	MicsN, SpkN int

	bad          int
	carrierAlive bool
}

// Verdict is what one probe showed.
type Verdict struct {
	// Valid: the channel layout is ours; otherwise the rest is empty and healing is not allowed.
	Valid bool
	// Carrier is the maximum AC RMS of the reference channels; CarrierAlive means it is above the threshold.
	Carrier      float64
	CarrierAlive bool
	// CarrierChanged: the carrier state changed since the last probe: one
	// advisory log per change, not every 10 s.
	CarrierChanged bool
	// MicsDead: all microphones are below MicDeadAC.
	MicsDead bool
	// Bad is how many deaf probes in a row; Deaf means it is time to heal.
	Bad  int
	Deaf bool
}

// Observe runs one probe over the AC RMS of the capture channels (S32 int32 units).
func (m *Monitor) Observe(ac []float64) Verdict {
	lo, hi := m.MicsN, m.MicsN+m.SpkN
	if hi > len(ac) || lo >= hi {
		return Verdict{} // not our layout (another platform): do not heal
	}
	v := Verdict{Valid: true, MicsDead: true}
	for _, x := range ac[lo:hi] {
		v.Carrier = max(v.Carrier, x)
	}
	for _, x := range ac[:lo] {
		if x >= MicDeadAC {
			v.MicsDead = false
			break
		}
	}
	v.CarrierAlive = v.Carrier >= LoopCarrierMin
	v.CarrierChanged = v.CarrierAlive != m.carrierAlive
	m.carrierAlive = v.CarrierAlive
	if v.MicsDead {
		m.bad++
	} else {
		m.bad = 0
	}
	v.Bad = m.bad
	v.Deaf = m.bad >= BadDiags
	return v
}

// Healed: the healing happened, the next series of deaf probes counts from zero.
func (m *Monitor) Healed() { m.bad = 0 }

// CarrierAlive is the last known carrier state (telemetry).
func (m *Monitor) CarrierAlive() bool { return m.carrierAlive }
