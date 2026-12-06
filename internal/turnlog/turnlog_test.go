package turnlog

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestNewIDSortsByTime(t *testing.T) {
	base := time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC)
	var ids []string
	for i := range 50 {
		id := NewID(base.Add(time.Duration(i) * time.Millisecond))
		if len(id) != 26 || strings.ContainsAny(id, "ILOU") {
			t.Fatalf("not a ULID: %q", id)
		}
		ids = append(ids, id)
	}
	if !sort.StringsAreSorted(ids) {
		t.Fatalf("ids do not sort by time: %v", ids)
	}
	if a, b := NewID(base), NewID(base); a == b {
		t.Fatal("two equal ids in one millisecond")
	}
}

func TestTruncate(t *testing.T) {
	if got := Truncate("привет", 5); got != "пр…" {
		t.Fatalf("%q", got)
	}
	if got := Truncate("ok", 5); got != "ok" {
		t.Fatalf("%q", got)
	}
}

func turnAt(i int, device, route, text string) Turn {
	at := time.Date(2026, 11, 29, 14, 0, 0, i, time.UTC)
	return Turn{ID: NewID(at), At: at, DeviceID: device, Route: route, Text: text, Outcome: "ok"}
}

func TestMemoryRing(t *testing.T) {
	m := NewMemory()
	for i := range MemoryTurns + 10 {
		m.Add(turnAt(i, "A", "llm", "question"), []byte{byte(i)})
	}
	all, _ := m.List(context.Background(), Query{})
	if len(all) != MemoryTurns || all[0].At.Nanosecond() != MemoryTurns+9 {
		t.Fatalf("ring: %d, first %v", len(all), all[0].At)
	}
	withAudio := 0
	for _, tr := range all {
		if tr.HasAudio {
			withAudio++
		}
	}
	if withAudio != MemoryAudio {
		t.Fatalf("%d records with audio", withAudio)
	}
	if _, ok := m.Audio(all[len(all)-1].ID); ok {
		t.Fatal("old record not evicted")
	}
	if got, _ := m.Get(context.Background(), all[0].ID); got == nil || !got.HasAudio {
		t.Fatal("Get")
	}
	if got, _ := m.Get(context.Background(), "nope"); got != nil {
		t.Fatal("non-existent turn")
	}
}

// before is strictly earlier, in nanoseconds: the page cursor does not repeat the page's last turn.
func TestMemoryFilters(t *testing.T) {
	m := NewMemory()
	m.Add(turnAt(1, "A", "llm", "Какая погода"), nil)
	m.Add(turnAt(2, "B", "time", "который час"), nil)
	m.Add(turnAt(3, "A", "llm", "включи свет"), nil)
	ctx := context.Background()
	check := func(q Query, want int) {
		t.Helper()
		got, _ := m.List(ctx, q)
		if len(got) != want {
			t.Fatalf("%+v: %d, want %d", q, len(got), want)
		}
	}
	check(Query{DeviceID: "A"}, 2)
	check(Query{Route: "time"}, 1)
	check(Query{Q: "ПОГОДА"}, 1)
	check(Query{Limit: 1}, 1)
	check(Query{Before: time.Date(2026, 11, 29, 14, 0, 0, 3, time.UTC)}, 2)
}

// fakeClickHouse is ClickHouse HTTP: it checks that input came as parameters and returns rows.
func fakeClickHouse(t *testing.T, rows []Turn, seen *[]*http.Request, bodies *[]string) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		*seen = append(*seen, r)
		*bodies = append(*bodies, string(body))
		mu.Unlock()
		if r.Header.Get("X-ClickHouse-User") != "cheshire" || r.Header.Get("X-ClickHouse-Key") != "pw" {
			http.Error(w, "auth", http.StatusUnauthorized)
			return
		}
		for _, t := range rows {
			b, _ := json.Marshal(t)
			row, _ := json.Marshal(map[string]string{"Body": string(b)})
			_, _ = w.Write(append(row, '\n'))
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestClickHouseEachStreamsTable(t *testing.T) {
	var seen []*http.Request
	var bodies []string
	rows := []Turn{turnAt(1, "A", "llm", "x"), turnAt(2, "A", "llm", "y")}
	srv := fakeClickHouse(t, rows, &seen, &bodies)
	ch := NewClickHouse(srv.URL+"/", "cheshire", "pw")
	var got []Turn
	st, err := ch.Each(context.Background(), func(tr Turn) error { got = append(got, tr); return nil })
	if err != nil || st.Rows != 2 || st.Skipped != 0 || len(got) != 2 || got[0].Text != "x" {
		t.Fatalf("each %+v %v %v", st, got, err)
	}
	if bodies[0] != "SELECT Body FROM otel.cheshire_turns ORDER BY Timestamp FORMAT JSONEachRow" {
		t.Fatalf("query: %s", bodies[0])
	}
	ch.Table = "otel.x; DROP TABLE y"
	if _, err := ch.Each(context.Background(), func(Turn) error { return nil }); err == nil || len(seen) != 1 {
		t.Fatal("table name with SQL went into the query")
	}
	bad := NewClickHouse(srv.URL, "cheshire", "wrong")
	if _, err := bad.Each(context.Background(), func(Turn) error { return nil }); err == nil {
		t.Fatal("401 without an error")
	}
	if NewClickHouse("", "", "") != nil {
		t.Fatal("empty URL is not nil")
	}
}

type captureExporter struct {
	mu   sync.Mutex
	recs []sdklog.Record
}

func (c *captureExporter) Export(_ context.Context, recs []sdklog.Record) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, r := range recs {
		c.recs = append(c.recs, r.Clone())
	}
	return nil
}
func (c *captureExporter) Shutdown(context.Context) error   { return nil }
func (c *captureExporter) ForceFlush(context.Context) error { return nil }

func TestEmitterWritesTurnRecord(t *testing.T) {
	exp := &captureExporter{}
	lp := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(exp)))
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(tracetest.NewInMemoryExporter()))
	ctx, span := tp.Tracer("t").Start(context.Background(), "turn")
	turn := turnAt(1, "A", "llm", "погода")
	turn.Station = "Спальня"
	NewEmitter(lp).Emit(ctx, turn)
	span.End()
	if len(exp.recs) != 1 {
		t.Fatalf("%d records", len(exp.recs))
	}
	r := exp.recs[0]
	if r.EventName() != EventName || r.InstrumentationScope().Name != Scope || !r.Timestamp().Equal(turn.At) {
		t.Fatalf("record %s %s %v", r.EventName(), r.InstrumentationScope().Name, r.Timestamp())
	}
	if r.TraceID() != span.SpanContext().TraceID() {
		t.Fatal("trace_id is not the turn span's")
	}
	var body Turn
	if err := json.Unmarshal([]byte(r.Body().AsString()), &body); err != nil || body.ID != turn.ID {
		t.Fatalf("body %v %v", body, err)
	}
	attrs := map[string]string{}
	r.WalkAttributes(func(kv attribute.KeyValue) bool {
		attrs[string(kv.Key)] = kv.Value.AsString()
		return true
	})
	if attrs["cheshire.turn.id"] != turn.ID || attrs["cheshire.station"] != "Спальня" || attrs["cheshire.route"] != "llm" {
		t.Fatalf("attributes %v", attrs)
	}
}
