package audioclient

import (
	"log/slog"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
)

// logWakeMiss logs a wake attempt under the speaker's own playback that opened no turn. WARN on
// purpose: audiod's own log stays on the speaker, and only WARN and above reach the hub (logforward),
// where a person's "it does not hear me under music" can be matched with the attempts (issue #10).
// audiod already limits these to one every few seconds.
func logWakeMiss(log *slog.Logger, w *devicev1.WakeMiss) {
	attrs := []any{"word", w.GetWord(), "kind", w.GetKind(), "event", w.GetEvent(),
		"spk_rms", int(w.GetSpeakerRms()), "mic_rms", int(w.GetMicRms()), "aec0", int(w.GetAecRms()),
		"vqe_out_rms", intsOf(w.GetVqeOutRms()), "floor", int(w.GetNoiseFloor()),
		"volume", w.GetVolume(), "alert", w.GetAlert(), "suppressed", w.GetSuppressed()}
	if w.GetKind() == "self_playback" {
		attrs = append(attrs, "guard_hit_ms", w.GetGuardHitMs())
	}
	if w.CaScore != nil {
		attrs = append(attrs, "ca_score", w.GetCaScore())
	}
	log.Warn("audiod: wake attempt under own playback opened no turn", attrs...)
}

func intsOf(f []float32) []int {
	out := make([]int, len(f))
	for i, v := range f {
		out[i] = int(v)
	}
	return out
}
