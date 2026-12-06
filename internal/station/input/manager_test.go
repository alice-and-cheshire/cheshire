package input

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"sync"
	"testing"
	"time"
)

// byteDev returns prepared bytes and closes with EOF: "the device
// was unplugged".
type byteDev struct{ data []byte }

func (d *byteDev) Read(p []byte) (int, error) {
	if len(d.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p, d.data)
	d.data = d.data[n:]
	return n, nil
}

func (d *byteDev) Close() error { return nil }

// holdDev returns prepared bytes and keeps the device open (Read
// blocks until Close): a gesture that needs a timer (press after the double window,
// long after the threshold) must not get lost because of EOF.
type holdDev struct {
	data   []byte
	closed chan struct{}
	once   sync.Once
}

func newHoldDev(data []byte) *holdDev {
	return &holdDev{data: data, closed: make(chan struct{})}
}

func (d *holdDev) Read(p []byte) (int, error) {
	if len(d.data) > 0 {
		n := copy(p, d.data)
		d.data = d.data[n:]
		return n, nil
	}
	<-d.closed
	return 0, io.EOF
}

func (d *holdDev) Close() error {
	d.once.Do(func() { close(d.closed) })
	return nil
}

// openScript is an openDev factory for tests: it hands out devices
// or open errors in turn (to check backoff).
type openScript struct {
	mu    sync.Mutex
	steps []any // io.ReadCloser | error
	calls int
}

func (s *openScript) open(path string) (io.ReadCloser, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.calls >= len(s.steps) {
		return nil, fmt.Errorf("openScript: script exhausted (open #%d)", s.calls+1)
	}
	step := s.steps[s.calls]
	s.calls++
	switch v := step.(type) {
	case io.ReadCloser:
		return v, nil
	case error:
		return nil, v
	default:
		return nil, fmt.Errorf("openScript: unknown step %T", step)
	}
}

func (s *openScript) opened() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// Records are assembled little-endian, as on the speaker (arm) and on the dev machine
// (darwin/arm64); the parser reads natively.

func ev16(sec, usec int64, typ, code uint16, value int32) []byte {
	b := make([]byte, eventSize32)
	binary.LittleEndian.PutUint32(b[0:4], uint32(int32(sec)))
	binary.LittleEndian.PutUint32(b[4:8], uint32(int32(usec)))
	binary.LittleEndian.PutUint16(b[8:10], typ)
	binary.LittleEndian.PutUint16(b[10:12], code)
	binary.LittleEndian.PutUint32(b[12:16], uint32(value))
	return b
}

func ev24(sec, usec int64, typ, code uint16, value int32) []byte {
	b := make([]byte, eventSize64)
	binary.LittleEndian.PutUint64(b[0:8], uint64(sec))
	binary.LittleEndian.PutUint64(b[8:16], uint64(usec))
	binary.LittleEndian.PutUint16(b[16:18], typ)
	binary.LittleEndian.PutUint16(b[18:20], code)
	binary.LittleEndian.PutUint32(b[20:24], uint32(value))
	return b
}

func joinEvents(evs ...[]byte) []byte { return bytes.Join(evs, nil) }

// newTestManager returns a Manager on a fake factory, with short thresholds and
// an automatic stop at the end of the test.
func newTestManager(t *testing.T, script *openScript, mappings DeviceMap, opts ...Option) (*Manager, context.Context) {
	t.Helper()
	base := []Option{
		withOpenDev(script.open),
		WithLongPressThreshold(120 * ms),
		WithDoublePressWindow(40 * ms),
		WithLogger(func(format string, args ...any) { t.Logf(format, args...) }),
	}
	m := NewManager(mappings, append(base, opts...)...)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		m.wg.Wait()
	})
	return m, ctx
}

