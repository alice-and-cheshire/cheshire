package main

import (
	"sync"
	"testing"
	"time"

	devicev1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/device/v1"
	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/audio/turn"
	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

// The ID contract (B8): audiod numbers wake word turns from 1 and Listen does not reset it,
// cheshired's turns (from 1<<30) go as is.
func TestTurnIDContract(t *testing.T) {
	e := testEngine(engineOptions{})
	e.openWake("alisa")
	e.woke = false
	e.StartListening(stationv1.ListenReason_LISTEN_REASON_FOLLOWUP, listenIDBase+7, listenIDBase+7, 0)
	e.applyControl()
	if e.turn.ID() != listenIDBase+7 || e.turn.StreamID() != listenIDBase+7 {
		t.Fatalf("listen id %d/%d", e.turn.ID(), e.turn.StreamID())
	}
	e.openWake("yandex")
	e.woke = false
	if e.turn.ID() != 2 || e.turn.StreamID() != 2 {
		t.Fatalf("second wake after listen: %d, want 2: Listen does not reset the counter", e.turn.ID())
	}
	e.wakeSeq = listenIDBase - 1
	e.openWake("alisa")
	if e.turn.ID() != 1 {
		t.Fatalf("the counter did not wrap below 1<<30: %d", e.turn.ID())
	}
	var wakes []uint32
	for _, m := range drain(e.out) {
		if w := m.GetWake(); w != nil {
			if w.TurnId != w.StreamId {
				t.Fatalf("stream_id wake ≠ turn_id: %v", w)
			}
			wakes = append(wakes, w.TurnId)
		}
	}
	if len(wakes) != 3 || wakes[0] != 1 || wakes[1] != 2 || wakes[2] != 1 {
		t.Fatalf("wakes %v", wakes)
	}
}

// A second word in the same tick does not push out the turn just opened.
func TestSecondWakeInSameTickIgnored(t *testing.T) {
	e := testEngine(engineOptions{})
	e.openWake("alisa")
	first := e.turn
	e.openWake("yandex")
	if e.turn != first || first.Closed() {
		t.Fatal("the turn was pushed out by a word in the same tick")
	}
}

// ListeningStarted goes out before the turn's preroll frames, like WakeDetected for a word.
func TestListenOpensTurnWithShortPreroll(t *testing.T) {
	e := testEngine(engineOptions{})
	for range 40 {
		e.preroll.Push([]byte{1}, 59)
	}
	e.StartListening(stationv1.ListenReason_LISTEN_REASON_FOLLOWUP, listenIDBase, listenIDBase+1, 8000)
	if e.turn != nil {
		t.Fatal("the turn was not opened on the audio thread")
	}
	e.applyControl()
	msgs := drain(e.out)
	if msgs[0].GetListening() == nil || msgs[0].GetListening().StreamId != listenIDBase+1 {
		t.Fatalf("first message %v", msgs[0])
	}
	frames := 0
	for _, m := range msgs[1:] {
		if f := m.GetFrame(); f != nil {
			frames++
			if f.VadRms != 0 {
				t.Fatal("the tail of the answer is visible to the hub's detector")
			}
		}
	}
	if frames != turn.ListenPrerollFrames {
		t.Fatalf("%d preroll frames", frames)
	}
}

func TestStopListeningAndMute(t *testing.T) {
	e := testEngine(engineOptions{})
	e.openWake("alisa")
	e.StopListening(99, stationv1.EndReason_END_REASON_HUB_SILENCE) // someone else's turn
	e.applyControl()
	if e.turn == nil {
		t.Fatal("someone else's turn was closed")
	}
	e.StopListening(0, stationv1.EndReason_END_REASON_HUB_SILENCE)
	e.applyControl()
	ends := endings(drain(e.out))
	if e.turn != nil || len(ends) != 1 || ends[0].Detector != "hub" || ends[0].Reason != stationv1.EndReason_END_REASON_HUB_SILENCE {
		t.Fatalf("end by the hub: %v", ends)
	}
	e.woke = false
	e.openWake("alisa")
	e.SetMute(true)
	e.applyControl()
	ends = endings(drain(e.out))
	if e.turn != nil || len(ends) != 1 || ends[0].Reason != stationv1.EndReason_END_REASON_CANCELLED || ends[0].Detector != "cancelled" {
		t.Fatalf("mute: %v", ends)
	}
	e.StartListening(stationv1.ListenReason_LISTEN_REASON_BUTTON, listenIDBase, listenIDBase, 0)
	e.applyControl()
	if e.turn != nil {
		t.Fatal("while muted no turn opens")
	}
	e.applyConfig(&devicev1.AudioConfig{PrerollMs: 200, EndSilenceMs: 900, MaxUtteranceMs: 5000})
	e.applyControl()
	if e.cfg.EndSilenceMs != 900 || e.cfg.MaxMs != 5000 || e.preroll.Max != 10 {
		t.Fatalf("config %+v, preroll %d", e.cfg, e.preroll.Max)
	}
}

func endings(msgs []*devicev1.FromAudio) []*stationv1.SpeechEnded {
	var out []*stationv1.SpeechEnded
	for _, m := range msgs {
		if s := m.GetSpeechEnded(); s != nil {
			out = append(out, s)
		}
	}
	return out
}

// Regression B2: the hub closed a turn from the IPC thread while the audio thread wrote frames into it:
// a race (under -race) and frames after the Last marker. Now commands go through a queue.
func TestStopListeningRacesWithAudioThread(t *testing.T) {
	cap := newFakeCapture()
	sp := &fakeSpotter{}
	e := testEngine(engineOptions{Capture: cap, Spotter: sp})
	start(t, e)
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() { // audio: endless speech
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			select {
			case cap.periods <- speechPeriod:
			case <-stop:
				return
			}
		}
	}()
	var got []*devicev1.FromAudio
	collect := func() { got = append(got, drain(e.out)...) }
	for i := 0; i < 200; i++ {
		id := uint32(listenIDBase + i)
		switch i % 4 {
		case 0:
			e.StartListening(stationv1.ListenReason_LISTEN_REASON_HUB, id, id, 0)
		case 1:
			sp.push(yevil.EventConfirmationNPU)
		case 2:
			e.StopListening(0, stationv1.EndReason_END_REASON_HUB_SILENCE)
		case 3:
			e.SetMute(i%8 == 3)
		}
		time.Sleep(200 * time.Microsecond)
		collect()
	}
	close(stop)
	wg.Wait()
	time.Sleep(20 * time.Millisecond)
	collect()
	closed := map[uint32]bool{}
	for _, m := range got {
		f := m.GetFrame()
		if f == nil {
			continue
		}
		if closed[f.StreamId] {
			t.Fatalf("frame of stream %d after its Last", f.StreamId)
		}
		if f.Last {
			closed[f.StreamId] = true
		}
	}
	if len(closed) == 0 {
		t.Fatal("no turn closed: the test checked nothing")
	}
}

// speechPeriod is a period of speech (a ±3000 square wave) for races.
var speechPeriod = func() []int16 {
	p := make([]int16, 512*8)
	for i := range p {
		if (i/8)%2 == 0 {
			p[i] = 3000
		} else {
			p[i] = -3000
		}
	}
	return p
}()
