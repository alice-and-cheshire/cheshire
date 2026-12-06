package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"iter"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/hass"
	"google.golang.org/genai"

	"google.golang.org/adk/v2/model"
)

// fakeModel is a model that returns the given increments in parts and one
// final answer; it remembers whether streaming was requested.
type fakeModel struct {
	deltas []string
	final  string
	calls  []bool
}

func (f *fakeModel) Name() string { return "fake" }

func (f *fakeModel) GenerateContent(_ context.Context, _ *model.LLMRequest, stream bool) iter.Seq2[*model.LLMResponse, error] {
	f.calls = append(f.calls, stream)
	return func(yield func(*model.LLMResponse, error) bool) {
		if stream {
			for _, d := range f.deltas {
				if !yield(&model.LLMResponse{Content: genai.NewContentFromText(d, genai.RoleModel), Partial: true}, nil) {
					return
				}
			}
		}
		yield(&model.LLMResponse{Content: genai.NewContentFromText(f.final, genai.RoleModel), TurnComplete: true}, nil)
	}
}

func newTestAgent(t *testing.T, m model.LLM, home *hass.Client) *Agent {
	t.Helper()
	a, err := New(Config{
		Model:       m,
		Home:        home,
		Location:    time.UTC,
		Idle:        10 * time.Minute,
		MaxSearches: 3,
		Log:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestRunStreamsSentences(t *testing.T) {
	m := &fakeModel{
		deltas: []string{"Канберра — ", "столица Австралии. Ещё "},
		final:  "Канберра — столица Австралии. Ещё ",
	}
	a := newTestAgent(t, m, nil)
	var sentences []string
	resp, err := a.Run(context.Background(), Request{ConversationID: "conv", Text: "столица австралии?"}, func(s string) error {
		sentences = append(sentences, s)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(sentences, []string{"Канберра — столица Австралии.", "Ещё"}) {
		t.Fatalf("sentences %q", sentences)
	}
	if resp.Route != RouteLLM || resp.Text != "Канберра — столица Австралии. Ещё" {
		t.Fatalf("response %+v", resp)
	}
	if len(m.calls) != 1 || !m.calls[0] {
		t.Fatalf("the backend must be asked for a stream: %v", m.calls)
	}
	if resp.Timing.FirstSentence <= 0 || resp.Timing.Total < resp.Timing.FirstSentence {
		t.Fatalf("timing %+v", resp.Timing)
	}
}

func TestRunNoStreamWhenNobodyListens(t *testing.T) {
	m := &fakeModel{final: "Канберра."}
	a := newTestAgent(t, m, nil)
	resp, err := a.Run(context.Background(), Request{ConversationID: "conv", Room: "Спальня", Text: "столица австралии?"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if text := resp.Text; text != "Канберра." || len(m.calls) != 1 || m.calls[0] {
		t.Fatalf("text %q calls %v: without a listener the reply goes as before", text, m.calls)
	}
}

func TestRunSplitsPlainAnswerIntoSentences(t *testing.T) {
	// A backend that ignores stream:true: the answer comes in one piece, sentences are cut
	// from the finished text.
	m := &fakeModel{final: "Первое. Второе."} // no deltas: the fake sends no partials
	a := newTestAgent(t, m, nil)
	var sentences []string
	_, err := a.Run(context.Background(), Request{ConversationID: "conv", Text: "вопрос"}, func(s string) error {
		sentences = append(sentences, s)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(sentences, []string{"Первое.", "Второе."}) {
		t.Fatalf("sentences %q", sentences)
	}
}

func TestRunExpectFollowup(t *testing.T) {
	m := &fakeModel{final: "Какое кино посмотреть?"}
	a := newTestAgent(t, m, nil)
	resp, err := a.Run(context.Background(), Request{ConversationID: "conv", Text: "включи кино"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !resp.ExpectFollowup {
		t.Fatalf("an answer that asks back expects a follow-up: %+v", resp)
	}
}

func TestRunOnSentenceErrorStopsTheTurn(t *testing.T) {
	m := &fakeModel{deltas: []string{"Раз. Два. "}, final: "Раз. Два. "}
	a := newTestAgent(t, m, nil)
	boom := errors.New("station left")
	spoken := 0
	_, err := a.Run(context.Background(), Request{ConversationID: "conv", Text: "вопрос"}, func(s string) error {
		spoken++
		if spoken > 1 {
			return boom
		}
		return nil
	})
	if !errors.Is(err, boom) {
		t.Fatalf("the turn must stop on the consumer's error, got %v", err)
	}
}

func TestRunLocalIntentFirst(t *testing.T) {
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		if body["text"] == "включи свет" {
			_, _ = w.Write([]byte(`{"conversation_id":"ha-1","response":{"speech":{"plain":{"speech":"Включил свет в спальне."}},"response_type":"action_done"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"conversation_id":"ha-1","response":{"speech":{"plain":{"speech":"Извините, я не понял."}},"response_type":"error"}}`))
	}))
	defer srv.Close()

	m := &fakeModel{final: "Уточни, что именно включить?"}
	a := newTestAgent(t, m, &hass.Client{URL: srv.URL, Token: "tok", HTTP: srv.Client()})
	var sentences []string

	// HA handled it: no model call, the speech is streamed whole.
	resp, err := a.Run(context.Background(), Request{
		ConversationID:    "conv",
		Text:              "включи свет",
		DeviceID:          "dev-bedroom",
		LocalIntentsFirst: true,
	}, func(s string) error {
		sentences = append(sentences, s)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Route != RouteLocalIntent || resp.Text != "Включил свет в спальне." || resp.ExpectFollowup {
		t.Fatalf("response %+v", resp)
	}
	if resp.Model != "" || resp.Effort != "" || resp.Calls != nil {
		t.Fatalf("HA answered, no model: %+v", resp)
	}
	if !slices.Equal(sentences, []string{"Включил свет в спальне."}) {
		t.Fatalf("sentences %q", sentences)
	}
	if len(m.calls) != 0 {
		t.Fatalf("a handled intent must not reach the model: %v", m.calls)
	}

	// Nothing matched: the model takes over, and HA's conversation continues.
	resp, err = a.Run(context.Background(), Request{
		ConversationID:    "conv",
		Text:              "расскажи анекдот",
		LocalIntentsFirst: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Route != RouteLLM || resp.Text != m.final || resp.Model != "fake" {
		t.Fatalf("response %+v", resp)
	}
	if len(bodies) != 2 || bodies[1]["conversation_id"] != "ha-1" {
		t.Fatalf("the HA conversation must continue: %v", bodies)
	}
	if bodies[0]["device_id"] != "dev-bedroom" || bodies[1]["device_id"] != nil {
		t.Fatalf("the station's device must reach HA, and only when known: %v", bodies)
	}
}

// promptModel is a model that remembers the system prompt of every request.
type promptModel struct{ prompts []string }

func (p *promptModel) Name() string { return "fake" }

func (p *promptModel) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	var sys strings.Builder
	if req.Config != nil && req.Config.SystemInstruction != nil {
		for _, part := range req.Config.SystemInstruction.Parts {
			sys.WriteString(part.Text)
		}
	}
	p.prompts = append(p.prompts, sys.String())
	return func(yield func(*model.LLMResponse, error) bool) {
		yield(&model.LLMResponse{Content: genai.NewContentFromText("Ответ.", genai.RoleModel), TurnComplete: true}, nil)
	}
}

func TestSpeakerReachesPromptOnlyForItsTurn(t *testing.T) {
	m := &promptModel{}
	a := newTestAgent(t, m, nil)
	for _, speaker := range []string{"Глаша", ""} {
		if _, err := a.Run(context.Background(), Request{ConversationID: "conv", Text: "привет", Speaker: speaker}, nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(m.prompts) != 2 {
		t.Fatalf("prompts: %d", len(m.prompts))
	}
	if !strings.Contains(m.prompts[0], "Говорит: Глаша") {
		t.Fatalf("the recognised speaker must be in the prompt:\n%s", m.prompts[0])
	}
	if strings.Contains(m.prompts[1], "Говорит:") {
		t.Fatalf("the next unrecognised voice must not inherit the name:\n%s", m.prompts[1])
	}
}

func TestRunLocalIntentWithoutHA(t *testing.T) {
	m := &fakeModel{final: "Ответ."}
	a := newTestAgent(t, m, nil) // no HomeAssistant
	resp, err := a.Run(context.Background(), Request{ConversationID: "conv", Text: "включи свет", LocalIntentsFirst: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Route != RouteLLM {
		t.Fatalf("without HA the model answers: %+v", resp)
	}
}

// recordingModel remembers what the model saw in every request.
type recordingModel struct {
	fakeModel
	seen []*model.LLMRequest
}

func (r *recordingModel) GenerateContent(ctx context.Context, req *model.LLMRequest, stream bool) iter.Seq2[*model.LLMResponse, error] {
	r.seen = append(r.seen, req)
	return r.fakeModel.GenerateContent(ctx, req, stream)
}

func contentsText(contents []*genai.Content) string {
	var b strings.Builder
	for _, c := range contents {
		for _, p := range c.Parts {
			b.WriteString(c.Role + ": " + p.Text + "\n")
		}
	}
	return b.String()
}

// A live case, 2026-11-06: the weather lived in one turn's instruction, the next turn saw in the
// history an answer without a source, and the model said «погоду я назвала без проверки».
func TestFactsStayInHistory(t *testing.T) {
	const facts = "Погода в Берлин (только что): сейчас облачно, 5 °C."
	m := &recordingModel{fakeModel: fakeModel{final: "В Берлине пять градусов."}}
	a := newTestAgent(t, m, nil)
	ctx := context.Background()
	if _, err := a.Run(ctx, Request{ConversationID: "conv", Text: "погода в Берлине", Context: facts}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Run(ctx, Request{ConversationID: "conv", Text: "включи свет"}, nil); err != nil {
		t.Fatal(err)
	}
	if len(m.seen) != 2 {
		t.Fatalf("%d model requests", len(m.seen))
	}
	for i, req := range m.seen {
		if got := contentsText(req.Contents); !strings.Contains(got, facts) {
			t.Errorf("turn %d: the model does not see the data it answered from:\n%s", i+1, got)
		}
	}
	second := contentsText(m.seen[1].Contents)
	for _, want := range []string{"погода в Берлине", "В Берлине пять градусов.", "включи свет"} {
		if !strings.Contains(second, want) {
			t.Errorf("the second turn's history lacks %q:\n%s", want, second)
		}
	}
	if strings.Count(second, facts) != 1 {
		t.Errorf("the note is doubled:\n%s", second)
	}
}

func TestReplyWithoutFactsStaysAsSaid(t *testing.T) {
	if got := userMessage(Request{Text: "который час"}, false); got != "который час" {
		t.Fatalf("the utterance changed: %q", got)
	}
}

// interruptedModel: the first request breaks off with a cancel (the person interrupted), the rest answer.
type interruptedModel struct {
	fakeModel
	seen      []*model.LLMRequest
	cancelRun context.CancelFunc
}

func (m *interruptedModel) GenerateContent(ctx context.Context, req *model.LLMRequest, stream bool) iter.Seq2[*model.LLMResponse, error] {
	m.seen = append(m.seen, req)
	if len(m.seen) == 1 {
		return func(yield func(*model.LLMResponse, error) bool) {
			m.cancelRun()
			<-ctx.Done()
			yield(nil, ctx.Err())
		}
	}
	return m.fakeModel.GenerateContent(ctx, req, stream)
}

func lastMessage(req *model.LLMRequest) string {
	return contentsText(req.Contents[len(req.Contents)-1:])
}

// A live case, 2026-11-06: «Алиса, погода» was cancelled by a new wake, the question stayed in the history, and
// the next turn answered it. The model must learn that it need not be answered.
func TestCancelledTurnIsMarkedInNextMessage(t *testing.T) {
	m := &interruptedModel{fakeModel: fakeModel{final: "Включила."}}
	a := newTestAgent(t, m, nil)

	ctx, cancel := context.WithCancel(context.Background())
	m.cancelRun = cancel
	if _, err := a.Run(ctx, Request{ConversationID: "conv", Text: "погода"}, nil); err == nil {
		t.Fatal("the cancelled turn ended without an error")
	}
	if got := lastMessage(m.seen[0]); strings.Contains(got, unansweredNote) {
		t.Fatalf("note in the first turn: %q", got)
	}

	bg := context.Background()
	resp, err := a.Run(bg, Request{ConversationID: "conv", Text: "включи свет"}, nil)
	if err != nil || resp.Text != "Включила." {
		t.Fatalf("second turn: %q, %v", resp.Text, err)
	}
	second := lastMessage(m.seen[1])
	if !strings.Contains(second, "включи свет") || !strings.Contains(second, unansweredNote) {
		t.Fatalf("after the cancel the model was not warned: %q", second)
	}

	// an answer arrived: nothing more to warn about
	if _, err := a.Run(bg, Request{ConversationID: "conv", Text: "а теперь выключи"}, nil); err != nil {
		t.Fatal(err)
	}
	if got := lastMessage(m.seen[2]); strings.Contains(got, unansweredNote) {
		t.Fatalf("the note outlived the answer: %q", got)
	}
}

// A local intent does not call the model: the note waits for a turn that reaches it.
func TestLocalIntentKeepsUnansweredNote(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"conversation_id":"ha-1","response":{"speech":{"plain":{"speech":"Готово."}},"response_type":"action_done"}}`))
	}))
	defer srv.Close()
	m := &interruptedModel{fakeModel: fakeModel{final: "Ответ."}}
	a := newTestAgent(t, m, &hass.Client{URL: srv.URL, Token: "tok", HTTP: srv.Client()})

	ctx, cancel := context.WithCancel(context.Background())
	m.cancelRun = cancel
	if _, err := a.Run(ctx, Request{ConversationID: "conv", Text: "погода"}, nil); err == nil {
		t.Fatal("the cancelled turn ended without an error")
	}
	bg := context.Background()
	resp, err := a.Run(bg, Request{ConversationID: "conv", Text: "включи свет", LocalIntentsFirst: true}, nil)
	if err != nil || resp.Route != RouteLocalIntent {
		t.Fatalf("local intent: %+v, %v", resp, err)
	}
	if _, err := a.Run(bg, Request{ConversationID: "conv", Text: "который час"}, nil); err != nil {
		t.Fatal(err)
	}
	if got := lastMessage(m.seen[1]); !strings.Contains(got, unansweredNote) {
		t.Fatalf("the note was lost on the local intent: %q", got)
	}
}

func TestUnansweredNoteAndFactsTogether(t *testing.T) {
	got := userMessage(Request{Text: "погода", Context: "Сейчас плюс пять."}, true)
	for _, want := range []string{"погода", unansweredNote, "Сейчас плюс пять."} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %q", want, got)
		}
	}
	if strings.Count(got, "[Справка") != 1 {
		t.Errorf("two notes in one utterance: %q", got)
	}
}

// After a long silence the conversation starts over: the old question is no longer in the history.
func TestStaleConversationForgetsUnanswered(t *testing.T) {
	m := &interruptedModel{fakeModel: fakeModel{final: "Ответ."}}
	a := newTestAgent(t, m, nil)
	ctx, cancel := context.WithCancel(context.Background())
	m.cancelRun = cancel
	if _, err := a.Run(ctx, Request{ConversationID: "conv", Text: "погода"}, nil); err == nil {
		t.Fatal("the cancelled turn ended without an error")
	}
	a.idle = 0 // any pause counts as long
	if _, err := a.Run(context.Background(), Request{ConversationID: "conv", Text: "который час"}, nil); err != nil {
		t.Fatal(err)
	}
	if got := contentsText(m.seen[1].Contents); strings.Contains(got, unansweredNote) || strings.Contains(got, "погода") {
		t.Fatalf("the new session remembers the old one: %q", got)
	}
}

func newDoneAgent(t *testing.T, m model.LLM, home *hass.Client) *Agent {
	t.Helper()
	a, err := New(Config{
		Model:     m,
		Home:      home,
		Location:  time.UTC,
		Idle:      10 * time.Minute,
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		DoneSound: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestDoneMarkerMeansNothingToSay(t *testing.T) {
	a := newDoneAgent(t, &fakeModel{final: doneMarker}, nil)
	resp, err := a.Run(context.Background(), Request{ConversationID: "conv", Text: "включи свет"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !resp.Done || resp.Text != "" || resp.ExpectFollowup {
		t.Fatalf("answer %+v", resp)
	}
}

func TestSettleDone(t *testing.T) {
	tool := []string{"home_control"}
	cases := []struct {
		name  string
		text  string
		tools []string
		say   string
		done  bool
	}{
		{"marker", doneMarker, tool, "", true},
		{"marker without a tool", doneMarker, nil, "", true},
		{"marker with spaces", " " + doneMarker + "\n", tool, "", true},
		{"words beat the marker", "Лампа не ответила. " + doneMarker, tool, "Лампа не ответила.", false},
		{"one word after a tool", "Готово.", tool, "", true},
		{"one word in capitals", "ВКЛЮЧИЛА!", tool, "", true},
		{"one word without a tool: did nothing", "Готово.", nil, "Готово.", false},
		{"a retelling stays voice", "Включила свет на кухне.", tool, "Включила свет на кухне.", false},
		{"a failure stays voice", "Не вышло: лампа недоступна.", tool, "Не вышло: лампа недоступна.", false},
		{"a question stays voice", "Какую лампу?", tool, "Какую лампу?", false},
		{"empty does not mean done", "", tool, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			say, done := settleDone(tc.text, tc.tools)
			if say != tc.say || done != tc.done {
				t.Fatalf("%q, %v; want %q, %v", say, done, tc.say, tc.done)
			}
		})
	}
}

// Without the sound (DoneSound off) both the prompt and the answer stay as before.
func TestDoneSoundIsOptIn(t *testing.T) {
	off := &recordingModel{fakeModel: fakeModel{final: "Готово."}}
	a := newTestAgent(t, off, nil)
	resp, err := a.Run(context.Background(), Request{ConversationID: "conv", Text: "включи свет"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Done || resp.Text != "Готово." {
		t.Fatalf("answer %+v", resp)
	}
	instruction := func(m *recordingModel) string {
		return contentsText([]*genai.Content{m.seen[0].Config.SystemInstruction})
	}
	if got := instruction(off); strings.Contains(got, doneMarker) {
		t.Fatal("marker in the prompt without the sound")
	}
	on := &recordingModel{fakeModel: fakeModel{final: doneMarker}}
	if _, err := newDoneAgent(t, on, nil).Run(context.Background(), Request{ConversationID: "conv", Text: "включи свет"}, nil); err != nil {
		t.Fatal(err)
	}
	if got := instruction(on); !strings.Contains(got, doneMarker) {
		t.Fatalf("no marker in the prompt:\n%s", got)
	}
}

// HA local intent: did everything means a sound; not everything, or answered a question, means a voice.
func TestLocalIntentDone(t *testing.T) {
	cases := []struct {
		name, body string
		done       bool
		text       string
	}{
		{"done", `{"response":{"speech":{"plain":{"speech":"Включил свет."}},"response_type":"action_done",
			"data":{"success":[{"id":"light.a"}],"failed":[]}}}`, true, ""},
		{"not all devices", `{"response":{"speech":{"plain":{"speech":"Включил свет."}},"response_type":"action_done",
			"data":{"success":[{"id":"light.a"}],"failed":[{"id":"light.b"}]}}}`, false, "Включил свет."},
		{"answer to a question", `{"response":{"speech":{"plain":{"speech":"Свет включён."}},"response_type":"query_answer","data":{}}}`, false, "Свет включён."},
		{"nothing to say", `{"response":{"speech":{"plain":{"speech":""}},"response_type":"action_done","data":{}}}`, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			a := newDoneAgent(t, &fakeModel{final: "не должно прозвучать"}, &hass.Client{URL: srv.URL, Token: "tok", HTTP: srv.Client()})
			resp, err := a.Run(context.Background(), Request{ConversationID: "conv", Text: "включи свет", LocalIntentsFirst: true}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if resp.Route != RouteLocalIntent || resp.Done != tc.done || resp.Text != tc.text {
				t.Fatalf("answer %+v", resp)
			}
		})
	}
}

func TestRunEmptyConversation(t *testing.T) {
	a := newTestAgent(t, &fakeModel{final: "x"}, nil)
	if _, err := a.Run(context.Background(), Request{Text: "вопрос"}, nil); err == nil {
		t.Fatal("an empty conversation id must be rejected")
	}
	if _, err := a.Run(context.Background(), Request{}, nil); !errors.Is(err, errNoConversation) {
		t.Fatalf("got %v", err)
	}
}

func TestExpectsReply(t *testing.T) {
	cases := map[string]bool{
		"Какую включить?": true,
		"Уточните, пожалуйста: вам нужны идеи или что-то ещё?":            true,
		"Как их назвать, чтобы я смогла найти?»":                          true,
		"Могу попробовать назвать их иначе, если скажешь, как их зовёшь.": true,
		"Точного графика нет. Если скажете свой район, поищу подробнее.":  true,
		"Если хотите, поищу ещё.":                                         true,
		"Уточните район.":                         true,
		"Включила.":                               false,
		"В Берлине ясно, семь градусов.":          false,
		"Если скажете район, поищу. Завтра ясно.": false,
		"": false,
	}
	for text, want := range cases {
		if got := expectsReply(text); got != want {
			t.Errorf("%q: %v, want %v", text, got, want)
		}
	}
}
