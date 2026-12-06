// telemetry.go: a report on the speaker's health every 30 s and right after each
// (re)connection to the hub: otherwise after a disconnect the hub would know nothing for half a minute.
// The report bypasses the uplink queue: there is no point in resending a stale snapshot.
package main

import (
	"context"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/station/sysinfo"
)

const (
	telemetryEvery = 30 * time.Second
	socTempPath    = "/sys/class/thermal/thermal_zone0/temp"
	dataPartition  = "/data"
)

// telemetryProcesses are the firmware processes in the report; two with the same name mean a double
// start, so each process gets its own line.
var telemetryProcesses = []string{"cheshired", "cheshire-audiod", "cheshire-logrotated"}

// counters are the cumulative counters of other parts; nil means there is no counter.
type counters struct {
	hubReconnects  func() uint32
	audiodRestarts func() uint32
	logsDropped    func() uint64
}

// runTelemetry reports on a timer and on request (telemetryNow).
func (d *daemon) runTelemetry(ctx context.Context) {
	t := time.NewTicker(telemetryEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-d.telemetryNow:
		}
		d.reportTelemetry()
	}
}

// requestTelemetry asks for an out-of-turn report (a fresh session). Does not block: two requests
// in a row give one report.
func (d *daemon) requestTelemetry() {
	select {
	case d.telemetryNow <- struct{}{}:
	default:
	}
}

// reportTelemetry collects a snapshot and sends it if the hub is connected.
func (d *daemon) reportTelemetry() {
	s := d.currentSession()
	if s == nil || !s.Connected() {
		return
	}
	tm := d.collectTelemetry()
	if s.Telemetry(tm) == nil {
		d.mu.Lock()
		d.falseWakes -= min(d.falseWakes, tm.FalseWakes) // those in the report are not counted twice
		d.mu.Unlock()
	}
}

func (d *daemon) collectTelemetry() *stationv1.Telemetry {
	sys := d.sys
	now := d.now()
	wifi := sys.WiFi("")
	tm := &stationv1.Telemetry{
		WifiRssiDbm:       wifi.RSSIDbm,
		WifiRxMbps:        wifi.RxMbps,
		WifiTxMbps:        wifi.TxMbps,
		WifiTxRetries:     wifi.TxRetries,
		WifiTxFailed:      wifi.TxFailed,
		SocTempC:          sys.TempC(socTempPath),
		CpuLoad:           sys.LoadAvg1(),
		MemAvailableBytes: sys.MemAvailable(),
		// uptime is cheshired's lifetime (its restart shows in it), system_uptime is the speaker's.
		Uptime:        durationpb.New(now.Sub(d.startedAt)),
		SystemUptime:  durationpb.New(sys.Uptime()),
		Audio:         d.freshAudioStats(now),
		Models:        d.models(),
		UplinkDropped: d.up.Dropped(),
		UpdateState:   d.updateState(),
	}
	if d.lightSensor != "" {
		// 0 in a dark room is a real measurement: present tells the hub to trust it.
		if v, ok := sys.Float(d.lightSensor); ok {
			tm.IlluminanceLux, tm.IlluminanceRaw, tm.IlluminancePresent = float32(v), float32(v), true
		}
	}
	if free, total, ok := sys.Disk(dataPartition); ok {
		tm.DataFreeBytes, tm.DataTotalBytes = free, total
	}
	cpu, procs := d.sampler.Sample()
	tm.CpuPercent = cpu
	for _, p := range procs {
		tm.Processes = append(tm.Processes, &stationv1.ProcessStats{
			Name: p.Name, RssBytes: p.RSSBytes, CpuPercent: p.CPUPercent,
			Uptime: durationpb.New(p.Uptime), Threads: p.Threads,
		})
	}
	if c := d.counters.hubReconnects; c != nil {
		tm.HubReconnects = c()
	} else if r, ok := d.currentSession().(interface{ Reconnects() uint32 }); ok {
		tm.HubReconnects = r.Reconnects()
	}
	if c := d.counters.audiodRestarts; c != nil {
		tm.AudiodRestarts = c()
	}
	if c := d.counters.logsDropped; c != nil {
		tm.LogsDropped = c()
	}
	d.mu.Lock()
	tm.Muted = d.sm.Muted()
	tm.Volume = d.volume
	tm.FalseWakes = d.falseWakes
	d.mu.Unlock()
	return tm
}

// newSampler computes CPU percentages over the report interval.
func newSampler(sys *sysinfo.Reader) *sysinfo.Sampler {
	return sysinfo.NewSampler(sys, telemetryProcesses...)
}
