package quiet

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log/slog"
	"math"
	"sync"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/stations"
)

const testDevice = "STATION-1"

// fakeHost — the hub's session layer: station testDevice is connected, its volume, what was sent to
// it and what went to HA.
type fakeHost struct {
	mu     sync.Mutex
	online bool
	volume uint32
	known  bool
	sent   []*stationv1.Downlink
	haDND  []bool
	now    time.Time
	paused []string
}

func (f *fakeHost) Send(deviceID string, dn *stationv1.Downlink) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.online || deviceID != testDevice {
		return errors.New("станция не на связи")
	}
	f.sent = append(f.sent, dn)
	if v := dn.GetCommand().GetVolume(); v != nil {
		f.volume, f.known = v.GetLevel(), true
	}
	return nil
}

func (f *fakeHost) Volume(string) (uint32, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.volume, f.known && f.online
}

func (f *fakeHost) DND(_ string, on bool) {
	f.mu.Lock()
	f.haDND = append(f.haDND, on)
	f.mu.Unlock()
}

func (f *fakeHost) Now() time.Time { return f.now }

func (f *fakeHost) OnVoiceCommand(_, command string) {
	f.mu.Lock()
	f.paused = append(f.paused, command)
	f.mu.Unlock()
}

func (f *fakeHost) setVolume(v uint32) {
	f.mu.Lock()
	f.volume, f.known = v, true
	f.mu.Unlock()
}

// volumes — the SetVolume levels the station received.
func (f *fakeHost) volumes() []uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []uint32
	for _, dn := range f.sent {
		if v := dn.GetCommand().GetVolume(); v != nil {
			out = append(out, v.GetLevel())
		}
	}
	return out
}

func (f *fakeHost) count(match func(*stationv1.Downlink) bool) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, dn := range f.sent {
		if match(dn) {
			n++
		}
	}
	return n
}

