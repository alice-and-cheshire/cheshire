package hub

import (
	"context"
	"sync/atomic"
	"testing"
)

func TestTranscribePrefersLocalRNNT(t *testing.T) {
	var calls atomic.Int32
	url := fakeSTT(t, func() (string, int) {
		calls.Add(1)
		return "whisper", 0
	})
	h := newTestHub(discardLog(), Config{SpeachesURL: url, SpeachesModel: "test"}, testRegistry(t))
	sess := &stationSession{st: h.c.reg.List()[0]}
	rep := newTurnReport(sess, turnInput{local: "rnnt"})
	h.turn.transcribe(context.Background(), sess, rep.in, rep)
	if rep.heard != "rnnt" || rep.sttBackend != "rnnt" || calls.Load() != 0 {
		t.Fatalf("local: %q %s calls=%d", rep.heard, rep.sttBackend, calls.Load())
	}
	rep = newTurnReport(sess, turnInput{ogg: []byte("ogg")})
	h.turn.transcribe(context.Background(), sess, rep.in, rep)
	if rep.heard != "whisper" || rep.sttBackend != "whisper" || rep.sttModel != "test" || calls.Load() != 1 {
		t.Fatalf("whisper: %q %s calls=%d", rep.heard, rep.sttBackend, calls.Load())
	}
}
