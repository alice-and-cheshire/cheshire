package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/agent/stationtools"
	"github.com/alice-and-cheshire/cheshire/internal/auth"
	"github.com/alice-and-cheshire/cheshire/internal/store/storetest"
	"github.com/alice-and-cheshire/cheshire/internal/turnlog"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace/noop"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"google.golang.org/adk/v2/model"
)

type recordingSink struct {
	mu    sync.Mutex
	turns []turnlog.Turn
}

func (r *recordingSink) Emit(_ context.Context, t turnlog.Turn) {
	r.mu.Lock()
	r.turns = append(r.turns, t)
	r.mu.Unlock()
}

func (r *recordingSink) all() []turnlog.Turn {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]turnlog.Turn(nil), r.turns...)
}

func journalEnv(t *testing.T, stt func() (string, int), m *scriptModel) (*replyEnv, *recordingSink, *tracetest.InMemoryExporter) {
	t.Helper()
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, stt), tts.url, m)
	sink := &recordingSink{}
	exp := tracetest.NewInMemoryExporter()
	env.h.turn.spans.tp = sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	env.h.setTurnJournal(sink, nil)
	return env, sink, exp
}

// A turn is a journal record (in memory and OTLP) and a trace: a turn span with children stt, agent, tts.
func TestTurnIsJournaledAndTraced(t *testing.T) {
	env, sink, exp := journalEnv(t, func() (string, int) { return "Алиса, включи свет.", 0 }, &scriptModel{reply: answering("Включила.")})
	if err := env.cl.Event(&stationv1.Event{Kind: &stationv1.Event_Wake{Wake: &stationv1.WakeDetected{
		TurnId: 3, StreamId: 3, WakeWord: "alisa", DirectionDeg: 120}}}); err != nil {
		t.Fatal(err)
	}
	if err := env.cl.AudioFrame(&stationv1.AudioFrame{StreamId: 3, Data: []byte{1, 2, 3}}); err != nil {
		t.Fatal(err)
	}
	if err := env.cl.Event(&stationv1.Event{Kind: &stationv1.Event_SpeechEnded{SpeechEnded: &stationv1.SpeechEnded{
		TurnId: 3, Reason: stationv1.EndReason_END_REASON_SILENCE, Detector: "neural_vad"}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "turn record", func() bool { return len(sink.all()) == 1 })
	rec := sink.all()[0]
	if rec.Route != "llm" || rec.Outcome != "ok" || rec.Text != "включи свет." || rec.STTText != "Алиса, включи свет." ||
		rec.STTBackend != "whisper" || rec.Start != "wake" || rec.WakeWord != "alisa" || rec.DoaDeg == nil ||
		rec.EndDetector != "neural_vad" || rec.Answer != "Включила." || !rec.HasAudio || rec.Station != "Спальня" {
		t.Fatalf("record: %+v", rec)
	}
	if rec.Timing.TotalMS <= 0 || rec.Timing.FirstAudioMS <= 0 || rec.Timing.FirstAudioMS > rec.Timing.TotalMS {
		t.Fatalf("timings: %+v", rec.Timing)
	}
	got, _ := env.h.turn.turns.memory.Get(context.Background(), rec.ID)
	if got == nil || !env.h.turn.turns.memory.HasAudio(rec.ID) {
		t.Fatal("the turn is not in the ring or has no recording")
	}

	spans := exp.GetSpans()
	var turn tracetest.SpanStub
	for _, s := range spans {
		if s.Name == "turn" {
			turn = s
		}
	}
	if !turn.SpanContext.IsValid() || rec.TraceID != turn.SpanContext.TraceID().String() {
		t.Fatalf("turn span %v, the record's trace_id %s", turn.Name, rec.TraceID)
	}
	children := map[string]bool{}
	for _, s := range spans {
		if s.Parent.SpanID() == turn.SpanContext.SpanID() {
			children[s.Name] = true
		}
	}
	for _, want := range []string{"stt", "agent", "tts"} {
		if !children[want] {
			t.Fatalf("the turn span has no %s: %v", want, children)
		}
	}
	// Langfuse: the trace name is the route; no texts without OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT.
	ta := map[string]string{}
	for _, kv := range turn.Attributes {
		ta[string(kv.Key)] = kv.Value.Emit()
	}
	if ta["langfuse.trace.name"] != "llm" || ta["cheshire.private"] != "false" || ta["langfuse.observation.input"] != "" {
		t.Fatalf("turn span attributes: %v", ta)
	}
	if ov := env.h.overview(); ov.Stations[0].LastTurn == nil || ov.Stations[0].LastTurn.ID != rec.ID {
		t.Fatalf("last turn in the overview: %+v", ov.Stations[0].LastTurn)
	}
}

// Local RNNT: the speaker recognised it itself and sent no frames upstream. Before, such a turn was
// thrown away (rx.frames == 0) and did not reach the journal.
func TestLocalRNNTTurnWithoutAudio(t *testing.T) {
	var whisper atomic.Int32
	env, sink, _ := journalEnv(t, func() (string, int) { whisper.Add(1); return "not used", 0 }, &scriptModel{reply: answering("Включила.")})
	if err := env.cl.Event(&stationv1.Event{Kind: &stationv1.Event_Wake{Wake: &stationv1.WakeDetected{TurnId: 1, StreamId: 1}}}); err != nil {
		t.Fatal(err)
	}
	if err := env.cl.Event(&stationv1.Event{Kind: &stationv1.Event_SpeechEnded{SpeechEnded: &stationv1.SpeechEnded{
		TurnId: 1, Reason: stationv1.EndReason_END_REASON_SILENCE, Transcript: "Алиса, включи свет."}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "answer", env.station.hasLast)
	waitFor(t, "record", func() bool { return len(sink.all()) == 1 })
	rec := sink.all()[0]
	if rec.STTBackend != "rnnt" || rec.Text != "включи свет." || rec.HasAudio || whisper.Load() != 0 {
		t.Fatalf("RNNT turn: %+v, whisper %d", rec, whisper.Load())
	}
}

// A cancelled turn: the reason is in the record, and the station's "last turn" stays as it was.
func TestCancelledTurnKeepsReason(t *testing.T) {
	first := make(chan struct{})
	m := &scriptModel{reply: func(ctx context.Context, n int) (*model.LLMResponse, error) {
		if n == 1 {
			close(first)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return say("Второй."), nil
	}}
	env, sink, _ := journalEnv(t, func() (string, int) { return "Алиса, вопрос", 0 }, m)
	env.speakTurn(t, 1)
	<-first
	if err := env.cl.Event(&stationv1.Event{Kind: &stationv1.Event_Wake{Wake: &stationv1.WakeDetected{TurnId: 2, StreamId: 2, BargeIn: true}}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "record of the cancelled turn", func() bool { return len(sink.all()) >= 1 })
	rec := sink.all()[0]
	if rec.Outcome != "cancelled" || rec.CancelReason != "barge_in" || rec.Route != "cancelled" {
		t.Fatalf("cancelled: %+v", rec)
	}
	if ov := env.h.overview(); ov.Stations[0].LastTurn != nil {
		t.Fatalf("the cancelled turn became the last one: %+v", ov.Stations[0].LastTurn)
	}
}

// A live test on 2026-11-29: «Яндекс, сколько времени?» went to the model together with «Яндекс,».
func TestYandexWakeTakesTimeRoute(t *testing.T) {
	m := &scriptModel{reply: answering("не должно прозвучать")}
	env, sink, _ := journalEnv(t, func() (string, int) { return "Яндекс, сколько времени?", 0 }, m)
	if err := env.cl.Event(&stationv1.Event{Kind: &stationv1.Event_Wake{Wake: &stationv1.WakeDetected{TurnId: 1, StreamId: 1, WakeWord: "yandex"}}}); err != nil {
		t.Fatal(err)
	}
	if err := env.cl.AudioFrame(&stationv1.AudioFrame{StreamId: 1, Data: []byte{1}}); err != nil {
		t.Fatal(err)
	}
	env.endSpeech(t, 1)
	waitFor(t, "record", func() bool { return len(sink.all()) == 1 })
	if rec := sink.all()[0]; rec.Route != "time" || rec.Text != "сколько времени?" || rec.WakeWord != "yandex" || m.said() != nil {
		t.Fatalf("turn: %+v, model %v", rec, m.said())
	}
}

// The agent's tool calls are in the turn record, and the agent's spans are under the turn's agent span.
func TestTurnRecordsToolCallsAndAgentSpans(t *testing.T) {
	var ran atomic.Int32
	ctl := &stationtools.TimerCommander{Send: func(context.Context, *stationv1.Command) error {
		ran.Add(1)
		return nil
	}}
	timerTool, err := ctl.Tool()
	if err != nil {
		t.Fatal(err)
	}
	m := &scriptModel{reply: func(_ context.Context, n int) (*model.LLMResponse, error) {
		if n == 1 {
			return callTool("timer", map[string]any{"action": "set", "seconds": 60}), nil
		}
		return say("Поставила."), nil
	}}
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return "Алиса, таймер на минуту", 0 }), tts.url, m, timerTool)
	sink := &recordingSink{}
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	env.h.turn.spans.tp = tp
	otel.SetTracerProvider(tp) // the agent takes the global provider
	t.Cleanup(func() { otel.SetTracerProvider(noop.NewTracerProvider()) })
	env.h.setTurnJournal(sink, nil)

	env.speakTurn(t, 1)
	waitFor(t, "record", func() bool { return len(sink.all()) == 1 })
	rec := sink.all()[0]
	if len(rec.Tools) != 1 || rec.Tools[0].Name != "timer" || len(rec.Tools[0].Args) == 0 || ran.Load() != 1 {
		t.Fatalf("tools: %+v", rec.Tools)
	}
	var agentSpan tracetest.SpanStub
	for _, s := range exp.GetSpans() {
		if s.Name == "agent" {
			agentSpan = s
		}
	}
	under := 0
	for _, s := range exp.GetSpans() {
		if s.Parent.SpanID() == agentSpan.SpanContext.SpanID() && s.SpanContext.TraceID() == agentSpan.SpanContext.TraceID() {
			under++
		}
	}
	if !agentSpan.SpanContext.IsValid() || under == 0 {
		t.Fatalf("agent spans not under the turn span: %d", under)
	}
}

// The turn goes into the database journal, and the UI reads it from there: both the list and the
// record, even when the memory ring has already forgotten it (a hub restart).
func TestTurnIsSavedToDatabase(t *testing.T) {
	env, sink, _ := journalEnv(t, func() (string, int) { return "Алиса, включи свет.", 0 }, &scriptModel{reply: answering("Включила.")})
	db := storetest.SQLite(t).Turns()
	env.h.setTurnJournal(sink, db)
	env.speakTurn(t, 1)
	waitFor(t, "turn record", func() bool { return len(sink.all()) == 1 })
	env.h.turn.turns.writes.Wait()
	rec := sink.all()[0]
	got, err := db.Get(context.Background(), rec.ID)
	if err != nil || got == nil || got.Text != "включи свет." || got.Answer != "Включила." || got.TraceID != rec.TraceID {
		t.Fatalf("in the database: %+v %v", got, err)
	}

	// A turn from the hub's previous life: only in the database, neither in the ring nor with sound.
	at := time.Now().Add(-time.Hour)
	old := turnlog.Turn{ID: turnlog.NewID(at), At: at.UTC(), DeviceID: testDevice, Route: "time", Outcome: "ok",
		Text: "который час", SpeakerID: "p1", HasAudio: true}
	if _, err := db.Put(context.Background(), old); err != nil {
		t.Fatal(err)
	}
	ui := auth.Open(env.h.uiHandler())
	var list struct {
		Turns []turnlog.Summary `json:"turns"`
		Store string            `json:"store"`
	}
	if err := json.Unmarshal(uiGet(t, ui, "/ui/api/turns").Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Store != "database" || len(list.Turns) != 2 || list.Turns[0].ID != rec.ID || !list.Turns[0].HasAudio ||
		list.Turns[1].ID != old.ID || list.Turns[1].HasAudio {
		t.Fatalf("list from the database: %+v", list)
	}
	if err := json.Unmarshal(uiGet(t, ui, "/ui/api/turns?speaker_id=p1").Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Turns) != 1 || list.Turns[0].ID != old.ID {
		t.Fatalf("filter by person: %+v", list)
	}
	var full turnlog.Turn
	if r := uiGet(t, ui, "/ui/api/turns/"+old.ID); r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &full) != nil ||
		full.ID != old.ID || full.HasAudio || full.Text != "который час" {
		t.Fatalf("turn from the database: %d %+v", r.Code, full)
	}
	if r := uiGet(t, ui, "/ui/api/turns/"+old.ID+"/audio"); r.Code != http.StatusNotFound {
		t.Fatalf("audio of an old turn: %d", r.Code)
	}
	if ov := env.h.overview(); ov.Hub.TurnStore != "database" {
		t.Fatalf("turn_store: %q", ov.Hub.TurnStore)
	}
}

// Texts in the trace are on, but the turn is personal (a request to remember): the turn span's
// input and output are «[личное]», and no span of the trace carries what was said.
func TestPrivateTurnTraceCarriesNoText(t *testing.T) {
	env, sink, exp := journalEnv(t, func() (string, int) { return "Алиса, запомни, что я люблю чай.", 0 },
		&scriptModel{reply: answering("Запомнила.")})
	env.h.turn.cfg.TraceContent = true
	env.speakTurn(t, 1)
	waitFor(t, "turn record", func() bool { return len(sink.all()) == 1 })
	if rec := sink.all()[0]; !rec.Private {
		t.Fatalf("the turn is not personal: %+v", rec)
	}
	found := false
	for _, s := range exp.GetSpans() {
		for _, kv := range s.Attributes {
			v := kv.Value.Emit()
			if strings.Contains(v, "чай") || strings.Contains(v, "Запомнила") {
				t.Fatalf("%s.%s: %q", s.Name, kv.Key, v)
			}
			if s.Name == "turn" && kv.Key == "langfuse.observation.input" {
				found = v == "[личное]"
			}
		}
	}
	if !found {
		t.Fatal("the turn span has no «[личное]» input")
	}
}
