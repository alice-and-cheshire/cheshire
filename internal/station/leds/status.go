package leds

import "time"

// Scenes of the speaker's service states, what a person must understand at a
// glance across the room: ringing, microphone off, no connection. They read the same on
// the Midi's 24 segments and the 12 diodes of the Mini's centre (downsampled in bct3236.Ring).

// Colours of the service scenes.
const (
	Amber RGB = 0xFF9A00 // no connection to the hub
	Gold  RGB = 0xFFC040 // ringing
)

// MutedLevel is the ring's brightness with the microphone off: visible in the dark, does not
// shine in your eyes at night and is not confused with the red error blink.
const MutedLevel = 0.14

// NewMutedScene: the microphone is off: a steady dim red. Mute used to be "off"
// and looked the same as idle: people called a speaker with its microphone off, and it stayed silent.
func NewMutedScene() Scene { return steadyScene{Red.Scale(MutedLevel)} }

// ── Ringing: two bright dots run around the circle over a pulsing base. ──

type ringingScene struct{ base RGB }

const (
	ringingSpin  = 1600 * time.Millisecond // one turn of the dots
	ringingPulse = 800 * time.Millisecond  // pulse of the base
)

// NewRingingScene: an alarm or a timer is ringing: the motion around the circle is visible out of the corner
// of the eye, and the base's pulse even on the small centre of the Mini.
func NewRingingScene(base RGB) Scene { return ringingScene{base} }

func (s ringingScene) Frame(t time.Duration) ([]RGB, bool) {
	out := make([]RGB, RingPixels)
	floor := 0.15 + 0.35*breath(t, ringingPulse)
	pos := float64(t) / float64(ringingSpin)
	for i := range out {
		p := float64(i) / RingPixels
		hump := max(waveBump(ringDist(p, pos), 0.22), waveBump(ringDist(p, pos+0.5), 0.22))
		out[i] = s.base.Scale(floor + (1-floor)*hump)
	}
	return out, false
}

// ── Offline: an amber pulse over the whole ring. ──

type offlineScene struct{ base RGB }

const offlinePeriod = 900 * time.Millisecond

// NewOfflineScene: the speaker was called, but there is no hub: an amber "breathing" instead of
// the listening cyan, and instead of a red error after five seconds of silence.
func NewOfflineScene() Scene { return offlineScene{Amber} }

func (s offlineScene) Frame(t time.Duration) ([]RGB, bool) {
	return fill(s.base, 0.08+0.82*breath(t, offlinePeriod)), false
}
