package input

import (
	"context"
	"io"
	"time"
)

// Reopening a missing or dropped device: the speaker may
// return EACCES until cheshired has root rights, and the device
// may appear later. The delay doubles up to the maximum.
const (
	reopenBackoffMin  = 100 * time.Millisecond
	reopenBackoffMax  = 5 * time.Second
	reopenBackoffLife = 10 * time.Second // lived this long: the failure counter is reset
)

// keyEdge is a button press/release with the event timestamp.
type keyEdge struct {
	code uint16
	down bool
	at   time.Time
}

// reopenDelay is the delay before open attempt number attempts (from zero):
// 100 ms, doubling, at most 5 s.
func reopenDelay(attempts int) time.Duration {
	d := reopenBackoffMin
	for i := 0; i < attempts && d < reopenBackoffMax; i++ {
		d *= 2
	}
	if d > reopenBackoffMax {
		d = reopenBackoffMax
	}
	return d
}

// sleepCtx waits for d or for ctx to be cancelled; false means ctx was cancelled.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// runDevice opens the device and reads it until ctx is cancelled, surviving
// open errors and read failures (re-open with backoff).
func (m *Manager) runDevice(ctx context.Context, path string, size int) {
	attempts := 0
	for ctx.Err() == nil {
		dev, err := m.open(path)
		if err != nil {
			delay := reopenDelay(attempts)
			m.logf("input: %s: open failed: %v; retrying in %v", path, err, delay)
			if !sleepCtx(ctx, delay) {
				return
			}
			attempts++
			continue
		}
		openedAt := time.Now()
		err = m.readDevice(ctx, path, dev, size)
		_ = dev.Close()
		if ctx.Err() != nil {
			return
		}
		// A device that lived long enough resets the failure counter:
		// a flapping remote must not push the delay to 5 s forever.
		if time.Since(openedAt) >= reopenBackoffLife {
			attempts = 0
		} else {
			attempts++
		}
		delay := reopenDelay(attempts)
		m.logf("input: %s: read interrupted: %v; reopening in %v", path, err, delay)
		if !sleepCtx(ctx, delay) {
			return
		}
	}
}

// readDevice reads the device's events until an error, EOF or ctx is cancelled.
//
// The read blocks, and gestures also need timers (the long threshold, the double
// window), so the device is split in two: the readEdges goroutine
// parses records and filters EV_KEY, and the select below combines its channel
// with the timer of the detectors' deadlines.
func (m *Manager) readDevice(ctx context.Context, path string, dev io.ReadCloser, size int) error {
	detectors := m.detectors(path)
	edges := make(chan keyEdge)
	readErr := make(chan error, 1)
	go readEdges(ctx, dev, size, detectors, edges, readErr)

	clk := gestureClock{deadlines: make(map[uint16]time.Time, len(detectors))}
	defer clk.stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-readErr:
			return err
		case e := <-edges:
			clk.lastEvent, clk.lastReal = e.at, time.Now()
			dl, ok := detectors[e.code].Feed(e.down, e.at)
			clk.track(e.code, dl, ok)
			clk.rearm()
		case when := <-clk.c:
			// real firing time → kernel clock
			evNow := clk.lastEvent.Add(when.Sub(clk.lastReal))
			for code, det := range detectors {
				dl, ok := det.Expire(evNow)
				clk.track(code, dl, ok)
			}
			clk.rearm()
		}
	}
}

// detectors returns gesture detectors by the device mapping's codes; codes without
// a button (ButtonUnknown) are skipped and logged.
func (m *Manager) detectors(path string) map[uint16]*gestureDetector {
	detectors := make(map[uint16]*gestureDetector)
	for code, btn := range m.mappings[path] {
		if btn == ButtonUnknown {
			m.logf("input: %s: code %d has no button (ButtonUnknown); skipped", path, code)
			continue
		}
		b := btn
		detectors[code] = &gestureDetector{
			long:   m.long,
			double: m.double,
			emit: func(g Gesture, at time.Time) {
				m.notify(Press{Button: b, Gesture: g, At: at})
			},
		}
	}
	return detectors
}

// readEdges reads the device's records and sends button presses/releases
// from detectors to edges; a read or parse error goes to readErr. detectors
// is only read.
func readEdges(ctx context.Context, dev io.Reader, size int, detectors map[uint16]*gestureDetector,
	edges chan<- keyEdge, readErr chan<- error) {
	buf := make([]byte, size)
	for {
		// ReadFull assembles a record from partial Reads by itself.
		if _, err := io.ReadFull(dev, buf); err != nil {
			readErr <- err
			return
		}
		e, ok, err := keyEdgeOf(buf, detectors)
		if err != nil {
			readErr <- err
			return
		}
		if !ok {
			continue
		}
		select {
		case edges <- e:
		case <-ctx.Done():
			return
		}
	}
}

// keyEdgeOf parses a record; ok=false means it is not a button of the device.
func keyEdgeOf(buf []byte, detectors map[uint16]*gestureDetector) (keyEdge, bool, error) {
	ev, err := parseEvent(buf)
	if err != nil {
		return keyEdge{}, false, err
	}
	if ev.Type != evKey {
		return keyEdge{}, false, nil // EV_SYN, EV_ABS, EV_MSC are not buttons
	}
	down, ok := keyValue(ev.Value)
	if !ok {
		return keyEdge{}, false, nil // autorepeat (value=2) and garbage
	}
	if _, ok := detectors[ev.Code]; !ok {
		return keyEdge{}, false, nil // a code not in this device's mapping
	}
	return keyEdge{code: ev.Code, down: down, at: ev.Time}, true, nil
}

// gestureClock is the timer of the nearest deadline of one device's detectors.
//
// evdev timestamps are the kernel's monotonic clock, while timers run on real time.
// lastEvent/lastReal tie the two clocks together: real deadline =
// handling of the last event + (deadline − its timestamp).
type gestureClock struct {
	timer     *time.Timer
	c         <-chan time.Time // nil means the timer is not armed
	deadlines map[uint16]time.Time

	lastEvent, lastReal time.Time
}

// track remembers the deadline of detector code (ok) or forgets it.
func (k *gestureClock) track(code uint16, dl time.Time, ok bool) {
	if ok {
		k.deadlines[code] = dl
	} else {
		delete(k.deadlines, code)
	}
}

// rearm arms the timer for the nearest deadline or stops it if there are none.
func (k *gestureClock) rearm() {
	var nearest time.Time
	for _, dl := range k.deadlines {
		if nearest.IsZero() || dl.Before(nearest) {
			nearest = dl
		}
	}
	if nearest.IsZero() || k.lastReal.IsZero() {
		k.stop()
		return
	}
	delay := nearest.Sub(k.lastEvent) - time.Since(k.lastReal)
	if delay < 0 {
		delay = 0
	}
	k.set(delay)
}

func (k *gestureClock) stop() {
	if k.timer != nil {
		drainStop(k.timer)
		k.c = nil
	}
}

func (k *gestureClock) set(delay time.Duration) {
	if k.timer == nil {
		k.timer = time.NewTimer(delay)
		k.c = k.timer.C
		return
	}
	drainStop(k.timer)
	k.timer.Reset(delay)
	k.c = k.timer.C
}

// drainStop stops the timer and drains one that already fired.
func drainStop(t *time.Timer) {
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
}
