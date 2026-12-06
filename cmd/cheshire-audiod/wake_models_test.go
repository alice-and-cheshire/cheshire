package main

import (
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/audio/stats"
	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

func TestExtraWakeOpensNamedTurn(t *testing.T) {
	sp := &fakeSpotter{}
	sp.push(yevil.EventRejectionNPU, yevil.EventConfirmationFirstStage)
	st := stats.New(time.Now())
	e := testEngine(engineOptions{Stats: st, Models: engineModels{wakeExtras: []wakeModel{{word: "yandex", sp: sp}}}})
	e.sound.any = true // music was playing
	e.feedWakeExtras([]int16{1, 2, 3})
	messages := drain(e.out)
	if len(messages) != 1 || messages[0].GetWake() == nil {
		t.Fatalf("expected WakeDetected: %#v", messages)
	}
	wake := messages[0].GetWake()
	if wake.WakeWord != "yandex" || wake.TurnId != 1 || wake.StreamId != 1 || !wake.BargeIn {
		t.Fatalf("wrong wake: %#v", wake)
	}
	if e.turn == nil || sp.fedCount() != 1 {
		t.Fatal("extra wake did not open a turn or did not get PCM")
	}
	if s := st.Snapshot(); s.Wakes["yandex"] != 1 || s.WakeSubhits["yandex"] != 1 {
		t.Fatalf("telemetry %v", s)
	}
}
