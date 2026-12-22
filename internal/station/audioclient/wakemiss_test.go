package audioclient

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
)

// A wake miss is logged at WARN (only WARN and above reach the hub) with the levels audiod measured.
func TestWakeMissLoggedAtWarn(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	c := New("", log)
	ca := float32(3.5)
	c.dispatch(&devicev1.FromAudio{Msg: &devicev1.FromAudio_WakeMiss{WakeMiss: &devicev1.WakeMiss{
		Word: "alisa", Kind: "near_miss", Event: "EVENT_REJECTION_2ND_STAGE", SpeakerRms: 812.4,
		VqeOutRms: []float32{90.2, 88, 140}, Volume: 60, Suppressed: 2,
	}}}, Handlers{})
	c.dispatch(&devicev1.FromAudio{Msg: &devicev1.FromAudio_WakeMiss{WakeMiss: &devicev1.WakeMiss{
		Kind: "self_playback", Event: "CONFIRMED", CaScore: &ca, GuardHitMs: 120,
	}}}, Handlers{})
	out := buf.String()
	for _, want := range []string{"level=WARN", "kind=near_miss", "event=EVENT_REJECTION_2ND_STAGE",
		"spk_rms=812", "vqe_out_rms=\"[90 88 140]\"", "volume=60", "suppressed=2",
		"kind=self_playback", "guard_hit_ms=120", "ca_score=3.5"} {
		if !strings.Contains(out, want) {
			t.Fatalf("no %q in %s", want, out)
		}
	}
	if strings.Count(out, "guard_hit_ms") != 1 {
		t.Fatalf("guard_hit_ms belongs to self_playback only: %s", out)
	}
}
