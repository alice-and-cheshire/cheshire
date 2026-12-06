package hub

import (
	"context"
	"encoding/json"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
	"github.com/alice-and-cheshire/cheshire/internal/agent"
	"github.com/alice-and-cheshire/cheshire/internal/hub/speechout"

	"github.com/gorilla/websocket"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/genai"
)

// --- fakes of external services: a real hub, a real station client; only whisper, TTS and the
// model are fake ---

// fakeSTT — speaches: answers every recording with the next utterance.
func fakeSTT(t *testing.T, text func() (string, int)) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		body, status := text()
		if status != 0 {
			http.Error(w, "whisper down", status)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"text": body})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// fakeTTS — qwen3-tts-ru: on input.done sends frames and session.done. hold, if not nil, holds the
// answer until it is closed: this way the turn is caught in the middle of synthesis.
type fakeTTS struct {
	url    string
	hold   chan struct{}
	spoken atomic.Int32
	closed chan struct{} // the client dropped the connection in the middle of synthesis
}

func newFakeTTS(t *testing.T) *fakeTTS {
	t.Helper()
	f := &fakeTTS{closed: make(chan struct{}, 8)}
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		for {
			var msg struct {
				Type string `json:"type"`
			}
			if err := conn.ReadJSON(&msg); err != nil {
				return
			}
			if msg.Type != "input.done" {
				continue
			}
			f.spoken.Add(1)
			for range 3 {
				if conn.WriteMessage(websocket.BinaryMessage, make([]byte, 960)) != nil {
					return
				}
			}
			if f.hold != nil {
				// wait for either the command to continue or a disconnect from the hub's side
				gone := make(chan struct{})
				go func() {
					defer close(gone)
					for {
						if _, _, err := conn.ReadMessage(); err != nil {
							return
						}
					}
				}()
				select {
				case <-f.hold:
					// There is already one reader (the goroutine above): a second one in the loop would
					// race it for the connection. The hub opens a session per phrase, so one phrase ends it.
					_ = conn.WriteJSON(map[string]string{"type": "session.done"})
					return
				case <-gone:
					f.closed <- struct{}{}
					return
				}
			}
			if conn.WriteJSON(map[string]string{"type": "session.done"}) != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)
	f.url = "ws" + strings.TrimPrefix(srv.URL, "http")
	return f
}

// scriptModel — a scripted model: the n-th request to it → an answer.
type scriptModel struct {
	mu    sync.Mutex
	calls int
	heard []string // the person's utterances it received
	reply func(ctx context.Context, n int) (*model.LLMResponse, error)
}

func (m *scriptModel) Name() string { return "script" }

func (m *scriptModel) GenerateContent(ctx context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		m.mu.Lock()
		m.calls++
		n := m.calls
		if len(req.Contents) > 0 {
			if last := req.Contents[len(req.Contents)-1]; last != nil && last.Role == genai.RoleUser {
				for _, p := range last.Parts {
					if p.Text != "" {
						m.heard = append(m.heard, p.Text)
					}
				}
			}
		}
		m.mu.Unlock()
		resp, err := m.reply(ctx, n)
		yield(resp, err)
	}
}

func (m *scriptModel) said() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.heard...)
}

func say(text string) *model.LLMResponse {
	return &model.LLMResponse{TurnComplete: true, Content: genai.NewContentFromText(text, genai.RoleModel)}
}

func callTool(name string, args map[string]any) *model.LLMResponse {
	return &model.LLMResponse{TurnComplete: true, Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{
		{FunctionCall: &genai.FunctionCall{ID: "call-" + name, Name: name, Args: args}},
	}}}
}

func answering(text string) func(context.Context, int) (*model.LLMResponse, error) {
	return func(context.Context, int) (*model.LLMResponse, error) { return say(text), nil }
}

type replyEnv struct {
	h       *Hub
	addr    string
	station *recordingStation
	cl      interface {
		Event(*stationv1.Event) error
		AudioFrame(*stationv1.AudioFrame) error
	}
	cancel context.CancelFunc
}

