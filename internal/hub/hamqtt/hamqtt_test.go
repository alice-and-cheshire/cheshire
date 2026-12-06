package hamqtt

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

const testDevice = "R00000000TEST1"

func discardLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

type fakeHub struct {
	mu        sync.Mutex
	sent      []*stationv1.Command
	cancelled []string
	alarms    []string // "stop:0", "snooze:10"
	dnd       []string
	notes     []string
}

func (f *fakeHub) Notify(id string, n Notification) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notes = append(f.notes, id+"|"+n.Text+"|"+strconv.FormatBool(n.Chime)+"|"+strconv.FormatBool(n.ExpectReply))
}

func (f *fakeHub) SetDND(_ string, on bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dnd = append(f.dnd, "set:"+strconv.FormatBool(on))
	return nil
}

func (f *fakeHub) RestoreDND(node string, on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dnd = append(f.dnd, "restore:"+node+":"+strconv.FormatBool(on))
}

func (f *fakeHub) AlarmControl(_ string, snooze bool, minutes int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	action := "stop"
	if snooze {
		action = "snooze"
	}
	f.alarms = append(f.alarms, action+":"+strconv.Itoa(minutes))
	return nil
}

func (f *fakeHub) DeviceByNode(node string) (string, bool) {
	return testDevice, node == NodeID(testDevice)
}

func (f *fakeHub) Send(_ string, dn *stationv1.Downlink) error {
	f.mu.Lock()
	f.sent = append(f.sent, dn.GetCommand())
	f.mu.Unlock()
	return nil
}

func (f *fakeHub) CancelKind(_, kind string) {
	f.mu.Lock()
	f.cancelled = append(f.cancelled, kind)
	f.mu.Unlock()
}

func (f *fakeHub) Online() []string { return []string{testDevice} }

type published struct {
	topic   string
	retain  bool
	payload string
}

type fakeBroker struct {
	mu        sync.Mutex
	connected bool
	pubs      []published
	subs      []string
}

func (b *fakeBroker) Publish(topic string, retain bool, payload any) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	var p string
	switch v := payload.(type) {
	case string:
		p = v
	case []byte:
		p = string(v)
	}
	b.pubs = append(b.pubs, published{topic, retain, p})
	return nil
}

func (b *fakeBroker) Subscribe(topic string, _ func(string, []byte)) error {
	b.mu.Lock()
	b.subs = append(b.subs, topic)
	b.mu.Unlock()
	return nil
}

func (b *fakeBroker) Connected() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.connected
}

func (b *fakeBroker) find(suffix string) []published {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []published
	for _, p := range b.pubs {
		if strings.HasSuffix(p.topic, suffix) {
			out = append(out, p)
		}
	}
	return out
}

func newTestClient(t *testing.T) (*Client, *fakeHub, *fakeBroker) {
	t.Helper()
	hub := &fakeHub{}
	b := &fakeBroker{connected: true}
	c := newClient(Hub{Stations: hub, Controls: hub}, discardLog(), nil)
	c.broker = b
	go c.publisher()
	t.Cleanup(func() { close(c.out) })
	return c, hub, b
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting: %s", what)
}

func TestCommands(t *testing.T) {
	c, hub, _ := newTestClient(t)
	node := NodeID(testDevice)
	for _, m := range []struct{ topic, payload string }{
		{"cheshire/" + node + "/volume/set", "140"},
		{"cheshire/" + node + "/volume/set", "-3"},
		{"cheshire/" + node + "/volume/set", "35.0"},
		{"cheshire/" + node + "/volume/set", "loud"},
		{"cheshire/" + node + "/mute/set", "mute"},
		{"cheshire/" + node + "/stop", "PRESS"},
		{"cheshire/" + node + "/cancel/alarms", "PRESS"},
		{"cheshire/" + node + "/cancel/bogus", "PRESS"},
		{"cheshire/unknown/stop", "PRESS"},
	} {
		c.handleCommand(m.topic, []byte(m.payload))
	}
	var levels []uint32
	var muted, stopped int
	for _, cmd := range hub.sent {
		switch k := cmd.Kind.(type) {
		case *stationv1.Command_Volume:
			levels = append(levels, k.Volume.GetLevel())
		case *stationv1.Command_SetMute:
			if k.SetMute.Muted {
				muted++
			}
		case *stationv1.Command_Stop:
			if k.Stop.StreamId == 0 {
				stopped++
			}
		}
	}
	if len(levels) != 3 || levels[0] != 100 || levels[1] != 0 || levels[2] != 35 {
		t.Fatalf("volume %v: clamp 0..100", levels)
	}
	if muted != 1 || stopped != 1 {
		t.Fatalf("mute %d stop %d", muted, stopped)
	}
	if len(hub.cancelled) != 1 || hub.cancelled[0] != "alarm" {
		t.Fatalf("cancel %v", hub.cancelled)
	}
}