func newTestQuiet(t *testing.T, sched map[string]Window) (*Quiet, *fakeHost, *stations.Station) {
	t.Helper()
	reg, err := stations.ParseRegistry(testDevice + ":Спальня:bedroom:tok")
	if err != nil {
		t.Fatal(err)
	}
	host := &fakeHost{online: true}
	q := New(Config{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Stations: reg, Schedule: sched, Music: host}, host)
	return q, host, reg.Get(testDevice)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting: %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestDNDCapsAndRestoresVolume(t *testing.T) {
	q, host, st := newTestQuiet(t, nil)
	ctx := context.Background()
	host.setVolume(40)
	if err := q.SetDND(ctx, testDevice, true, "test"); err != nil || !q.DNDOn(testDevice) {
		t.Fatal(err)
	}
	if got := host.volumes(); len(got) != 1 || got[0] != DefaultVolumeCap {
		t.Fatalf("ceiling: %v", got)
	}
	_ = q.SetDND(ctx, testDevice, true, "test") // a repeat does nothing
	_ = q.SetDND(ctx, testDevice, false, "test")
	if got := host.volumes(); len(got) != 2 || got[1] != 40 {
		t.Fatalf("volume restore: %v", got)
	}
	// Turned up at night: in the morning the volume is not touched.
	_ = q.SetDND(ctx, testDevice, true, "test")
	host.setVolume(35)
	_ = q.SetDND(ctx, testDevice, false, "test")
	if got := host.volumes(); len(got) != 3 {
		t.Fatalf("the person's volume was overwritten: %v", got)
	}
	if len(host.haDND) != 5 || q.SetDND(ctx, "NOPE", true, "test") == nil {
		t.Fatalf("HA: %v", host.haDND)
	}
	if limit, schedule := q.DNDView(st); limit != DefaultVolumeCap || schedule != "" {
		t.Fatalf("view: %d %q", limit, schedule)
	}
}

// The volume is unknown when turning on: the ceiling comes with the station's first report.
func TestDNDPendingCap(t *testing.T) {
	q, host, _ := newTestQuiet(t, nil)
	_ = q.SetDND(context.Background(), testDevice, true, "test")
	if len(host.volumes()) != 0 {
		t.Fatal("volume set blind")
	}
	q.OnVolume(testDevice, 60)
	q.OnVolume(testDevice, 60)
	if got := host.volumes(); len(got) != 1 || got[0] != DefaultVolumeCap {
		t.Fatalf("ceiling from the report: %v", got)
	}
}

func TestDNDSchedule(t *testing.T) {
	night, day := Window{From: 23 * 60, To: 7 * 60}, Window{From: 13 * 60, To: 14*60 + 30}
	at := func(hm string) time.Time { tm, _ := time.Parse("15:04", hm); return tm }
	for hm, want := range map[string]bool{"22:59": false, "23:00": true, "03:00": true, "06:59": true, "07:00": false} {
		if night.contains(at(hm)) != want {
			t.Errorf("night %s: %v", hm, !want)
		}
	}
	if !day.contains(at("13:30")) || day.contains(at("14:30")) || night.String() != "23:00-07:00" {
		t.Fatal("daytime window")
	}

	q, _, st := newTestQuiet(t, map[string]Window{"bedroom": night, "кабинет": day})
	if _, schedule := q.DNDView(st); schedule != "23:00-07:00" {
		t.Fatalf("station window: %q", schedule)
	}
	ctx := context.Background()
	last := map[string]bool{}
	q.dndTick(ctx, last, at("12:00"))
	if q.DNDOn(testDevice) {
		t.Fatal("turned on outside the window at start")
	}
	q.dndTick(ctx, last, at("23:00"))
	if !q.DNDOn(testDevice) {
		t.Fatal("the window boundary did not turn it on")
	}
	_ = q.SetDND(ctx, testDevice, false, "ui") // turned off by hand in the middle of the night
	q.dndTick(ctx, last, at("23:30"))
	if q.DNDOn(testDevice) {
		t.Fatal("the schedule overrode the manual turn-off")
	}
	q.dndTick(ctx, last, at("07:00"))
	q.dndTick(ctx, last, at("23:00"))
	if !q.DNDOn(testDevice) {
		t.Fatal("the next night did not turn it on")
	}
	// The retained state after a restart does not override a mode already set.
	_ = q.SetDND(ctx, testDevice, false, "ui")
	if _ = q.SetDND(ctx, testDevice, true, "restore"); q.DNDOn(testDevice) {
		t.Fatal("the retained echo overrode the switch")
	}
}

// The schedule in the background: a hub that comes up in the middle of a window turns the mode on at once; without windows, nothing.
func TestDNDScheduleStart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	empty, _, _ := newTestQuiet(t, nil)
	empty.Start(ctx)
	q, host, _ := newTestQuiet(t, map[string]Window{"bedroom": {From: 0, To: 24*60 - 1}})
	host.now = time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	q.Start(ctx)
	waitFor(t, "the window turned the mode on", func() bool { return q.DNDOn(testDevice) })
}

func TestNoiseColors(t *testing.T) {
	for _, color := range []string{"white", "pink", "brown"} {
		gen, err := newNoiseGen(color, 42)
		if err != nil {
			t.Fatal(err)
		}
		var sum float64
		var clipped, n int
		for range 100 { // 2 s
			frame := renderNoiseFrame(gen, noiseLevel)
			for i := 0; i < len(frame); i += 4 {
				v := int16(binary.LittleEndian.Uint16(frame[i:]))
				f := float64(v) / math.MaxInt16
				sum += f * f
				if v == math.MaxInt16 || v == -math.MaxInt16 {
					clipped++
				}
				n++
			}
		}
		if rms := math.Sqrt(sum / float64(n)); rms < 0.02 || rms > 0.2 || clipped > n/1000 {
			t.Errorf("%s: rms %.3f, %d of %d clipped", color, rms, clipped, n)
		}
	}
	if _, err := newNoiseGen("blue", 1); err == nil {
		t.Fatal("blue noise")
	}
}