func newReplyEnv(t *testing.T, sttURL, ttsURL string, m model.LLM, tools ...tool.Tool) *replyEnv {
	t.Helper()
	return newReplyEnvWith(t, sttURL, ttsURL, agent.Config{Model: m, Location: time.UTC, Idle: time.Minute, Log: discardLog(), Tools: tools})
}

// newReplyEnvMusic — the same with the hub's music (Deps.Music): the session loop takes it on Connect.
func newReplyEnvMusic(t *testing.T, sttURL, ttsURL string, m model.LLM, music Music) *replyEnv {
	t.Helper()
	return newReplyEnvDeps(t, sttURL, ttsURL, agent.Config{Model: m, Location: time.UTC, Idle: time.Minute, Log: discardLog()},
		Deps{Stations: testRegistry(t), Music: music})
}

func newReplyEnvWith(t *testing.T, sttURL, ttsURL string, cfg agent.Config) *replyEnv {
	t.Helper()
	return newReplyEnvDeps(t, sttURL, ttsURL, cfg, Deps{Stations: testRegistry(t)})
}

func newReplyEnvDeps(t *testing.T, sttURL, ttsURL string, cfg agent.Config, d Deps) *replyEnv {
	t.Helper()
	ag, err := agent.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	h := newTestHubWith(discardLog(), Config{SpeachesURL: sttURL, TTSURL: ttsURL}, d)
	h.setAgent(ag)
	addr := serveHub(t, h)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	st := &recordingStation{}
	cl := connectStation(t, ctx, addr, st)
	waitFor(t, "station connected", func() bool { return h.c.snapshotSession(testDevice) != nil && cl.Connected() })
	return &replyEnv{h: h, addr: addr, station: st, cl: cl, cancel: cancel}
}

// speakTurn — a turn from the speaker: wake, a frame, the end of the phrase.
func (e *replyEnv) speakTurn(t *testing.T, id uint32) {
	t.Helper()
	if err := e.cl.Event(&stationv1.Event{Kind: &stationv1.Event_Wake{Wake: &stationv1.WakeDetected{TurnId: id, StreamId: id}}}); err != nil {
		t.Fatal(err)
	}
	if err := e.cl.AudioFrame(&stationv1.AudioFrame{StreamId: id, Data: []byte{1, 2, 3}}); err != nil {
		t.Fatal(err)
	}
	e.endSpeech(t, id)
}

func (e *replyEnv) endSpeech(t *testing.T, id uint32) {
	t.Helper()
	if err := e.cl.Event(&stationv1.Event{Kind: &stationv1.Event_SpeechEnded{SpeechEnded: &stationv1.SpeechEnded{
		TurnId: id, Reason: stationv1.EndReason_END_REASON_SILENCE,
	}}}); err != nil {
		t.Fatal(err)
	}
}

func (e *replyEnv) playbackFinished(t *testing.T, interrupted bool) {
	t.Helper()
	if err := e.cl.Event(&stationv1.Event{Kind: &stationv1.Event_PlaybackFinished{PlaybackFinished: &stationv1.PlaybackFinished{
		StreamId: speechout.StreamID, Interrupted: interrupted,
	}}}); err != nil {
		t.Fatal(err)
	}
}

func (s *recordingStation) hasLast() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, f := range s.frames {
		if f.StreamId == speechout.StreamID && f.Last {
			return true
		}
	}
	return false
}

func (s *recordingStation) count(match func(*stationv1.Command) bool) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, c := range s.commands {
		if match(c) {
			n++
		}
	}
	return n
}

func isStopTTS(c *stationv1.Command) bool {
	st, ok := c.Kind.(*stationv1.Command_Stop)
	return ok && st.Stop.StreamId == speechout.StreamID
}

func isStopAll(c *stationv1.Command) bool {
	st, ok := c.Kind.(*stationv1.Command_Stop)
	return ok && st.Stop.StreamId == 0 && st.Stop.Channel == stationv1.Channel_CHANNEL_UNSPECIFIED
}

func isStopStopwatch(c *stationv1.Command) bool {
	_, ok := c.Kind.(*stationv1.Command_StopStopwatch)
	return ok
}

func isPlay(c *stationv1.Command) bool {
	_, ok := c.Kind.(*stationv1.Command_Play)
	return ok
}

