package heal

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A dead carrier with LIVE microphones is not healed (live test
// 2026-10-26 15:15: a turn in the "BAD" phase gave real STT). The main regression:
// such probes used to restart audiod endlessly.
func TestCarrierDeadMicsAliveIsNotDeaf(t *testing.T) {
	m := &Monitor{MicsN: 4, SpkN: 2}
	for i := 0; i < 10; i++ {
		if v := m.Observe([]float64{8e6, 8e6, 8e6, 8e6, 0, 0, 0, 0}); v.Deaf || v.MicsDead {
			t.Fatalf("probe %d: %+v", i, v)
		}
	}
}

func TestDeafAfterTwoProbes(t *testing.T) {
	m := &Monitor{MicsN: 4, SpkN: 2}
	deaf := []float64{1e3, 2e3, 1e3, 2e3, 0, 0, 0, 0}
	if v := m.Observe(deaf); v.Deaf || !v.MicsDead || v.Bad != 1 {
		t.Fatalf("first probe: %+v", v)
	}
	if v := m.Observe(deaf); !v.Deaf {
		t.Fatalf("second probe: %+v", v)
	}
	m.Healed()
	if v := m.Observe(deaf); v.Deaf {
		t.Fatal("after healing the count starts over")
	}
	// live microphones reset the series
	m.Observe([]float64{8e7, 8e7, 8e7, 8e7, 4.8e8, 4.8e8})
	if v := m.Observe(deaf); v.Deaf {
		t.Fatal("the series should have been reset")
	}
}

func TestCarrierChangeReportedOnce(t *testing.T) {
	m := &Monitor{MicsN: 4, SpkN: 2}
	good := []float64{8e7, 8e7, 8e7, 8e7, 4.8e8, 4.8e8}
	if v := m.Observe(good); !v.CarrierChanged || !v.CarrierAlive || v.Carrier != 4.8e8 {
		t.Fatalf("carrier first appeared: %+v", v)
	}
	if v := m.Observe(good); v.CarrierChanged {
		t.Fatal("same carrier: no log")
	}
	if !m.CarrierAlive() {
		t.Fatal("CarrierAlive")
	}
}

func TestWrongLayoutIsInvalid(t *testing.T) {
	m := &Monitor{MicsN: 4, SpkN: 2}
	if v := m.Observe([]float64{1e3, 1e3}); v.Valid || v.Deaf {
		t.Fatalf("%+v", v)
	}
}

// memFS is the limiter's file system in memory.
type memFS struct{ data map[string][]byte }

func (f *memFS) read(p string) ([]byte, error) {
	b, ok := f.data[p]
	if !ok {
		return nil, errors.New("no file")
	}
	return b, nil
}

func (f *memFS) write(p string, b []byte) error { f.data[p] = b; return nil }

func TestLimiterWindow(t *testing.T) {
	fs := &memFS{data: map[string][]byte{}}
	clock := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	l := &Limiter{Path: "heals", Now: func() time.Time { return clock }, ReadFile: fs.read, WriteFile: fs.write}
	for i := 0; i < Max; i++ {
		if !l.Allow() {
			t.Fatalf("heal #%d must be allowed", i+1)
		}
		clock = clock.Add(time.Minute)
	}
	if l.Allow() {
		t.Fatal("over the window limit must be refused")
	}
	if l.Count() != Max {
		t.Fatalf("Count = %d", l.Count())
	}
	clock = clock.Add(Window) // the old stamps left the window
	if !l.Allow() {
		t.Fatal("stamps outside the window must not block")
	}
	if l.Count() != Max+1 {
		t.Fatalf("Count keeps the session history: %d", l.Count())
	}
}

func TestLimiterRealFile(t *testing.T) {
	l := &Limiter{Path: t.TempDir() + "/sub/heals"}
	if !l.Allow() || l.Count() != 1 {
		t.Fatal("file in the new directory")
	}
}

const ipcsOut = `
------ Shared Memory Segments --------
key        shmid      owner      perms      bytes      nattch     status
0x00000400 32768      root       666        65600      0
0x00000401 32769      root       666        65600      2
0x12345678 32770      root       666        65600      0

------ Semaphore Arrays --------
key        semid      owner      perms      nsems
0x00000400 0          root       666        1
0x00000401 1          root       666        1
`

func TestParseIpcs(t *testing.T) {
	shm, sem := ParseIpcs(ipcsOut)
	if strings.Join(shm, ",") != "32768" || strings.Join(sem, ",") != "0,1" {
		t.Fatalf("shm=%v sem=%v", shm, sem)
	}
	alive := strings.Replace(ipcsOut, "65600      0\n0x00000401", "65600      1\n0x00000401", 1)
	if shm, sem := ParseIpcs(alive); shm != nil || sem != nil {
		t.Fatalf("live segments must be left alone: %v %v", shm, sem)
	}
}

func TestDmixHygiene(t *testing.T) {
	var calls []string
	run := func(name string, args ...string) ([]byte, error) {
		calls = append(calls, name+" "+strings.Join(args, " "))
		if name == "ipcs" {
			return []byte(ipcsOut), nil
		}
		return nil, nil
	}
	DmixHygiene(slog.New(slog.NewTextHandler(io.Discard, nil)), run)
	if len(calls) != 2 || calls[1] != "ipcrm -m 32768 -s 0 -s 1" {
		t.Fatalf("calls %q", calls)
	}
	calls = nil
	DmixHygiene(slog.New(slog.DiscardHandler), func(string, ...string) ([]byte, error) {
		return nil, errors.New("no ipcs")
	})
}

func TestWatchdogExitsOnlyWhenStuckWhilePlaying(t *testing.T) {
	var last atomic.Int64
	last.Store(time.Unix(1000, 0).Unix())
	var playing atomic.Bool
	clock := atomic.Int64{}
	clock.Store(1010)
	exited := make(chan time.Duration, 1)
	w := &Watchdog{
		Every: time.Millisecond, Stuck: 20 * time.Second,
		Playing:  playing.Load,
		LastTick: &last,
		Now:      func() time.Time { return time.Unix(clock.Load(), 0) },
		Exit:     func(d time.Duration) { exited <- d },
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	clock.Store(1100) // no tick for a long time, but nothing is playing
	time.Sleep(20 * time.Millisecond)
	select {
	case <-exited:
		t.Fatal("silence without output is not a hang")
	default:
	}
	playing.Store(true)
	select {
	case d := <-exited:
		if d < 20*time.Second {
			t.Fatalf("stuck %v", d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("stuck write not noticed")
	}
	<-done
}