func TestCancelButtonsFindSchedules(t *testing.T) {
	for button, kind := range map[string]string{"timers": "timer", "alarms": "alarm", "reminders": "reminder"} {
		if cancelButtonKind[button] != kind {
			t.Errorf("%s → %q, want %q", button, cancelButtonKind[button], kind)
		}
	}
}

// The microphone command does not publish the state itself: the station reports it.
func TestMuteStateComesFromStation(t *testing.T) {
	c, _, b := newTestClient(t)
	c.handleCommand("cheshire/"+NodeID(testDevice)+"/mute/set", []byte("mute"))
	time.Sleep(20 * time.Millisecond)
	if len(b.find("/mute")) != 0 {
		t.Fatal("optimistic microphone state")
	}
	c.Volume(testDevice, 40, true)
	waitFor(t, "mute from the station", func() bool { return len(b.find("/mute")) == 1 })
	if p := b.find("/mute")[0]; p.payload != "mute" || !p.retain {
		t.Fatalf("mute: %+v", p)
	}
	// The same volume from telemetry does not rewrite the retained value every 30 s.
	c.Telemetry(testDevice, &stationv1.Telemetry{SystemUptime: nil})
	c.Volume(testDevice, 40, true)
	time.Sleep(20 * time.Millisecond)
	if len(b.find("/volume")) != 1 {
		t.Fatalf("retained repeated: %v", b.find("/volume"))
	}
}

func TestDiscoveryPayload(t *testing.T) {
	c, _, b := newTestClient(t)
	c.Announce(testDevice, DeviceInfo{Name: "Спальня", Firmware: "20261129-1", Platform: "yandexmini", Room: "bedroom"})
	waitFor(t, "discovery", func() bool { return len(b.find("/config")) == 1 })
	p := b.find("/config")[0]
	if p.topic != "homeassistant/device/"+NodeID(testDevice)+"/config" || !p.retain {
		t.Fatalf("topic %+v", p)
	}
	var payload struct {
		Dev  map[string]any            `json:"dev"`
		Cmps map[string]map[string]any `json:"cmps"`
	}
	if err := json.Unmarshal([]byte(p.payload), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Dev["name"] != "Спальня" || payload.Dev["sw"] != "20261129-1" || payload.Dev["mdl"] != "Yandex Station Mini" {
		t.Fatalf("device %v", payload.Dev)
	}
	for _, cmp := range []string{"volume", "mute", "stop", "rssi", "buttons", "schedules", "cancel_alarms"} {
		if payload.Cmps[cmp] == nil {
			t.Fatalf("no component %s", cmp)
		}
	}
	waitFor(t, "online", func() bool { return len(b.find("/availability")) == 1 })
}

// A reconnect: subscriptions, devices and retained values are repeated; otherwise the broker would
// never see what came while there was no connection.
func TestReconnectReplaysRetained(t *testing.T) {
	c, _, b := newTestClient(t)
	b.mu.Lock()
	b.connected = false
	b.mu.Unlock()
	c.Announce(testDevice, DeviceInfo{Name: "Спальня", Firmware: "fw", Platform: "cucumber"})
	c.Volume(testDevice, 30, false)
	time.Sleep(20 * time.Millisecond)
	if len(b.find("")) != 0 {
		t.Fatal("published without a connection")
	}
	b.mu.Lock()
	b.connected = true
	b.mu.Unlock()
	c.onConnect()
	waitFor(t, "repeat", func() bool {
		return len(b.find("/volume")) == 1 && len(b.find("/availability")) == 1 && len(b.find("/config")) == 2 // station and hub
	})
	if len(b.subs) != len(subscriptions) {
		t.Fatalf("subscriptions %v", b.subs)
	}
}

// The broker is down at start: the client exists at once, nothing blocks, publications are dropped.
func TestStartWithBrokerDown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan *Client, 1)
	go func() {
		done <- Start(ctx, Config{Broker: "tcp://127.0.0.1:1"}, Hub{Stations: &fakeHub{}, Controls: &fakeHub{}}, discardLog(), nil)
	}()
	var c *Client
	select {
	case c = <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Start waits for the broker")
	}
	if c == nil || c.Connected() {
		t.Fatalf("client %v", c)
	}
	for range queueLen * 2 {
		c.Volume(testDevice, 10, false) // dedupe: one goes into the queue
		c.Button(testDevice, "action", "press")
	}
	if Start(ctx, Config{}, Hub{Stations: &fakeHub{}, Controls: &fakeHub{}}, discardLog(), nil) != nil {
		t.Fatal("an empty broker is not nil")
	}
}