func isListen(c *stationv1.Command) bool {
	_, ok := c.Kind.(*stationv1.Command_Listen)
	return ok
}

// --- the behaviour itself ---

func TestTurnReachesStationAndStripsWakeWord(t *testing.T) {
	m := &scriptModel{reply: answering("Включила.")}
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return "Алиса, включи свет.", 0 }), tts.url, m)

	env.speakTurn(t, 7)
	waitFor(t, "the answer's last marker", env.station.hasLast)

	if got := m.said(); len(got) != 1 || got[0] != "включи свет." {
		t.Fatalf("the model heard %q", got)
	}
	if env.station.count(isPlay) != 1 {
		t.Fatalf("PlayStream: %d", env.station.count(isPlay))
	}
	// sequence numbers: the speaker tells the first frame from the rest, and the log had
	// "first frame of the stream" on every frame of the answer
	env.station.mu.Lock()
	defer env.station.mu.Unlock()
	for i, f := range env.station.frames {
		if f.Seq != uint32(i) {
			t.Fatalf("frame %d: seq %d", i, f.Seq)
		}
	}
}

// A live case on 2026-11-05: an empty STT, the hub is silent, the ring spins "thinking" for 17 more s.
func TestEmptySTTClosesTurnAtOnce(t *testing.T) {
	m := &scriptModel{reply: answering("не должно прозвучать")}
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return "", 0 }), tts.url, m)

	env.speakTurn(t, 1)
	waitFor(t, "StopStream", func() bool { return env.station.count(isStopTTS) == 1 })
	if m.said() != nil || tts.spoken.Load() != 0 || env.station.count(isPlay) != 0 {
		t.Fatalf("noise was answered: model %v, tts %d", m.said(), tts.spoken.Load())
	}
}

func TestWakeOnlyAnswersWithoutModelAndListens(t *testing.T) {
	m := &scriptModel{reply: answering("не должно прозвучать")}
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return "Алиса.", 0 }), tts.url, m)

	env.speakTurn(t, 1)
	waitFor(t, "last marker", env.station.hasLast)
	if m.said() != nil {
		t.Fatalf("the name went to the model: %v", m.said())
	}
	env.playbackFinished(t, false)
	waitFor(t, "follow-up window", func() bool { return env.station.count(isListen) == 1 })
}

// A new wake breaks the whole turn: the model request is cancelled, and the hub hears the wake while
// the model thinks. Before, the turn ran right in the receive loop, and the wake was read only after
// the old answer ended.
func TestBargeInCancelsThinkingModel(t *testing.T) {
	cancelled := make(chan struct{})
	first := make(chan struct{})
	m := &scriptModel{reply: func(ctx context.Context, n int) (*model.LLMResponse, error) {
		if n == 1 {
			close(first)
			<-ctx.Done()
			close(cancelled)
			return nil, ctx.Err()
		}
		return say("Второй ответ."), nil
	}}
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return "Алиса, включи свет", 0 }), tts.url, m)

	env.speakTurn(t, 1)
	<-first
	env.speakTurn(t, 2) // interrupted while the model thinks
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("the new wake did not cancel the model request")
	}
	waitFor(t, "answer to the second turn", env.station.hasLast)
	if tts.spoken.Load() != 1 {
		t.Fatalf("%d syntheses, want one, for the second turn", tts.spoken.Load())
	}
}

