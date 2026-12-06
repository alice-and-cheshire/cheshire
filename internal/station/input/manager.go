package input

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"
)

// Default gesture thresholds. The device reopen parameters are in
// device.go.
const (
	DefaultLongPressThreshold = 600 * time.Millisecond
	DefaultDoublePressWindow  = 300 * time.Millisecond
)

// Manager watches a set of evdev devices: opens them, reads EV_KEY
// events and recognises gestures by the DeviceMap mapping.
//
// The OnPress callback is called from the device read goroutines: for one button
// events come in order, between different devices the order is not
// guaranteed; the callback must not block for long, since it stops
// reading of its button.
type Manager struct {
	mappings  DeviceMap
	open      func(path string) (io.ReadCloser, error)
	eventSize int // 0 = auto by GOARCH
	long      time.Duration
	double    time.Duration
	logf      func(format string, args ...any)

	mu      sync.Mutex
	onPress func(Press)
	running bool

	wg sync.WaitGroup
}

// NewManager creates a Manager from the device mapping (the mapping is copied,
// changing the source after creation has no effect). nil options are ignored.
func NewManager(mappings DeviceMap, opts ...Option) *Manager {
	cfg := mconfig{
		long:   DefaultLongPressThreshold,
		double: DefaultDoublePressWindow,
		logf:   func(string, ...any) {},
		open: func(path string) (io.ReadCloser, error) {
			return os.Open(path)
		},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	cp := make(DeviceMap, len(mappings))
	for path, codes := range mappings {
		cc := make(map[uint16]Button, len(codes))
		for k, v := range codes {
			cc[k] = v
		}
		cp[path] = cc
	}
	return &Manager{
		mappings:  cp,
		open:      cfg.open,
		eventSize: cfg.eventSize,
		long:      cfg.long,
		double:    cfg.double,
		logf:      cfg.logf,
	}
}

// OnPress registers the gesture callback. Better call it before Start.
func (m *Manager) OnPress(fn func(Press)) {
	m.mu.Lock()
	m.onPress = fn
	m.mu.Unlock()
}

// notify hands a Press to the callback, if one is registered.
func (m *Manager) notify(p Press) {
	m.mu.Lock()
	fn := m.onPress
	m.mu.Unlock()
	if fn != nil {
		fn(p)
	}
}

// Start starts reading all devices of the DeviceMap and returns
// right away without waiting for them to open. Missing and dropped
// devices are reopened with exponential backoff: the speaker may
// return EACCES until it has root rights, a device may appear later. Stopping
// means cancelling ctx. A second Start is an error.
func (m *Manager) Start(ctx context.Context) error {
	size := m.eventSize
	if size == 0 {
		size = defaultEventSize()
	}
	if size != eventSize32 && size != eventSize64 {
		return fmt.Errorf("input: invalid input_event record size %d bytes (16 or 24)", size)
	}
	m.mu.Lock()
	if m.running {
		m.mu.Unlock()
		return errors.New("input: Manager already started")
	}
	m.running = true
	m.mu.Unlock()

	for path := range m.mappings {
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			m.runDevice(ctx, path, size)
		}()
	}
	return nil
}
