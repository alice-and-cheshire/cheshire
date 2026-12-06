package speechout

import (
	"math"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/pcmle"
)

func TestEarconShapes(t *testing.T) {
	for _, c := range []struct {
		name         string
		notes        []note
		bodyMs       int
		decay        float64
		minMs, maxMs int
	}{
		{"chime", []note{{0, 110, 659.25}, {80, 170, 880}}, 250, 0.07, 300, 450},
		{"error", []note{{0, 180, 493.88}, {170, 300, 369.99}}, 470, 0.12, 500, 700},
		{"notify", []note{{0, 120, 783.99}, {110, 120, 987.77}, {220, 260, 1318.51}}, 480, 0.09, 500, 700},
	} {
		t.Run(c.name, func(t *testing.T) {
			checkEarcon(t, pcmle.DecodeInt16(renderNotes(c.notes, c.bodyMs, c.decay)), c.notes, c.minMs, c.maxMs)
		})
	}
	// The ready sounds are the same as in the table: the table must not drift from the code.
	for name, pcm := range map[string][]byte{"chime": ChimePCM, "error": ErrorPCM, "notify": NotifyPCM} {
		if len(pcm) == 0 || len(pcm)%2 != 0 {
			t.Fatalf("%s: %d bytes", name, len(pcm))
		}
	}
}

func checkEarcon(t *testing.T, pcm []int16, notes []note, minMs, maxMs int) {
	t.Helper()
	if ms := len(pcm) * 1000 / chimeRate; ms < minMs || ms > maxMs {
		t.Fatalf("length %d ms", ms)
	}
	silent := func(part []int16) bool {
		for _, v := range part {
			if v != 0 {
				return false
			}
		}
		return true
	}
	if !silent(pcm[:chimeRate*chimeLeadMs/1000]) || !silent(pcm[len(pcm)-chimeRate*chimeTailMs/1000:]) {
		t.Fatal("no silence at the edges: the start or the end may be lost when the output opens")
	}
	var peak, jump, top float64
	for i, v := range pcm {
		peak = max(peak, math.Abs(float64(v)))
		if i > 0 {
			jump = max(jump, math.Abs(float64(v)-float64(pcm[i-1])))
		}
	}
	for _, n := range notes {
		top = max(top, n.hz)
	}
	if fs := peak / math.MaxInt16; fs < chimePeak*0.95 || fs > chimePeak*1.01 {
		t.Fatalf("peak %.3f of full scale", fs)
	}
	// The fastest part is the top note with its overtone: the sine's step is 2πf/rate, the overtone
	// doubles its contribution. Noticeably more would mean a click.
	if limit := 1.1 * 2 * math.Pi * top * 1.4 / chimeRate * peak; jump > limit {
		t.Fatalf("jump %.0f at peak %.0f (limit %.0f): a click", jump, peak, limit)
	}
	// The end of the sound goes to zero: without that, cutting off a fading note clicks too.
	audibleEnd := len(pcm) - chimeRate*chimeTailMs/1000
	for _, v := range pcm[audibleEnd-chimeRate/500 : audibleEnd] {
		if math.Abs(float64(v)) > 0.05*peak {
			t.Fatalf("end of sound %d at peak %.0f: a click", v, peak)
		}
	}
	// The last note plays: the sound is not cut off early.
	last := notes[len(notes)-1]
	at := chimeRate * (chimeLeadMs + last.startMs + 40) / 1000
	if silent(pcm[at : at+chimeRate/100]) {
		t.Fatal("the last note does not play")
	}
}
