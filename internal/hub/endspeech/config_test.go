package endspeech

import (
	"strings"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/settings"
)

// Detector settings: without keys, the defaults; keys change them; garbage and zero are an error
// with the key's name (zero here is not "off" but a turn closed on the first frame).
func TestConfigFrom(t *testing.T) {
	got, err := ConfigFrom(settings.Map{})
	if err != nil || got != Defaults() {
		t.Fatalf("%+v %v", got, err)
	}
	got, err = ConfigFrom(settings.Map{"CHESHIRE_HUB_VAD_RATIO": "2.5", "CHESHIRE_HUB_END_SILENCE_MS": "2500"})
	if err != nil || got.Ratio != 2.5 || got.EndSilenceMs != 2500 || got.Min != Defaults().Min {
		t.Fatalf("%+v %v", got, err)
	}
	for key, val := range map[string]string{
		"CHESHIRE_HUB_VAD_MIN": "0", "CHESHIRE_HUB_VOICE_SHARE": "x", "CHESHIRE_HUB_SPEECH_RUN_MS": "-20",
		"CHESHIRE_HUB_END_SILENCE_MS": "soon",
	} {
		if _, err := ConfigFrom(settings.Map{key: val}); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%s=%s: %v", key, val, err)
		}
	}
}

// What the detector gives the journal and the overview: the voice level, the noise floor, the turn's voice and the envelope.
func TestDetectorReport(t *testing.T) {
	d := New(Defaults())
	for range 10 {
		d.Frame(900)
	}
	if d.Level() == 0 || d.Voice() != 900 || d.Floor() <= 0 || d.Envelope() != "900 900" {
		t.Fatalf("level %d voice %v floor %v env %q", d.Level(), d.Voice(), d.Floor(), d.Envelope())
	}
}