func TestNoiseStartsAndStops(t *testing.T) {
	q, host, st := newTestQuiet(t, nil)
	ctx := context.Background()
	send := func(dn *stationv1.Downlink) error { return host.Send(testDevice, dn) }
	if err := q.StartNoise(ctx, st, send, "violet"); err == nil {
		t.Fatal("violet noise")
	}
	if err := q.StartNoise(ctx, st, send, "pink"); err != nil {
		t.Fatal(err)
	}
	isAudio := func(dn *stationv1.Downlink) bool { return dn.GetAudio() != nil }
	waitFor(t, "warm-up and real pace", func() bool { return host.count(isAudio) > noisePrimeFrames+3 })
	var play *stationv1.PlayStream
	host.mu.Lock()
	for _, dn := range host.sent {
		if p := dn.GetCommand().GetPlay(); p != nil {
			play = p
		}
	}
	host.mu.Unlock()
	if play == nil || play.GetChannel() != stationv1.Channel_CHANNEL_MEDIA || play.GetFormat().GetSampleRate() != noiseRate || q.NoiseColor(testDevice) != "pink" {
		t.Fatalf("PlayStream: %v", play)
	}
	q.NoiseFinished(testDevice, play.GetStreamId()+1) // someone else's stream
	q.NoiseFinished(testDevice, play.GetStreamId())
	waitFor(t, "noise stopped", func() bool { return q.NoiseColor(testDevice) == "" })
	if q.StopNoise(testDevice, true) {
		t.Fatal("stopped noise that does not exist")
	}
	_ = q.StartNoise(ctx, st, send, "brown")
	if !q.StopNoise(testDevice, true) || host.count(func(dn *stationv1.Downlink) bool { return dn.GetCommand().GetStop().GetStreamId() >= noiseStreamBase }) != 1 {
		t.Fatal("the noise stream was not taken down on the speaker")
	}
}

func TestSleepTimerFadesAndStops(t *testing.T) {
	q, host, st := newTestQuiet(t, nil)
	host.setVolume(40)
	send := func(dn *stationv1.Downlink) error { return host.Send(testDevice, dn) }
	_ = q.StartNoise(context.Background(), st, send, "white")
	at := q.SetSleepTimer(context.Background(), st, 300*time.Millisecond)
	if time.Until(at) <= 0 || q.SleepTimerAt(testDevice) != at {
		t.Fatalf("timer: %v", at)
	}
	waitFor(t, "timer fired", func() bool { return q.SleepTimerAt(testDevice).IsZero() && q.NoiseColor(testDevice) == "" })
	waitFor(t, "volume restored", func() bool {
		v := host.volumes()
		return len(v) == sleepFadeSteps+1 && v[len(v)-1] == 40
	})
	if v := host.volumes(); v[0] >= 40 || v[sleepFadeSteps-1] != 0 {
		t.Fatalf("fade: %v", v)
	}
	host.mu.Lock()
	paused := append([]string(nil), host.paused...)
	host.mu.Unlock()
	if host.count(func(dn *stationv1.Downlink) bool {
		return dn.GetCommand().GetStop().GetChannel() == stationv1.Channel_CHANNEL_MEDIA
	}) < 2 || len(paused) != 1 || paused[0] != "pause" {
		t.Fatalf("MEDIA not stopped or music not paused: %v", paused)
	}
	// A cancelled timer touches nothing; "stop" cancels it silently.
	q.SetSleepTimer(context.Background(), st, time.Hour)
	q.SetSleepTimer(context.Background(), st, 0)
	q.SetSleepTimer(context.Background(), st, time.Hour)
	q.CancelSleepTimer(testDevice)
	if !q.SleepTimerAt(testDevice).IsZero() {
		t.Fatal("timer not cancelled")
	}
}
