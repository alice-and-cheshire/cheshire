// status.go — what the UI shows about music: the accounts and each bundle's pump.
package music

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// streamStats — a bundle pump's counters for the UI (Prometheus is separate, in telemetry).
type streamStats struct {
	running                 atomic.Bool
	sent, dropped, restarts atomic.Int64
	// lastAudio — when Soloist last gave sound (UnixNano): a personal bundle without sound is shut
	// down (bundles.go).
	lastAudio atomic.Int64

	mu      sync.Mutex
	playing string
}

func (st *streamStats) setPlaying(track string) {
	st.mu.Lock()
	st.playing = track
	st.mu.Unlock()
}

func (s *Spotify) stats(key bundleKey) *streamStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.streams[key]
	if st == nil {
		st = &streamStats{}
		s.streams[key] = st
	}
	return st
}

// Status — the snapshot for /ui/api/overview.
type Status struct {
	Configured bool
	Linked     bool
	// UpdatedAt — when the default account's token was updated.
	UpdatedAt time.Time
	Accounts  int
	Streams   []StreamStatus
}

// StreamStatus — one bundle's pump. DeviceID is the station (for a personal bundle, the one it
// plays into, or empty). Playing is the last track from Soloist's log ("Artist" — "Track"): we do
// not ask the Web API for it, the overview is polled every 5 s.
type StreamStatus struct {
	DeviceID      string
	AccountID     string
	Device        string // the Connect device name
	Personal      bool
	Running       bool
	Playing       string
	FramesSent    int64
	FramesDropped int64
	Restarts      int64
}

// Status — a snapshot; a nil manager means music is not configured. Station bundles come in registry
// order, personal ones after them, by name.
func (s *Spotify) Status() Status {
	if s == nil {
		return Status{}
	}
	out := Status{Configured: true, Linked: s.accounts.Linked(), Accounts: len(s.accounts.List())}
	if def, ok := s.accounts.Default(); ok {
		out.UpdatedAt = def.UpdatedAt
	}
	order := map[string]int{}
	for i, st := range s.stations.List() {
		order[st.DeviceID] = i
	}
	rows, routes := s.streamRows(order)
	for _, r := range rows {
		// Bundles of the previous default account and of unlinked accounts are no longer ours.
		if acc, ok := s.accounts.Get(r.key.account); !r.stats.running.Load() && (!ok || acc.Default == r.key.personal()) {
			continue
		}
		out.Streams = append(out.Streams, s.streamStatus(r, routes))
	}
	slices.SortFunc(out.Streams, func(a, b StreamStatus) int { return compareStreams(order, a, b) })
	return out
}

// streamRow — a bundle and its counters.
type streamRow struct {
	key   bundleKey
	stats *streamStats
}

// streamRows — the bundles of the registry's stations (order) and the personal ones, and where the
// personal accounts play; under music's lock.
func (s *Spotify) streamRows(order map[string]int) ([]streamRow, map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var rows []streamRow
	for key, st := range s.streams {
		if _, known := order[key.station]; key.personal() || known {
			rows = append(rows, streamRow{key, st})
		}
	}
	routes := make(map[string]string, len(s.routes))
	for k, v := range s.routes {
		routes[k] = v
	}
	return rows, routes
}

// streamStatus — a snapshot of one bundle; a personal one's station is where it plays (routes).
func (s *Spotify) streamStatus(r streamRow, routes map[string]string) StreamStatus {
	r.stats.mu.Lock()
	playing := r.stats.playing
	r.stats.mu.Unlock()
	station := r.key.station
	if r.key.personal() {
		station = routes[r.key.account]
	}
	return StreamStatus{
		DeviceID: station, AccountID: r.key.account, Device: s.bundleName(r.key), Personal: r.key.personal(),
		Running: r.stats.running.Load(), Playing: playing,
		FramesSent: r.stats.sent.Load(), FramesDropped: r.stats.dropped.Load(), Restarts: r.stats.restarts.Load(),
	}
}

// compareStreams — station bundles in registry order, personal ones after them, then by name.
func compareStreams(order map[string]int, a, b StreamStatus) int {
	if a.Personal != b.Personal {
		if a.Personal {
			return 1
		}
		return -1
	}
	if !a.Personal {
		if d := order[a.DeviceID] - order[b.DeviceID]; d != 0 {
			return d
		}
	}
	return strings.Compare(a.Device+a.AccountID, b.Device+b.AccountID)
}
