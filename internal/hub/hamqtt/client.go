// Package hamqtt is the hub's face in Home Assistant: every station is an HA device through MQTT
// discovery, and the hub takes commands from HA and passes them to the station's session. The
// station knows nothing about MQTT: all the logic is here, and from the hub the package needs only Hub.
//
// Layout: client.go is the broker connection and the publish queue, discovery.go the device and
// its components, commands.go the commands from HA, state.go the stations' state into topics.
package hamqtt

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/telemetry"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
)

// Hub — what the package needs from the hub: its stations and what HA switches in them.
type Hub struct {
	Stations
	Controls
}

// Stations — the hub's connected stations.
type Stations interface {
	// DeviceByNode — the device_id of an online station by the topic's node id.
	DeviceByNode(node string) (string, bool)
	// Send — a command to a station; an error means it is not connected.
	Send(deviceID string, dn *stationv1.Downlink) error
	// Online — device_ids of connected stations (announcing again after a reconnect).
	Online() []string
}

// Controls — what HA switches and asks of the hub's stations.
type Controls interface {
	// CancelKind — removes all schedules of one kind (timer|alarm|reminder).
	CancelKind(deviceID, kind string)
	// AlarmControl — stops (snooze=false) or snoozes a station's ring; minutes 0 means as stock.
	AlarmControl(deviceID string, snooze bool, minutes int) error
	// SetDND — a station's do-not-disturb switch (from HA).
	SetDND(deviceID string, on bool) error
	// Notify — a notification from HA: speak on a station (deviceID "" — on all). Does not block.
	Notify(deviceID string, n Notification)
	// RestoreDND — the switch's retained state after a hub restart: the station by node id from
	// the registry (it may not be connected yet); a mode set since the start is not overwritten.
	RestoreDND(node string, on bool)
}

// Config — the broker; an empty Broker means MQTT is off.
type Config struct {
	Broker, Username, Password string
}

// queueLen — publications in the queue: minutes of station telemetry and events.
const queueLen = 256

// publishTimeout — the broker does not hold one publication longer than this.
const publishTimeout = 5 * time.Second

var errStalled = errors.New("hamqtt: broker did not acknowledge in time")

// Client — the broker connection and publishing the stations' devices.
type Client struct {
	log     *slog.Logger
	hub     Hub
	metrics *telemetry.Metrics
	broker  broker

	mu       sync.Mutex
	devices  map[string]device // device_id → what was announced
	retained map[string]string // retained topic → last value: repeated after a reconnect

	// out — the publish queue: the station loop calls into it, and Publish blocks for tens of
	// seconds when the broker is alive but stuck. The loop must not wait: while it stands, the hub
	// does not hear the station.
	out chan message
}

type device DeviceInfo

type message struct {
	topic   string
	retain  bool
	payload any
}

// broker — what the client talks to the broker with (paho); an interface for the tests.
type broker interface {
	Publish(topic string, retain bool, payload any) error
	Subscribe(topic string, handler func(topic string, payload []byte)) error
	Connected() bool
}

// Start connects to the broker in the background and keeps the connection. A broker that was down
// at start used to turn off the HA face until the next pod restart: paho's AutoReconnect only works
// after the first successful connection. Now ConnectRetry retries the first one too, and the hub
// gets the client at once; while there is no connection, publications are dropped (retained ones
// repeat on connect). An empty Broker gives nil (MQTT off).
func Start(ctx context.Context, cfg Config, hub Hub, log *slog.Logger, metrics *telemetry.Metrics) *Client {
	if cfg.Broker == "" {
		return nil
	}
	c := newClient(hub, log, metrics)
	p := &pahoBroker{log: log}
	opts := pahomqtt.NewClientOptions().
		AddBroker(cfg.Broker).
		SetClientID("cheshire-hub").
		SetAutoReconnect(true).
		SetConnectRetry(true).
		SetConnectRetryInterval(10*time.Second).
		SetMaxReconnectInterval(30*time.Second).
		SetConnectTimeout(10*time.Second).
		// A command for a stuck station must not hold up the commands for the others.
		SetOrderMatters(false).
		SetWill("cheshire/hub/status", "offline", 0, true).
		SetOnConnectHandler(func(pc pahomqtt.Client) {
			pc.Publish("cheshire/hub/status", 0, true, "online")
			c.log.Info("MQTT: connected", "broker", cfg.Broker)
			c.metrics.Ops().SetMQTTConnected(context.Background(), true)
			c.onConnect()
		}).
		SetConnectionLostHandler(func(_ pahomqtt.Client, err error) {
			c.log.Warn("MQTT: connection lost", "err", err)
			c.metrics.Ops().SetMQTTConnected(context.Background(), false)
		})
	if cfg.Username != "" {
		opts.SetUsername(cfg.Username)
		opts.SetPassword(cfg.Password)
	}
	p.client = pahomqtt.NewClient(opts)
	c.broker = p
	c.metrics.Ops().SetMQTTConnected(ctx, false)
	go c.publisher()
	p.client.Connect() // with ConnectRetry we do not wait: the token completes only once connected
	go func() {
		<-ctx.Done()
		p.client.Disconnect(250)
	}()
	return c
}

