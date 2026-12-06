// uplink_telemetry.go — station telemetry and logs: a snapshot for the UI, 24 hours of history,
// metrics, HA sensors and the ring of forwarded log lines (rings.go).
package hub

import (
	"log/slog"
	"strings"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/hub/uiapi"
)

func (c *stationConn) onTelemetry(tm *stationv1.Telemetry) {
	h, st := c.h, c.sess.st
	h.c.recordTelemetry(st.DeviceID, tm, time.Now())
	if tm.GetSystemUptime() != nil { // new firmware: the volume in telemetry is a measurement
		h.quiet.DND.OnVolume(st.DeviceID, tm.GetVolume())
	}
	h.metrics.Stations().RecordStationTelemetry(c.ctx, st.Name, tm)
	h.c.haFace().Telemetry(st.DeviceID, tm) // station metrics → HA sensors
}

// onLogs — WARN and above from the speaker: on it logs live for minutes, while here everything is
// in one `kubectl logs` next to the turn it belongs to, and in the UI (the Hub.logs ring).
func (c *stationConn) onLogs(b *stationv1.LogBatch) {
	st := c.sess.st
	counts := map[[2]string]int64{}
	for _, l := range b.GetLines() {
		lvl, name := slog.LevelWarn, "WARN"
		if strings.EqualFold(l.GetLevel(), "error") {
			lvl, name = slog.LevelError, "ERROR"
		}
		at := l.GetAt().AsTime()
		c.h.log.Log(c.ctx, lvl, "station: "+l.GetText(), "device", st.DeviceID,
			"process", l.GetProcess(), "at", at.Format(time.RFC3339))
		c.h.logs.add(uiapi.LogLine{At: at.UTC(), DeviceID: st.DeviceID, Station: st.Name,
			Process: l.GetProcess(), Level: name, Text: l.GetText()})
		counts[[2]string{l.GetProcess(), strings.ToLower(name)}]++
	}
	for k, n := range counts {
		c.h.metrics.Ops().AddStationLogLines(c.ctx, st.Name, k[0], k[1], n)
	}
}
