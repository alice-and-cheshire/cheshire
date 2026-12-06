package hub

import (
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/hub/inventory"
)

// fakeDevices — an HA snapshot taken at `at`.
type fakeDevices struct {
	noDevices
	at time.Time
}

func (f fakeDevices) Text() string             { return "Кухня: Лампа (light.lamp, on)" }
func (f fakeDevices) Status() (time.Time, int) { return f.at, 1 }

// main builds the HA snapshot (internal/hub/inventory), and the hub reads it through a port: the
// list goes into the prompt, and the UI overview counts HA as connected while the snapshot is no
// older than two periods.
func TestDevicesPort(t *testing.T) {
	if haFreshFor != 2*inventory.Period {
		t.Fatalf("HA freshness %v, two snapshot periods: %v", haFreshFor, 2*inventory.Period)
	}
	for _, c := range []struct {
		age  time.Duration
		want bool
	}{{10 * time.Second, true}, {2 * time.Minute, false}} {
		h := newTestHubWith(discardLog(), Config{}, Deps{Stations: testRegistry(t), Devices: fakeDevices{at: time.Now().Add(-c.age)}})
		b := h.overview().Hub
		if b.InventoryAt == nil || b.InventoryEntities != 1 || b.HAConnected != c.want {
			t.Fatalf("snapshot %v ago: %+v", c.age, b)
		}
		if h.turn.inv.Text() == "" {
			t.Fatal("the device list did not reach the hub")
		}
	}
	h := newTestHub(discardLog(), Config{}, testRegistry(t))
	if b := h.overview().Hub; b.InventoryAt != nil || b.HAConnected || h.turn.inv.Text() != "" || h.turn.inv.Known("light.lamp") {
		t.Fatalf("without HA: %+v", b)
	}
}