func newClient(hub Hub, log *slog.Logger, metrics *telemetry.Metrics) *Client {
	return &Client{
		log: log, hub: hub, metrics: metrics,
		devices: map[string]device{}, retained: map[string]string{},
		out: make(chan message, queueLen),
	}
}

// Connected — there is a connection to the broker (UI).
func (c *Client) Connected() bool {
	return c != nil && c.broker != nil && c.broker.Connected()
}

// publisher — the only writer to the broker; the order of publications is kept.
func (c *Client) publisher() {
	for msg := range c.out {
		if !c.broker.Connected() {
			c.metrics.Ops().AddMQTTDrop(context.Background(), "disconnected")
			continue
		}
		if err := c.broker.Publish(msg.topic, msg.retain, msg.payload); err != nil {
			c.metrics.Ops().AddMQTTDrop(context.Background(), "stalled")
			c.log.Warn("MQTT: publish failed", "topic", msg.topic, "err", err)
		}
	}
}

func (c *Client) enqueue(msg message) {
	select {
	case c.out <- msg:
	default:
		c.metrics.Ops().AddMQTTDrop(context.Background(), "queue_full")
		c.log.Warn("MQTT: queue full, publish dropped", "topic", msg.topic)
	}
}

// subscriptions — the topics of commands from HA (commands.go).
var subscriptions = []string{
	"cheshire/+/volume/set", "cheshire/+/stop", "cheshire/+/cancel/+", "cheshire/+/mute/set", "cheshire/+/alarm/+",
	"cheshire/+/dnd/set",
	"cheshire/+/notify", // + matches both stations and hub (speak on all)
	// Our own retained state: the broker hands it over on subscribe, and after a restart the hub
	// remembers where do-not-disturb was on.
	"cheshire/+/dnd",
}

// onConnect — (re)connecting to the broker: subscribing to commands and announcing again. Retained
// values stay with the broker, but HA clears everything on its own restart and waits for them
// again, and what came while there was no connection the broker never saw at all.
func (c *Client) onConnect() {
	for _, topic := range subscriptions {
		if err := c.broker.Subscribe(topic, c.handleCommand); err != nil {
			c.log.Warn("MQTT: subscription", "topic", topic, "err", err)
		}
	}
	c.publishHubDevice()
	for _, id := range c.hub.Online() {
		c.publishDevice(id)
	}
	c.mu.Lock()
	replay := make([]message, 0, len(c.retained))
	for topic, v := range c.retained {
		replay = append(replay, message{topic: topic, retain: true, payload: v})
	}
	c.mu.Unlock()
	for _, m := range replay {
		c.enqueue(m)
	}
}

// pahoBroker — broker over paho.
type pahoBroker struct {
	log    *slog.Logger
	client pahomqtt.Client
}

func (p *pahoBroker) Publish(topic string, retain bool, payload any) error {
	tok := p.client.Publish(topic, 0, retain, payload)
	if !tok.WaitTimeout(publishTimeout) {
		return errStalled
	}
	return tok.Error()
}

func (p *pahoBroker) Subscribe(topic string, handler func(string, []byte)) error {
	tok := p.client.Subscribe(topic, 0, func(_ pahomqtt.Client, m pahomqtt.Message) { handler(m.Topic(), m.Payload()) })
	if !tok.WaitTimeout(publishTimeout) {
		return errStalled
	}
	return tok.Error()
}

func (p *pahoBroker) Connected() bool { return p.client.IsConnectionOpen() }
