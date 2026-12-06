// capturering.go reads the microphones on their own thread.
//
// On the Mini the PDM driver holds a buffer of at most 32 KB: 1024 frames at 8 channels of S32, that is 21 ms
// of audio. While reading and processing ran on one thread, an engine tick (12 ms on average, sometimes 35)
// kept the data from being picked up in time, and capture went into overrun. Each stream restart also
// resets the sound modules in the kernel ("reset all modules"), so it cost not a tick but about 330 ms.
// As of 2026-11-06: 76 restarts a minute, 57% of the audio reached the engine (36 chunks a second
// instead of 62.5), and VAD took the click at every seam for voice (docs/mini-port.md, "Capture without
// losses").
//
// Here the thread only reads and puts chunks into a ring, and the engine takes them at its own pace.
// An engine lag of one tick no longer costs anything, and a lag of the whole ring loses
// the oldest chunks: latency is bounded, fresh audio matters more.
package main

import (
	"context"
	"errors"
	"log/slog"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// captureRetryRead is the read thread's pause after an error: retries without a pause would spin the core.
const captureRetryRead = captureRetryPause

var errNoReopen = errors.New("capture: the source cannot reopen")

// captureStats is the capture's health for diagnostics.
type captureStats struct {
	xruns   uint64 // driver overruns: audio lost before us
	lost    uint64 // chunks pushed out of the ring: the engine fell a whole ring behind
	backlog int    // how many chunks waited for the engine, the maximum since the last poll
}

// captureRing is the ring of chunks between the read thread and the engine. Implements the engine's captureFace;
// WideRMS and Reopen are proxied to the source so that only the read thread touches it
// (ALSA is single-threaded on one descriptor).
type captureRing struct {
	log *slog.Logger
	src captureFace

	slots [][]int16
	errs  []error
	full  chan int // filled slots, in order
	free  chan int // free slots

	stop   <-chan struct{}
	reopen chan chan error

	lost    atomic.Uint64
	backlog atomic.Int64

	mu             sync.Mutex
	wideAC, wideDC []float64
}

// newCaptureRing returns a ring of depth chunks of chunkSamples samples. The thread is not started yet:
// see start. There are never fewer than two slots: one is taken by reading.
func newCaptureRing(log *slog.Logger, src captureFace, chunkSamples, depth int) *captureRing {
	if depth < 2 {
		depth = 2
	}
	r := &captureRing{
		log:    log,
		src:    src,
		slots:  make([][]int16, depth),
		errs:   make([]error, depth),
		full:   make(chan int, depth),
		free:   make(chan int, depth),
		reopen: make(chan chan error),
	}
	for i := range r.slots {
		r.slots[i] = make([]int16, chunkSamples)
		r.free <- i
	}
	return r
}

// start starts the read thread; it lives as long as ctx. Capture is not closed then:
// closing it by hand shuts down the PDM (see serveClient).
func (r *captureRing) start(ctx context.Context) {
	r.stop = ctx.Done()
	go r.run(ctx)
}

func (r *captureRing) run(ctx context.Context) {
	// No UnlockOSThread: a thread with real-time priority must not go back to the common
	// Go pool; when the goroutine exits, the runtime ends the thread with it.
	runtime.LockOSThread()
	raiseCapturePriority(r.log)
	wide, _ := r.src.(interface {
		WideRMS() ([]float64, []float64)
	})
	for ctx.Err() == nil {
		select {
		case reply := <-r.reopen:
			reply <- r.reopenSource()
		default:
		}
		i := r.nextSlot()
		err := r.src.Read(r.slots[i])
		if err == nil && wide != nil {
			r.keepWide(wide)
		}
		r.errs[i] = err
		r.full <- i // does not block: the capacity equals the number of slots
		if n := int64(len(r.full)); n > r.backlog.Load() {
			r.backlog.Store(n)
		}
		if err != nil {
			select {
			case <-ctx.Done():
			case <-time.After(captureRetryRead):
			}
		}
	}
}

// nextSlot returns the slot for the next read. If none is free, the engine fell a whole ring behind, and the oldest
// chunk gives way.
func (r *captureRing) nextSlot() int {
	select {
	case i := <-r.free:
		return i
	default:
	}
	select {
	case i := <-r.free:
		return i
	case i := <-r.full:
		r.lost.Add(1)
		return i
	}
}

// keepWide copies the S32 probe for the audio thread: the source writes it on every read.
func (r *captureRing) keepWide(wide interface {
	WideRMS() ([]float64, []float64)
}) {
	ac, dc := wide.WideRMS()
	r.mu.Lock()
	r.wideAC = append(r.wideAC[:0], ac...)
	r.wideDC = append(r.wideDC[:0], dc...)
	r.mu.Unlock()
}

// Read returns the next chunk; a read error comes in the same order as the chunks.
func (r *captureRing) Read(pcm []int16) error {
	select {
	case i := <-r.full:
		err := r.errs[i]
		if err == nil {
			copy(pcm, r.slots[i])
		}
		r.free <- i // does not block: the capacity equals the number of slots
		return err
	case <-r.stop:
		return context.Canceled
	}
}

// WideRMS is the S32 probe of the last chunk read; S16 has none.
func (r *captureRing) WideRMS() ([]float64, []float64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.wideAC) == 0 {
		return nil, nil
	}
	return slices.Clone(r.wideAC), slices.Clone(r.wideDC)
}

// Reopen reopens the PCM on the read thread, between two reads.
func (r *captureRing) Reopen() error {
	reply := make(chan error, 1)
	select {
	case r.reopen <- reply:
	case <-r.stop:
		return context.Canceled
	}
	select {
	case err := <-reply:
		return err
	case <-r.stop:
		return context.Canceled
	}
}

func (r *captureRing) reopenSource() error {
	ro, ok := r.src.(interface{ Reopen() error })
	if !ok {
		return errNoReopen
	}
	return ro.Reopen()
}

// stats returns the counters since start and the queue maximum since the last poll.
func (r *captureRing) stats() captureStats {
	st := captureStats{lost: r.lost.Load(), backlog: int(r.backlog.Swap(0))}
	if x, ok := r.src.(interface{ Xruns() uint64 }); ok {
		st.xruns = x.Xruns()
	}
	return st
}
