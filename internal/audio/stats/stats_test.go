package stats

import (
	"sync"
	"testing"
	"time"
)

func TestCollectorSnapshot(t *testing.T) {
	start := time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)
	c := New(start)
	c.Wake("alisa")
	c.Wake("alisa")
	c.WakeSubhit("yandex")
	c.TurnEnd("rms_vad")
	c.VoiceCommand("next")
	c.Fault("vqe")
	c.Interruption()
	c.SpotterFed(false)
	c.SpotterFed(true)
	c.StopwordFed(true)
	if c.EmitDropped() != 1 {
		t.Fatal("EmitDropped")
	}
	c.RNNT(1234*time.Microsecond, true)
	c.RNNT(2*time.Millisecond, false)
	c.DoA(90)
	s := c.Snapshot()
	if !s.StartedAt.AsTime().Equal(start) || s.Wakes["alisa"] != 2 || s.WakeSubhits["yandex"] != 1 ||
		s.TurnEnds["rms_vad"] != 1 || s.VoiceCommands["next"] != 1 || s.Faults["vqe"] != 1 ||
		s.Interruptions != 1 || s.SpotterSubmitted != 2 || s.SpotterDropped != 1 ||
		s.StopwordSubmitted != 1 || s.StopwordDropped != 1 || s.EmitDropped != 1 ||
		s.RnntDecodes != 2 || s.RnntFailures != 1 || s.RnntLastMs != 2 || s.DoaLastDeg != 90 {
		t.Fatalf("snapshot %v", s)
	}
	c.Wake("alisa")
	if s.Wakes["alisa"] != 2 {
		t.Fatal("the snapshot shares a map with the collector")
	}
}

func TestNilCollectorIsSafe(t *testing.T) {
	var c *Collector
	c.Wake("alisa")
	c.Fault("x")
	if c.EmitDropped() != 0 {
		t.Fatal("nil")
	}
	if s := c.Snapshot(); s == nil || s.Wakes != nil {
		t.Fatal("empty snapshot")
	}
}

func TestCollectorConcurrent(t *testing.T) {
	c := New(time.Now())
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 1000 {
				c.Fault("alsa")
				_ = c.Snapshot()
			}
		}()
	}
	wg.Wait()
	if c.Snapshot().Faults["alsa"] != 4000 {
		t.Fatal("increments lost")
	}
}

func TestStepAndWindow(t *testing.T) {
	var s Step
	if s.AvgMs() != 0 {
		t.Fatal("empty window")
	}
	s.Add(10 * time.Millisecond)
	s.Add(20 * time.Millisecond)
	if s.AvgMs() != 15 || s.MaxMs() != 20 {
		t.Fatalf("avg=%v max=%v", s.AvgMs(), s.MaxMs())
	}
	if Ms(1250*time.Microsecond) != 1.3 {
		t.Fatalf("Ms = %v", Ms(1250*time.Microsecond))
	}
	if Window(32*time.Millisecond, 10*time.Second) != 313 || Window(16*time.Millisecond, 10*time.Second) != 625 {
		t.Fatal("window ~10 s on the Midi and the Mini")
	}
	if Window(0, time.Second) != 1 || Window(time.Hour, time.Second) != 1 {
		t.Fatal("degenerate windows")
	}
}

func TestVoiceprintCounters(t *testing.T) {
	c := New(time.Now())
	c.Voiceprint(120*time.Millisecond, true)
	c.Voiceprint(1500*time.Millisecond, false)
	if v := c.Voiceprints(); v.Computed != 1 || v.Failed != 1 || v.LastMs != 1500 {
		t.Fatalf("%+v", v)
	}
	if s := c.Snapshot(); s.Voiceprints != 1 || s.VoiceprintFailures != 1 || s.VoiceprintLastMs != 1500 {
		t.Fatalf("AudioStats: %v %v %v", s.Voiceprints, s.VoiceprintFailures, s.VoiceprintLastMs)
	}
	var nilC *Collector
	nilC.Voiceprint(time.Second, true)
	if nilC.Voiceprints() != (VoiceprintStats{}) {
		t.Fatal("nil")
	}
}