// A live case on 2026-11-06: «Алиса, погода», a second later «Алиса, стоп». The new wake cancelled
// the turn, but "stop" went to the model, and it answered the question left in the history: the
// speaker read out the forecast. The command does not reach the model, the room stays silent, and
// the next turn does not answer the cancelled question.
func TestStopPhraseAfterCancelledQuestion(t *testing.T) {
	first := make(chan struct{})
	m := &scriptModel{reply: func(ctx context.Context, n int) (*model.LLMResponse, error) {
		if n == 1 {
			close(first)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return say("Включила."), nil
	}}
	tts := newFakeTTS(t)
	var stt atomic.Int32
	said := []string{"Алиса, расскажи про погоду.", "Алиса, стоп.", "Алиса, включи свет."}
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return said[stt.Add(1)-1], 0 }), tts.url, m)

	env.speakTurn(t, 1)
	<-first
	env.speakTurn(t, 2)
	waitFor(t, "stop everything", func() bool { return env.station.count(isStopAll) == 1 })
	if got := m.said(); len(got) != 1 {
		t.Fatalf("\"stop\" reached the model: %q", got)
	}
	if tts.spoken.Load() != 0 || env.station.count(isPlay) != 0 {
		t.Fatalf("stop was answered with a voice: %d syntheses", tts.spoken.Load())
	}

	env.speakTurn(t, 3)
	waitFor(t, "answer to the third turn", env.station.hasLast)
	got := m.said()
	if len(got) != 2 || !strings.HasPrefix(got[1], "включи свет.") || !strings.Contains(got[1], "ответа не было") {
		t.Fatalf("the next turn was not warned about the cancelled question: %q", got)
	}
}

// Without a stopwatch, stop is silent: everything that sounds goes quiet, and there is no «Секундомер: ноль секунд».
func TestStopPhraseStaysSilent(t *testing.T) {
	m := &scriptModel{reply: answering("не должно прозвучать")}
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return "Алиса, хватит!", 0 }), tts.url, m)

	env.speakTurn(t, 1)
	waitFor(t, "stop everything", func() bool { return env.station.count(isStopAll) == 1 })
	if m.said() != nil || tts.spoken.Load() != 0 {
		t.Fatalf("stop was answered: model %v, %d syntheses", m.said(), tts.spoken.Load())
	}
	if env.station.count(isStopStopwatch) != 0 {
		t.Fatal("no stopwatch was running, yet the command was sent: the speaker will say «ноль секунд»")
	}
	// The echo of our stop does not count as the person's stop word and does not get in the way of the next turn.
	if n := env.h.c.snapshotSession(testDevice).ownStops.Load(); n != 1 {
		t.Fatalf("stop echo not counted: %d", n)
	}
}

// A stopwatch started by the agent: "stop" stops it too, the speaker says the result.
func TestStopPhraseStopsRunningStopwatch(t *testing.T) {
	m := &scriptModel{reply: answering("не должно прозвучать")}
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return "Алиса, стоп.", 0 }), tts.url, m)
	sess := env.h.c.snapshotSession(testDevice)

	err := env.h.turnRouter().Command(withTurnStation(context.Background(), sess), &stationv1.Command{
		Kind: &stationv1.Command_StartStopwatch{StartStopwatch: &stationv1.StartStopwatch{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	env.speakTurn(t, 1)
	waitFor(t, "stopwatch stopped", func() bool { return env.station.count(isStopStopwatch) == 1 })
	if env.station.count(isStopAll) != 1 || sess.stopwatch.Load() {
		t.Fatalf("stop everything %d, stopwatch running %v", env.station.count(isStopAll), sess.stopwatch.Load())
	}
}

// The stop word in the middle of synthesis: the speaker reports Interrupted, the turn is cancelled,
// and the synthesis is cut off rather than downloaded for nothing.
func TestStopWordCancelsSynthesis(t *testing.T) {
	m := &scriptModel{reply: answering("Длинный ответ.")}
	tts := newFakeTTS(t)
	tts.hold = make(chan struct{})
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return "Алиса, расскажи сказку", 0 }), tts.url, m)

	env.speakTurn(t, 1)
	waitFor(t, "synthesis started", func() bool { return tts.spoken.Load() == 1 })
	waitFor(t, "frames on the station", func() bool {
		env.station.mu.Lock()
		defer env.station.mu.Unlock()
		return len(env.station.frames) > 0
	})
	env.playbackFinished(t, true)
	select {
	case <-tts.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("synthesis not cut off")
	}
	waitFor(t, "StopStream after the cancel", func() bool { return env.station.count(isStopTTS) == 1 })
	if env.station.hasLast() {
		t.Fatal("the cancelled turn ended like an ordinary one")
	}
}

