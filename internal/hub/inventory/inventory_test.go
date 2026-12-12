// inventory_test.go — a prompt device line: aliases from HA are visible to the agent («включи
// ночник» without guessing the entity_id).
package inventory

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/hass"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestDeviceLineAliases(t *testing.T) {
	d := hass.Device{
		EntityID:     "light.floor_lamp",
		FriendlyName: "Торшер",
		State:        "on",
		Aliases:      []string{"ночник", "лампа"},
	}
	line, ok := deviceLine(d)
	if !ok {
		t.Fatal("the device did not get into the list")
	}
	// «Торшер [ночник, лампа] (light.floor_lamp, on)»: the name + aliases together, so the model
	// links «ночник» and the entity_id in one place
	for _, want := range []string{"Торшер", "ночник", "лампа", "light.floor_lamp", "on"} {
		if !strings.Contains(line, want) {
			t.Fatalf("line %q has no %q", line, want)
		}
	}
}

// A snapshot from an HA without the WS registry (an old HA): the list has no rooms but works;
// unavailable and service entities do not get into it.
func TestInventoryRefresh(t *testing.T) {
	var fail atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/states" || fail.Load() {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`[
			{"entity_id":"light.lamp","state":"on","attributes":{"friendly_name":"Лампа"}},
			{"entity_id":"light.dead","state":"unavailable","attributes":{}},
			{"entity_id":"automation.x","state":"on","attributes":{}},
			{"entity_id":"sensor.t","state":"21","attributes":{"device_class":"temperature","friendly_name":"Термометр"}}]`))
	}))
	defer srv.Close()
	home := &hass.Client{URL: srv.URL, Token: "t", HTTP: srv.Client()}
	var outcomes []bool
	inv := &Inventory{home: home, log: slog.New(slog.NewTextHandler(io.Discard, nil)), observe: func(ctx context.Context) (context.Context, func(bool)) {
		return ctx, func(ok bool) { outcomes = append(outcomes, ok) }
	}}
	inv.refresh(context.Background())
	text := inv.Text()
	if !strings.Contains(text, "Лампа (light.lamp, on)") || !strings.Contains(text, "Термометр (sensor.t)") ||
		strings.Contains(text, "dead") || strings.Contains(text, "automation") {
		t.Fatalf("list: %q", text)
	}
	at, n := inv.Status()
	if at.IsZero() || n != 2 {
		t.Fatalf("status %v %d", at, n)
	}
	// Problem reports scrub every entity, also those the prompt leaves out.
	v := inv.Vocabulary()
	if len(v.Entities) != 4 || v.Entities[0].ID != "light.lamp" || fmt.Sprint(v.Entities[0].Names) != "[Лампа]" ||
		len(v.Entities[2].Names) != 0 {
		t.Fatalf("vocabulary %+v", v)
	}
	fail.Store(true)
	inv.refresh(context.Background())
	if inv.Text() != text || len(outcomes) != 2 || !outcomes[0] || outcomes[1] {
		t.Fatalf("a failed HA wiped the list or the outcome was not recorded: %v", outcomes)
	}
	if inv.Known("light.lamp") {
		t.Fatal("HA did not confirm exposure, yet the entity counts as known")
	}
}

// Without HA there is no snapshot, and an empty snapshot answers empty; with HA, Start takes one at
// once, and Observer writes an ha.inventory span and the snapshot's outcome.
func TestInventoryStart(t *testing.T) {
	var none *Inventory
	if inv := New(nil, nil, nil); inv != nil {
		t.Fatal("snapshot without HA")
	}
	none.Start(context.Background())
	none.Refresh()
	if at, n := none.Status(); len(none.Vocabulary().Entities) != 0 || none.Text() != "" || none.Known("light.lamp") || !at.IsZero() || n != 0 {
		t.Fatal("an empty snapshot is not empty")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/states" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`[{"entity_id":"light.lamp","state":"on","attributes":{"friendly_name":"Лампа"}}]`))
	}))
	defer srv.Close()
	spans := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	results := make(chan bool, 4)
	inv := New(&hass.Client{URL: srv.URL, Token: "t", HTTP: srv.Client()}, slog.New(slog.NewTextHandler(io.Discard, nil)),
		Observer(tp.Tracer("test"), func(_ context.Context, ok bool) { results <- ok }))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	inv.Start(ctx)
	if ok := <-results; !ok || !strings.Contains(inv.Text(), "Лампа") {
		t.Fatalf("first snapshot: %v %q", ok, inv.Text())
	}
	if ended := spans.Ended(); len(ended) != 1 || ended[0].Name() != "ha.inventory" {
		t.Fatalf("spans: %v", ended)
	}
}

func TestVocabularyOf(t *testing.T) {
	v := vocabularyOf([]hass.Device{{EntityID: "light.a", FriendlyName: "light.a", Aliases: []string{"ночник"}}},
		map[string]string{"b": "Bathroom", "k": "Кухня", "x": ""})
	if fmt.Sprint(v.Entities) != "[{light.a [ночник]}]" || fmt.Sprint(v.Areas) != "[Bathroom Кухня]" {
		t.Fatalf("%+v", v)
	}
}