// expectPresses waits for exactly want events (order matters) and checks that
// no extra ones arrive.
func expectPresses(t *testing.T, ch <-chan Press, want ...Press) {
	t.Helper()
	var got []Press
	for len(got) < len(want) {
		select {
		case p := <-ch:
			got = append(got, p)
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for events: have %+v, expected %+v", got, want)
		}
	}
	time.Sleep(120 * ms) // a window in which extra ones could arrive
	select {
	case p := <-ch:
		t.Errorf("extra event: %+v", p)
	default:
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("event #%d: %+v, expected %+v", i, got[i], want[i])
		}
	}
}

func mustStart(t *testing.T, m *Manager, ctx context.Context) {
	t.Helper()
	if err := m.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
}

// A short press of the microphone button in 16-byte records; autorepeat,
// EV_SYN and other codes between the press and the release are ignored.
func TestManagerPress16(t *testing.T) {
	script := &openScript{}
	script.steps = []any{newHoldDev(joinEvents(
		ev16(5000, 0, evKey, KeyMicMute, keyPress),
		ev16(5000, 5000, evKey, KeyMicMute, keyRepeat), // autorepeat: skipped
		ev16(5000, 6000, evSyn, 0, 0),                  // EV_SYN: skipped
		ev16(5000, 7000, evKey, 7777, keyPress),        // other code: skipped
		ev16(5000, 10000, evKey, KeyMicMute, keyRelease),
	))}
	ch := make(chan Press, 8)
	m, ctx := newTestManager(t, script, DeviceMap{
		"/dev/input/event2": {KeyMicMute: ButtonMute, KeyMute: ButtonMute},
	}, WithEventSize(eventSize32))
	m.OnPress(func(p Press) { ch <- p })
	mustStart(t, m, ctx)
	expectPresses(t, ch, Press{Button: ButtonMute, Gesture: GesturePress, At: time.Unix(5000, 10000000)})
	if script.opened() != 1 {
		t.Errorf("%d opens, want 1 (no reopens)", script.opened())
	}
}

// The same with 24-byte records (64-bit layout).
func TestManagerPress24(t *testing.T) {
	script := &openScript{}
	script.steps = []any{newHoldDev(joinEvents(
		ev24(1234567890, 500000, evKey, KeyVolumeUp, keyPress),
		ev24(1234567890, 530000, evKey, KeyVolumeUp, keyRelease),
	))}
	ch := make(chan Press, 8)
	m, ctx := newTestManager(t, script, DeviceMap{
		"/dev/input/event1": {KeyVolumeUp: ButtonVolumeUp},
	}, WithEventSize(eventSize64))
	m.OnPress(func(p Press) { ch <- p })
	mustStart(t, m, ctx)
	expectPresses(t, ch, Press{Button: ButtonVolumeUp, Gesture: GesturePress, At: time.Unix(1234567890, 530000000)})
}

// Long press: one event (only the press), long comes from the threshold
// timer, At is the moment of the press + the threshold.
func TestManagerLong(t *testing.T) {
	script := &openScript{}
	script.steps = []any{newHoldDev(ev16(5000, 0, evKey, KeyMute, keyPress))}
	ch := make(chan Press, 8)
	m, ctx := newTestManager(t, script, DeviceMap{
		"/dev/input/event2": {KeyMute: ButtonMute},
	}, WithEventSize(eventSize32))
	m.OnPress(func(p Press) { ch <- p })
	mustStart(t, m, ctx)
	expectPresses(t, ch, Press{Button: ButtonMute, Gesture: GestureLong, At: time.Unix(5000, 120000000)})
}