func TestFollowupChainIsLimited(t *testing.T) {
	m := &scriptModel{reply: answering("Какую включить?")}
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return "Алиса, включи лампу", 0 }), tts.url, m)

	env.speakTurn(t, 1)
	waitFor(t, "answer", env.station.hasLast)
	env.playbackFinished(t, false)
	waitFor(t, "first window", func() bool { return env.station.count(isListen) == 1 })

	for depth := 2; depth <= maxFollowupDepth+1; depth++ {
		id := uint32(depth)
		if err := env.cl.Event(&stationv1.Event{Kind: &stationv1.Event_Listening{Listening: &stationv1.ListeningStarted{
			TurnId: id, StreamId: id, Reason: stationv1.ListenReason_LISTEN_REASON_FOLLOWUP,
		}}}); err != nil {
			t.Fatal(err)
		}
		if err := env.cl.AudioFrame(&stationv1.AudioFrame{StreamId: id, Data: []byte{1}}); err != nil {
			t.Fatal(err)
		}
		env.endSpeech(t, id)
		waitFor(t, "answer in the chain", func() bool { return tts.spoken.Load() == int32(depth) })
		// wait for the last of exactly this answer: PlaybackFinished comes after it
		time.Sleep(50 * time.Millisecond)
		env.playbackFinished(t, false)
		time.Sleep(50 * time.Millisecond)
	}
	if got := env.station.count(isListen); got != maxFollowupDepth {
		t.Fatalf("%d windows, want %d: deeper are noise ghosts", got, maxFollowupDepth)
	}
}

// The end of music has nothing to do with the dialogue: only an answer that finished playing opens the window.
func TestMediaEndDoesNotOpenFollowup(t *testing.T) {
	m := &scriptModel{reply: answering("Какую включить?")}
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return "Алиса, включи лампу", 0 }), tts.url, m)
	env.speakTurn(t, 1)
	waitFor(t, "answer", env.station.hasLast)
	if err := env.cl.Event(&stationv1.Event{Kind: &stationv1.Event_PlaybackFinished{PlaybackFinished: &stationv1.PlaybackFinished{
		StreamId: 3000,
	}}}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if got := env.station.count(isListen); got != 0 {
		t.Fatalf("a window opened at the end of music: %d", got)
	}
}

func TestSTTFailureIsSpoken(t *testing.T) {
	m := &scriptModel{reply: answering("не должно прозвучать")}
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return "", http.StatusBadGateway }), tts.url, m)
	env.speakTurn(t, 1)
	waitFor(t, "spoken error", env.station.hasLast)
	if m.said() != nil {
		t.Fatalf("model called for nothing: %v", m.said())
	}
}

// The model failed: it is audible, the turn is closed.
func TestAgentFailureIsSpoken(t *testing.T) {
	m := &scriptModel{reply: func(context.Context, int) (*model.LLMResponse, error) {
		return nil, io.ErrUnexpectedEOF
	}}
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return "Алиса, вопрос", 0 }), tts.url, m)
	env.speakTurn(t, 1)
	waitFor(t, "spoken error", env.station.hasLast)
}

// The speaker closed the turn as "nobody spoke" (a follow-up window, a false wake), and whisper is
// down. There is no point saying so out loud: nobody asked anything.
func TestNoSpeechTurnStaysSilentOnSTTFailure(t *testing.T) {
	m := &scriptModel{reply: answering("не должно прозвучать")}
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return "", http.StatusBadGateway }), tts.url, m)
	if err := env.cl.Event(&stationv1.Event{Kind: &stationv1.Event_Listening{Listening: &stationv1.ListeningStarted{TurnId: 1, StreamId: 1}}}); err != nil {
		t.Fatal(err)
	}
	if err := env.cl.AudioFrame(&stationv1.AudioFrame{StreamId: 1, Data: []byte{1}}); err != nil {
		t.Fatal(err)
	}
	if err := env.cl.Event(&stationv1.Event{Kind: &stationv1.Event_SpeechEnded{SpeechEnded: &stationv1.SpeechEnded{
		TurnId: 1, Reason: stationv1.EndReason_END_REASON_NO_SPEECH,
	}}}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if tts.spoken.Load() != 0 {
		t.Fatal("the speaker spoke by itself")
	}
}

