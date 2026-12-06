package telemetry

import (
	"context"
	"sync"
	"time"

	"go.opentelemetry.io/otel/metric"
)

// Ops is the hub's housekeeping: OTA, MQTT, HA, station sessions, announcements.
type Ops struct {
	bundleInfo       metric.Float64ObservableGauge
	updateOffers     metric.Int64Counter
	manifestFailures metric.Int64Counter
	stationLogs      metric.Int64Counter
	mqttConnected    metric.Float64ObservableGauge
	mqttDrops        metric.Int64Counter
	inventory        metric.Int64Counter
	inventoryAge     metric.Float64ObservableGauge
	disconnects      metric.Int64Counter
	sessionDuration  metric.Float64Histogram
	announcements    metric.Int64Counter
	timersFired      metric.Int64Counter

	// mu guards the snapshot for observable gauges: the callback reads it on every scrape.
	mu    sync.Mutex
	state opsState
}

// opsState is what observable gauges read on scrape (under Ops.mu).
type opsState struct {
	bundle        string
	mqttKnown     bool
	mqttConnected bool
	inventoryOK   time.Time
}

func (o *Ops) init(b *builder) {
	o.bundleInfo = b.gauge("ota.bundle.info", "Firmware version in the OTA manifest (value 1)", "")
	o.updateOffers = b.counter("ota.offers", "UpdateAvailable commands sent to stations")
	o.manifestFailures = b.counter("ota.manifest.failures", "Failed fetches of the OTA manifest")
	o.stationLogs = b.counter("station.log.lines", "WARN/ERROR log lines forwarded by stations")
	o.mqttConnected = b.gauge("mqtt.connected", "Whether the hub is connected to the MQTT broker", "")
	o.mqttDrops = b.counter("mqtt.publish.drops", "MQTT publishes dropped: queue full, broker away or stalled")
	o.inventory = b.counter("ha.inventory.refreshes", "Home Assistant device inventory refreshes by outcome")
	o.inventoryAge = b.gauge("ha.inventory.age", "Time since the last successful Home Assistant inventory refresh", "s")
	o.disconnects = b.counter("station.disconnects", "Ended station sessions by reason")
	o.sessionDuration = b.histogram("station.session.duration", "How long a station session lasted", "s",
		10, 60, 300, 1800, 3600, 6*3600, 24*3600, 7*24*3600)
	o.announcements = b.counter("hub.announcements", "Phrases spoken outside a turn, by kind")
	o.timersFired = b.counter("hub.timers.fired", "Timers, alarms and reminders that fired on stations, by kind")
}

func (o *Ops) observables() []metric.Observable {
	return []metric.Observable{o.bundleInfo, o.mqttConnected, o.inventoryAge}
}

func (o *Ops) observe(_ context.Context, obs metric.Observer) error {
	o.mu.Lock()
	st := o.state
	o.mu.Unlock()
	if st.bundle != "" {
		obs.ObserveFloat64(o.bundleInfo, 1, attrs("version", st.bundle))
	}
	if st.mqttKnown {
		obs.ObserveFloat64(o.mqttConnected, boolValue(st.mqttConnected))
	}
	if !st.inventoryOK.IsZero() {
		obs.ObserveFloat64(o.inventoryAge, time.Since(st.inventoryOK).Seconds())
	}
	return nil
}

// SetBundleVersion records the version in the OTA manifest; the previous one leaves /metrics.
func (o *Ops) SetBundleVersion(_ context.Context, version string) {
	o.mu.Lock()
	o.state.bundle = version
	o.mu.Unlock()
}

// AddUpdateOffer: a station was offered an update.
func (o *Ops) AddUpdateOffer(ctx context.Context, station string) {
	o.updateOffers.Add(ctx, 1, attrs("station", station))
}

// AddManifestFailure: the manifest was not fetched or not parsed.
func (o *Ops) AddManifestFailure(ctx context.Context) {
	o.manifestFailures.Add(ctx, 1)
}

// AddStationLogLines counts log lines forwarded by a station; process is the firmware process.
func (o *Ops) AddStationLogLines(ctx context.Context, station, process, level string, n int64) {
	if n <= 0 {
		return
	}
	o.stationLogs.Add(ctx, n, attrs("station", station, "process", orUnknown(process), "level", level))
}

// SetMQTTConnected records the broker connection (gained or lost).
func (o *Ops) SetMQTTConnected(_ context.Context, connected bool) {
	o.mu.Lock()
	o.state.mqttKnown = true
	o.state.mqttConnected = connected
	o.mu.Unlock()
}

// AddMQTTDrop: a publish did not go out: reason queue_full | disconnected | stalled.
func (o *Ops) AddMQTTDrop(ctx context.Context, reason string) {
	o.mqttDrops.Add(ctx, 1, attrs("reason", reason))
}

// RecordInventoryRefresh records whether the HA device snapshot succeeded.
func (o *Ops) RecordInventoryRefresh(ctx context.Context, ok bool) {
	outcome := "error"
	if ok {
		outcome = "ok"
		o.mu.Lock()
		o.state.inventoryOK = time.Now()
		o.mu.Unlock()
	}
	o.inventory.Add(ctx, 1, attrs("outcome", outcome))
}

// RecordSessionEnd: a station session ended: the reason and how long it lived.
func (o *Ops) RecordSessionEnd(ctx context.Context, station, reason string, lived time.Duration) {
	o.disconnects.Add(ctx, 1, attrs("station", station, "reason", reason))
	o.sessionDuration.Record(ctx, lived.Seconds(), attrs("station", station))
}

// AddAnnouncement counts a phrase outside a turn: announce, timer, alarm, reminder, stopwatch.
func (o *Ops) AddAnnouncement(ctx context.Context, station, kind string) {
	o.announcements.Add(ctx, 1, attrs("station", station, "kind", kind))
}

// AddTimerFired: a station schedule fired.
func (o *Ops) AddTimerFired(ctx context.Context, station, kind string) {
	o.timersFired.Add(ctx, 1, attrs("station", station, "kind", orUnknown(kind)))
}

func boolValue(b bool) float64 {
	if b {
		return 1
	}
	return 0
}
