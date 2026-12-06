package main

import (
	"testing"
)

// In silence the hub gets the pm3 beam (×beamGain), when the speaker sounds the old channel.
func TestBeamUplink(t *testing.T) {
	vqe := &fakeVQE{lvl: 0.01, aec: 0.002}
	e := testEngine(engineOptions{VQE: vqe, UplinkBeam: true})
	b := e.newTickBuffers()
	b.out.reset(vqe)
	aec := []float32{0.1}

	got := e.beamUplink(b, aec)
	pm3, _ := vqe.Out(1, 3)
	if len(got) != len(pm3) || got[0] != pm3[0]*beamGain {
		t.Fatalf("not pm3 in silence: %v", got[:min(3, len(got))])
	}
	e.sound.any = true
	if got := e.beamUplink(b, aec); &got[0] != &aec[0] {
		t.Fatal("while the speaker sounds the channel must stay the same")
	}
	e.sound.any, e.uplinkBeam = false, false
	if got := e.beamUplink(b, nil); got != nil {
		t.Fatal("a disabled beam changes the channel")
	}
}
