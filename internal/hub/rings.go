// rings.go — what the hub keeps about stations for the UI in rings: log lines of all stations and
// each one's telemetry history. The records are the same ones the UI gets (internal/hub/uiapi).
package hub

import (
	"sync"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/hub/uiapi"
)

// stationLogsKeep — lines in the ring: a failing speaker sends dozens a minute, and the UI needs an
// hour or two. GET /ui/api/logs returns as many.
const stationLogsKeep = uiapi.LogsKeep

// logRing — the latest lines of all stations.
type logRing struct {
	mu    sync.Mutex
	lines []uiapi.LogLine
	next  int
	full  bool
}

func (r *logRing) add(l uiapi.LogLine) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lines == nil {
		r.lines = make([]uiapi.LogLine, stationLogsKeep)
	}
	r.lines[r.next] = l
	r.next = (r.next + 1) % stationLogsKeep
	if r.next == 0 {
		r.full = true
	}
}

// newest — up to limit lines, newest first; an empty device means all, minError means ERROR only.
func (r *logRing) newest(limit int, device string, minError bool) []uiapi.LogLine {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := r.next
	if r.full {
		n = stationLogsKeep
	}
	out := []uiapi.LogLine{}
	for i := 0; i < n && len(out) < limit; i++ {
		l := r.lines[(r.next-1-i+stationLogsKeep)%stationLogsKeep]
		if device != "" && l.DeviceID != device || minError && l.Level != "ERROR" {
			continue
		}
		out = append(out, l)
	}
	return out
}

// historyKeep — a day: one point per station report (~30 s) is 2880, with a margin for frequent reports.
const (
	historyKeep = 4096
	historySpan = 24 * time.Hour
)

// historyRing — one station's history; under core.mu.
type historyRing struct {
	points []uiapi.HistoryPoint
}

func (r *historyRing) add(p uiapi.HistoryPoint) {
	r.points = append(r.points, p)
	cut := 0
	for cut < len(r.points) && (len(r.points)-cut > historyKeep || p.At.Sub(r.points[cut].At) > historySpan) {
		cut++
	}
	if cut > 0 {
		r.points = append([]uiapi.HistoryPoint(nil), r.points[cut:]...)
	}
}