// Double press through the Manager: double completes on the release of the second tap.
func TestManagerDouble(t *testing.T) {
	script := &openScript{}
	script.steps = []any{newHoldDev(joinEvents(
		ev16(5000, 0, evKey, KeyMute, keyPress),
		ev16(5000, 10000, evKey, KeyMute, keyRelease),
		ev16(5000, 20000, evKey, KeyMute, keyPress),
		ev16(5000, 30000, evKey, KeyMute, keyRelease),
	))}
	ch := make(chan Press, 8)
	m, ctx := newTestManager(t, script, DeviceMap{
		"/dev/input/event2": {KeyMute: ButtonMute},
	}, WithEventSize(eventSize32))
	m.OnPress(func(p Press) { ch <- p })
	mustStart(t, m, ctx)
	expectPresses(t, ch, Press{Button: ButtonMute, Gesture: GestureDouble, At: time.Unix(5000, 30000000)})
}

// A placeholder button: codes with ButtonUnknown get no detector, while the touch
// sensor keeps working.
func TestManagerUnknownButtonSkipped(t *testing.T) {
	script := &openScript{}
	script.steps = []any{newHoldDev(joinEvents(
		ev16(5000, 0, evKey, 4242, keyPress), // ButtonUnknown: skipped
		ev16(5000, 1000, evKey, 4242, keyRelease),
		ev16(5000, 10000, evKey, BtnTouch, keyPress),
		ev16(5000, 20000, evKey, BtnTouch, keyRelease),
	))}
	ch := make(chan Press, 8)
	m, ctx := newTestManager(t, script, DeviceMap{
		"/dev/input/event3": {BtnTouch: ButtonTouch, 4242: ButtonUnknown},
	}, WithEventSize(eventSize32))
	m.OnPress(func(p Press) { ch <- p })
	mustStart(t, m, ctx)
	expectPresses(t, ch, Press{Button: ButtonTouch, Gesture: GesturePress, At: time.Unix(5000, 20000000)})
}

// A missing and a dropped device: the first attempt is EACCES (the speaker
// before root rights), the device with double events then drops with EOF,
// and the Manager reopens it with backoff; events keep coming.
func TestManagerReopenWithBackoff(t *testing.T) {
	d1 := &byteDev{data: joinEvents( // double completes by itself, no timer
		ev16(1, 0, evKey, KeyMute, keyPress),
		ev16(1, 10000, evKey, KeyMute, keyRelease),
		ev16(1, 20000, evKey, KeyMute, keyPress),
		ev16(1, 30000, evKey, KeyMute, keyRelease),
	)} // → EOF, "the device was unplugged"
	d2 := newHoldDev(joinEvents( // after the reopen
		ev16(2, 0, evKey, KeyMute, keyPress),
		ev16(2, 10000, evKey, KeyMute, keyRelease), // press, by the window timer
	))
	script := &openScript{}
	script.steps = []any{
		os.ErrPermission, // EACCES before root rights
		d1,
		d2,
	}
	ch := make(chan Press, 8)
	m, ctx := newTestManager(t, script, DeviceMap{
		"/dev/input/event2": {KeyMute: ButtonMute},
	}, WithEventSize(eventSize32))
	m.OnPress(func(p Press) { ch <- p })
	mustStart(t, m, ctx)
	expectPresses(t, ch,
		Press{Button: ButtonMute, Gesture: GestureDouble, At: time.Unix(1, 30000000)},
		Press{Button: ButtonMute, Gesture: GesturePress, At: time.Unix(2, 10000000)},
	)
	// three opens: EACCES, d1 (failed with EOF), d2
	if n := script.opened(); n != 3 {
		t.Errorf("%d opens, want 3", n)
	}
}

// A wrong record size and a second Start are Start errors.
func TestManagerStartErrors(t *testing.T) {
	m := NewManager(DeviceMap{"/dev/input/event2": {KeyMute: ButtonMute}}, WithEventSize(12))
	if err := m.Start(context.Background()); err == nil {
		t.Fatal("Start with a 12-byte size must fail")
	}

	m2 := NewManager(DeviceMap{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := m2.Start(ctx); err != nil {
		t.Fatalf("Start with an empty mapping: %v", err)
	}
	if err := m2.Start(ctx); err == nil {
		t.Fatal("a second Start must fail")
	}
}