func TestNilClientIsNoop(t *testing.T) {
	var c *Client
	c.Announce(testDevice, DeviceInfo{Name: "a", Firmware: "b", Platform: "c"})
	c.Offline(testDevice)
	c.Telemetry(testDevice, &stationv1.Telemetry{})
	c.Volume(testDevice, 1, false)
	c.Button(testDevice, "a", "b")
	c.Schedules(testDevice, nil)
	c.ScheduleFired(testDevice, "timer", "")
	if c.Connected() {
		t.Fatal("nil is connected")
	}
}

func TestAlarmButtonsAndRinging(t *testing.T) {
	c, hub, b := newTestClient(t)
	node := NodeID(testDevice)
	c.handleCommand("cheshire/"+node+"/alarm/stop", []byte("PRESS"))
	c.handleCommand("cheshire/"+node+"/alarm/snooze", []byte("10"))
	c.handleCommand("cheshire/"+node+"/alarm/snooze", []byte("PRESS"))
	hub.mu.Lock()
	got := strings.Join(hub.alarms, ",")
	hub.mu.Unlock()
	if got != "stop:0,snooze:10,snooze:0" {
		t.Fatalf("ring commands: %s", got)
	}

	c.Ringing(testDevice, []Ring{{ID: "a1", Kind: "alarm", Label: "работа", Since: time.Unix(0, 0)}})
	waitFor(t, "ringing", func() bool { p := b.find("/ringing"); return len(p) == 1 && p[0].payload == "ON" && p[0].retain })
	attrs := b.find("/ringing_attrs")
	if len(attrs) != 1 || !strings.Contains(attrs[0].payload, `"label":"работа"`) {
		t.Fatalf("attributes: %+v", attrs)
	}
	c.Ringing(testDevice, nil)
	waitFor(t, "not ringing", func() bool { p := b.find("/ringing"); return len(p) == 2 && p[1].payload == "OFF" })
}

func TestDNDSwitch(t *testing.T) {
	c, hub, b := newTestClient(t)
	node := NodeID(testDevice)
	c.handleCommand("cheshire/"+node+"/dnd/set", []byte("ON"))
	c.handleCommand("cheshire/"+node+"/dnd", []byte("OFF")) // retained after a restart
	hub.mu.Lock()
	got := strings.Join(hub.dnd, ",")
	hub.mu.Unlock()
	if got != "set:true,restore:"+node+":false" {
		t.Fatalf("commands: %s", got)
	}
	c.DND(testDevice, true)
	waitFor(t, "state", func() bool { p := b.find("/dnd"); return len(p) == 1 && p[0].payload == "ON" && p[0].retain })
}

func TestNotify(t *testing.T) {
	c, hub, b := newTestClient(t)
	node := NodeID(testDevice)
	c.handleCommand("cheshire/"+node+"/notify", []byte("Звонят в дверь"))
	c.handleCommand("cheshire/hub/notify", []byte(`{"title":"Стирка","message":"Машинка достирала","expect_reply":true}`))
	c.handleCommand("cheshire/hub/notify", []byte(`{"message":"тихо","chime":false}`))
	c.handleCommand("cheshire/hub/notify", []byte("  "))
	hub.mu.Lock()
	got := strings.Join(hub.notes, ";")
	hub.mu.Unlock()
	want := testDevice + "|Звонят в дверь|true|false;|Стирка. Машинка достирала|true|true;|тихо|false|false"
	if got != want {
		t.Fatalf("notifications:\n%s\n%s", got, want)
	}

	c.Announce(testDevice, DeviceInfo{Name: "Спальня", Room: "bedroom"})
	c.onConnect()
	waitFor(t, "hub device", func() bool { return len(b.find("homeassistant/device/cheshire_hub/config")) > 0 })
	hubCfg := b.find("homeassistant/device/cheshire_hub/config")[0].payload
	if !strings.Contains(hubCfg, `"default_entity_id":"notify.cheshire_all"`) || !strings.Contains(hubCfg, `"command_topic":"cheshire/hub/notify"`) {
		t.Fatalf("hub device: %s", hubCfg)
	}
	dev := b.find("homeassistant/device/" + node + "/config")
	if len(dev) == 0 || !strings.Contains(dev[0].payload, `"default_entity_id":"notify.cheshire_bedroom"`) {
		t.Fatalf("station notify: %v", dev)
	}
}
