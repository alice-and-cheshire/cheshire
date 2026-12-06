package supervisor

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

// stopTimeout is the SIGTERM deadline in tests.
const stopTimeout = 5 * time.Second

// fakeProc is a process that exits when the test says so (or on SIGTERM if term).
type fakeProc struct {
	pid     int
	exit    chan int
	term    bool // SIGTERM stops it
	mu      sync.Mutex
	signals []os.Signal
}

func (p *fakeProc) Pid() int  { return p.pid }
func (p *fakeProc) Wait() int { return <-p.exit }
func (p *fakeProc) Signal(sig os.Signal) error {
	p.mu.Lock()
	p.signals = append(p.signals, sig)
	p.mu.Unlock()
	if sig == syscall.SIGKILL || (p.term && sig == syscall.SIGTERM) {
		select {
		case p.exit <- 128 + int(sig.(syscall.Signal)):
		default:
		}
	}
	return nil
}

type starter struct {
	mu    sync.Mutex
	procs []*fakeProc
	term  bool
	fail  int // this many first starts fail
	next  chan *fakeProc
}

func (s *starter) start() (Process, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fail > 0 {
		s.fail--
		return nil, errors.New("no binary")
	}
	p := &fakeProc{pid: 100 + len(s.procs), exit: make(chan int, 1), term: s.term}
	s.procs = append(s.procs, p)
	if s.next != nil {
		s.next <- p
	}
	return p, nil
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// Tests run on the clock of a synctest bubble: the supervisor lives on time.Now and time.After, in the bubble pauses
// pass instantly and exactly, and their length shows in the start times (it used to be a fake
// Clock that recorded the pauses).

// timedStarter is a starter that remembers when each start happened (bubble time).
type timedStarter struct {
	*starter
	at []time.Time
}

func (s *timedStarter) start() (Process, error) {
	s.mu.Lock()
	s.at = append(s.at, time.Now())
	s.mu.Unlock()
	return s.starter.start()
}

func (s *timedStarter) starts() []time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Time(nil), s.at...)
}

func newTest(st *timedStarter, external func(int) bool) *Supervisor {
	return New(Config{Name: "audiod", Start: st.start, Log: quiet(), External: external,
		BackoffMin: time.Second, BackoffMax: 8 * time.Second, StableAfter: time.Minute, StopTimeout: stopTimeout})
}

// An exit means a restart with a doubling pause up to the ceiling; a process that ran for a minute resets it.
func TestRestartsWithBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := &timedStarter{starter: &starter{next: make(chan *fakeProc, 10), term: true}}
		s := newTest(st, nil)
		ctx, cancel := context.WithCancel(context.Background())
		go s.Run(ctx)

		codes := []int{3, 1, 0, 3, 3, 3, 3}
		lived := map[int]time.Duration{3: 2 * time.Minute}
		for i, code := range codes {
			p := <-st.next
			time.Sleep(lived[i])
			p.exit <- code
		}
		<-st.next
		cancel()
		s.Stop()
		want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, time.Second, 2 * time.Second,
			4 * time.Second, 8 * time.Second}
		at := st.starts()
		for i, d := range want {
			if got := at[i+1].Sub(at[i]) - lived[i]; got != d {
				t.Fatalf("pause %d: %v, want %v (starts %v)", i, got, d, at)
			}
		}
		if s.Restarts() != uint32(len(codes)) {
			t.Fatalf("restarts %d", s.Restarts())
		}
		if ec := s.ExitCodes(); ec[3] != 5 || ec[1] != 1 || ec[0] != 1 {
			t.Fatalf("codes %v", ec)
		}
	})
}

// SIGTERM ignored: SIGKILL exactly after StopTimeout.
func TestStopTerminatesThenKills(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := &timedStarter{starter: &starter{next: make(chan *fakeProc, 1)}}
		s := newTest(st, nil)
		go s.Run(context.Background())
		p := <-st.next
		began := time.Now()
		s.Stop()
		if took := time.Since(began); took != stopTimeout {
			t.Fatalf("SIGKILL after %v, want %v", took, stopTimeout)
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		if len(p.signals) != 2 || p.signals[0] != syscall.SIGTERM || p.signals[1] != syscall.SIGKILL {
			t.Fatalf("signals %v", p.signals)
		}
	})
}

// No binary: retry after BackoffMax without crashing.
func TestStartFailureRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := &timedStarter{starter: &starter{next: make(chan *fakeProc, 1), fail: 2, term: true}}
		s := newTest(st, nil)
		go s.Run(context.Background())
		<-st.next
		s.Stop()
		at := st.starts()
		if len(at) != 3 || at[1].Sub(at[0]) != 8*time.Second || at[2].Sub(at[1]) != 8*time.Second {
			t.Fatalf("starts %v", at)
		}
	})
}

// The other instance goes away within three polls: we take the process over; it does not go away within ExternalGrace:
// we step aside.
func TestExternal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := &timedStarter{starter: &starter{next: make(chan *fakeProc, 1), term: true}}
		checks := 0
		began := time.Now()
		s := newTest(st, func(int) bool { checks++; return checks < 3 })
		go s.Run(context.Background())
		<-st.next
		s.Stop()
		if at := st.starts(); len(at) != 1 || at[0].Sub(began) != 2*externalPoll || !s.Supervising() {
			t.Fatalf("start %v after %v", at, began)
		}

		stay := &timedStarter{starter: &starter{}}
		began = time.Now()
		s = newTest(stay, func(int) bool { return true })
		s.Run(context.Background())
		if took := time.Since(began); took != 10*time.Second || len(stay.procs) != 0 || s.Supervising() {
			t.Fatalf("waited %v, started %d", took, len(stay.procs))
		}
	})
}

func TestCancelTerminatesGracefully(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		st := &timedStarter{starter: &starter{next: make(chan *fakeProc, 1), term: true}}
		s := newTest(st, nil)
		ctx, cancel := context.WithCancel(context.Background())
		go s.Run(ctx)
		p := <-st.next
		cancel()
		s.Stop()
		if len(p.signals) != 1 || p.signals[0] != syscall.SIGTERM {
			t.Fatalf("signals %v", p.signals)
		}
		if s.Restarts() != 0 {
			t.Fatal("a stop counted as a restart")
		}
	})
}

// A real process: exit code and death by signal.
func TestExecStarter(t *testing.T) {
	sh := "/bin/sh"
	if _, err := os.Stat(sh); err != nil {
		t.Skip("no /bin/sh")
	}
	log := filepath.Join(t.TempDir(), "out.log")
	p, err := ExecStarter(sh, []string{"-c", "echo hi; exit 3"}, log)()
	if err != nil {
		t.Fatal(err)
	}
	if code := p.Wait(); code != 3 {
		t.Fatalf("code %d", code)
	}
	if b, _ := os.ReadFile(log); string(b) != "hi\n" {
		t.Fatalf("log %q", b)
	}
	p, err = ExecStarter(sh, []string{"-c", "sleep 10"}, "")()
	if err != nil {
		t.Fatal(err)
	}
	_ = p.Signal(syscall.SIGTERM)
	if code := p.Wait(); code != 128+int(syscall.SIGTERM) {
		t.Fatalf("code after SIGTERM %d", code)
	}
	if _, err := ExecStarter("/nonexistent/audiod", nil, "")(); err == nil {
		t.Fatal("a nonexistent binary started")
	}
}