// The continuation window expired with no speech: whisper on silence fills in text from the
// prompt, and the model would answer a ghost.
func TestSilentFollowupSkipsSTT(t *testing.T) {
	m := &scriptModel{reply: answering("не должно прозвучать")}
	tts := newFakeTTS(t)
	var stt atomic.Int32
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) {
		stt.Add(1)
		return "Алиса, громкость 80.", 0
	}), tts.url, m)
	if err := env.cl.Event(&stationv1.Event{Kind: &stationv1.Event_Listening{Listening: &stationv1.ListeningStarted{
		TurnId: 1, StreamId: 1, Reason: stationv1.ListenReason_LISTEN_REASON_FOLLOWUP,
	}}}); err != nil {
		t.Fatal(err)
	}
	if err := env.cl.AudioFrame(&stationv1.AudioFrame{StreamId: 1, Data: []byte{1}}); err != nil {
		t.Fatal(err)
	}
	if err := env.cl.Event(&stationv1.Event{Kind: &stationv1.Event_SpeechEnded{SpeechEnded: &stationv1.SpeechEnded{
		TurnId: 1, Reason: stationv1.EndReason_END_REASON_NO_SPEECH,
	}}}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if stt.Load() != 0 || tts.spoken.Load() != 0 {
		t.Fatalf("recognition %d, synthesis %d", stt.Load(), tts.spoken.Load())
	}
}

// The model answered with links only: nothing to say, but the turn is closed.
func TestAnswerThatCleansToNothingClosesTurn(t *testing.T) {
	m := &scriptModel{reply: answering("https://example.com/page")}
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return "Алиса, вопрос", 0 }), tts.url, m)
	env.speakTurn(t, 1)
	waitFor(t, "StopStream", func() bool { return env.station.count(isStopTTS) == 1 })
}

// The echo of our StopStream from a cancelled turn arrives late, while the next one is running:
// there is nothing for it to cancel, it is not the person's stop word.
func TestOwnStopEchoDoesNotCancelNextReply(t *testing.T) {
	var cancelled atomic.Int32
	release := make(chan struct{})
	m := &scriptModel{reply: func(ctx context.Context, n int) (*model.LLMResponse, error) {
		select {
		case <-release:
			return say("Ответ."), nil
		case <-ctx.Done():
			cancelled.Add(1)
			return nil, ctx.Err()
		}
	}}
	tts := newFakeTTS(t)
	texts := []string{"", "Алиса, вопрос"}
	var n atomic.Int32
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) {
		return texts[min(int(n.Add(1))-1, len(texts)-1)], 0
	}), tts.url, m)

	env.speakTurn(t, 1) // empty STT: the hub sends StopStream
	waitFor(t, "StopStream", func() bool { return env.station.count(isStopTTS) == 1 })
	env.speakTurn(t, 2) // the next turn is thinking
	waitFor(t, "the model is thinking", func() bool { return len(m.said()) == 1 })
	env.playbackFinished(t, true) // the first turn's echo
	time.Sleep(100 * time.Millisecond)
	if cancelled.Load() != 0 {
		t.Fatal("the echo of our own stop cancelled the next turn")
	}
	close(release)
	waitFor(t, "answer", env.station.hasLast)

	// but a real stop word does cancel: the echo counter is used up
	if got := env.h.c.snapshotSession(testDevice).ownStops.Load(); got != 0 {
		t.Fatalf("echo counter: %d", got)
	}
}

// A panic inside a turn stays within it: the station is alive, the turn closed, the next one answers.
// No agent: a nil dereference right in the reply goroutine (ADK catches its own panics).
func TestPanicInTurnKeepsHubAlive(t *testing.T) {
	m := &scriptModel{reply: answering("Я жива.")}
	tts := newFakeTTS(t)
	env := newReplyEnv(t, fakeSTT(t, func() (string, int) { return "Алиса, вопрос", 0 }), tts.url, m)
	ag := env.h.turn.agent
	env.h.turn.agent = nil
	env.speakTurn(t, 1)
	waitFor(t, "turn closed", func() bool { return env.station.count(isStopTTS) == 1 })
	env.h.turn.agent = ag
	env.speakTurn(t, 2)
	waitFor(t, "second answer", env.station.hasLast)
}
