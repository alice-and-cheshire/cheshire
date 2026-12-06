package speech

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/pcmle"
	"github.com/gorilla/websocket"
)

// fakeTTSUpgrade is the fake server's shared upgrader (the gorilla client by
// default sends no Origin, so CheckOrigin allows everything).
func fakeTTSUpgrade() websocket.Upgrader {
	return websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
}

// writePCM sends an int16 frame as a little-endian binary WS frame,
// exactly what a real vLLM-Omni sends.
func writePCM(t *testing.T, c *websocket.Conn, pcm []int16) {
	t.Helper()
	b := make([]byte, 2*len(pcm))
	for i, v := range pcm {
		binary.LittleEndian.PutUint16(b[2*i:], uint16(v))
	}
	if err := c.WriteMessage(websocket.BinaryMessage, b); err != nil {
		t.Errorf("fake server: PCM: %v", err)
	}
}

// readTTSInput reads the client's three opening frames (config, text,
// done) and hands them to the checks; the protocol fixes the handshake order.
func readTTSInput(t *testing.T, c *websocket.Conn) (map[string]any, string) {
	t.Helper()
	var cfg map[string]any
	if err := c.ReadJSON(&cfg); err != nil {
		t.Errorf("fake server: session.config: %v", err)
		return nil, ""
	}
	var in struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := c.ReadJSON(&in); err != nil || in.Type != "input.text" {
		t.Errorf("fake server: input.text: %v (type=%q)", err, in.Type)
		return cfg, ""
	}
	var done struct {
		Type string `json:"type"`
	}
	if err := c.ReadJSON(&done); err != nil || done.Type != "input.done" {
		t.Errorf("fake server: input.done: %v (type=%q)", err, done.Type)
	}
	return cfg, in.Text
}

// synthesize is one sentence in its own session, as the hub speaks it (speakOnce).
func synthesize(t *TTS, ctx context.Context, text string, onPCM func([]int16) error) error {
	sess, err := t.Session(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = sess.Close() }()
	return sess.Speak(ctx, text, samples(onPCM))
}

// samples is an S16LE receiver over a sample receiver: counting samples is easier for tests.
func samples(onPCM func([]int16) error) func([]byte) error {
	return func(b []byte) error {
		if len(b)%2 != 0 {
			return fmt.Errorf("odd S16LE: %d bytes", len(b))
		}
		return onPCM(pcmle.DecodeInt16(b))
	}
}

// TestTTSSynthesize is the happy path: the session.config contract (voice,
// split_granularity "none", stress), the text in one frame, PCM as int16
// past an unrelated JSON event, session.done as the end of the sentence.
func TestTTSSynthesize(t *testing.T) {
	cfgCh := make(chan map[string]any, 1)
	textCh := make(chan string, 1)
	up := fakeTTSUpgrade()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		cfg, text := readTTSInput(t, c)
		cfgCh <- cfg
		textCh <- text

		writePCM(t, c, []int16{1, -2, 30000})
		// An unrelated event between chunks: the client must
		// swallow it without breaking the stream.
		if err := c.WriteMessage(websocket.TextMessage, []byte(`{"type":"tts.chunk","seq":1}`)); err != nil {
			t.Errorf("fake server: event: %v", err)
		}
		writePCM(t, c, []int16{-32768, 32767})
		if err := c.WriteMessage(websocket.TextMessage, []byte(`{"type":"session.done"}`)); err != nil {
			t.Errorf("fake server: session.done: %v", err)
		}
	}))
	defer srv.Close()

	// httptest gives http://, so the scheme conversion is checked as well.
	s := NewTTS(srv.URL+"/v1/audio/speech/stream", "Eugene")
	var all []int16
	err := synthesize(s, context.Background(), "Привет!", func(p []int16) error {
		all = append(all, p...)
		return nil
	})
	if err != nil {
		t.Fatalf("Synthesize: %v", err)
	}

	select {
	case cfg := <-cfgCh:
		if cfg["type"] != "session.config" {
			t.Errorf("first frame %q, want session.config", cfg["type"])
		}
		if cfg["voice"] != "Eugene" {
			t.Errorf("voice %v, want Eugene", cfg["voice"])
		}
		if cfg["split_granularity"] != "none" {
			t.Errorf("split_granularity %v, want none: proxy buffering is not needed", cfg["split_granularity"])
		}
		if cfg["stress"] != true {
			t.Errorf("stress %v, want true (RUAccent stress marks)", cfg["stress"])
		}
		if cfg["language"] != "Russian" {
			t.Errorf("language %v, want Russian (the deployed proxy capitalises it and does not fill in an empty one, checked with tts-probe 2026-10-25)", cfg["language"])
		}
	case <-time.After(time.Second):
		t.Fatal("the server did not get session.config")
	}
	select {
	case text := <-textCh:
		if text != "Привет!" {
			t.Errorf("input.text %q, want %q", text, "Привет!")
		}
	case <-time.After(time.Second):
		t.Fatal("the server did not get input.text")
	}

	want := []int16{1, -2, 30000, -32768, 32767}
	if len(all) != len(want) {
		t.Fatalf("PCM: %d samples, want %d", len(all), len(want))
	}
	for i := range want {
		if all[i] != want[i] {
			t.Errorf("sample %d = %d, want %d (order/LE broken)", i, all[i], want[i])
		}
	}
}

// TestTTSErrorEvent: {"type":"error"} from the proxy is a turn error.
func TestTTSErrorEvent(t *testing.T) {
	up := fakeTTSUpgrade()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		readTTSInput(t, c)
		if err := c.WriteMessage(websocket.TextMessage, []byte(`{"type":"error","message":"the model speaks Russian only"}`)); err != nil {
			t.Errorf("fake server: error: %v", err)
		}
	}))
	defer srv.Close()

	s := NewTTS("ws://"+strings.TrimPrefix(srv.URL, "http://"), "")
	var got int
	err := synthesize(s, context.Background(), "test", func([]int16) error {
		got++
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "Russian only") {
		t.Fatalf("want an error with the proxy's text, got %v", err)
	}
	if got != 0 {
		t.Errorf("no PCM should have come after the error, %d chunks came", got)
	}
}

// TestTTSErrorNested: the OpenAI-style {"error":{"message":…}} is recognised
// too, since vLLM-Omni's format varies.
func TestTTSErrorNested(t *testing.T) {
	up := fakeTTSUpgrade()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		readTTSInput(t, c)
		_ = c.WriteMessage(websocket.TextMessage, []byte(`{"error":{"message":"gpu off","type":"server_error"}}`))
	}))
	defer srv.Close()

	s := NewTTS(srv.URL, "Eugene")
	err := synthesize(s, context.Background(), "test", func([]int16) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "gpu off") {
		t.Fatalf("want the proxy's nested error, got %v", err)
	}
}

// TestTTSONPCMError: a receiver error (the hub's audio stream went down) aborts
// synthesis instead of getting lost.
func TestTTSONPCMError(t *testing.T) {
	wantErr := errors.New("audio stream down")
	up := fakeTTSUpgrade()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		readTTSInput(t, c)
		writePCM(t, c, []int16{1, 2, 3})
		_ = c.WriteMessage(websocket.TextMessage, []byte(`{"type":"session.done"}`))
	}))
	defer srv.Close()

	s := NewTTS(srv.URL, "")
	err := synthesize(s, context.Background(), "test", func([]int16) error { return wantErr })
	if !errors.Is(err, wantErr) {
		t.Fatalf("want the receiver error (errors.Is), got %v", err)
	}
}

// TestTTSContextCancel: cancelling the turn breaks the connection at once;
// the server waits for the break, not for synthesis to end.
func TestTTSContextCancel(t *testing.T) {
	up := fakeTTSUpgrade()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		readTTSInput(t, c)
		// Hold the session until the client cancels the turn: r.Context()
		// ends precisely through the client's watcher breaking the connection.
		<-r.Context().Done()
	}))
	defer srv.Close()

	s := NewTTS(srv.URL, "")
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	err := synthesize(s, ctx, "долгий текст", func([]int16) error { return nil })
	if err == nil || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want context.DeadlineExceeded, got %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("the cancel took %v: the connection was not broken", time.Since(start))
	}
}

// TestTTSCancelBeforeWrite: a ctx cancelled in advance is an error before
// any exchange with the server.
func TestTTSCancelBeforeWrite(t *testing.T) {
	s := NewTTS("ws://127.0.0.1:1/v1/audio/speech/stream", "")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := synthesize(s, ctx, "тест", func([]int16) error { return nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want context.Canceled, got %v", err)
	}
}

// TestWSURL: http(s) becomes ws(s), ws/wss stay as they are.
func TestWSURL(t *testing.T) {
	cases := map[string]string{
		"http://h:80/v1": "ws://h:80/v1",
		"https://h/v1":   "wss://h/v1",
		"ws://h:8000/v1": "ws://h:8000/v1",
		"wss://h/v1":     "wss://h/v1",
		"httpx://h/v1":   "httpx://h/v1",
	}
	for in, want := range cases {
		if got := wsURL(in); got != want {
			t.Errorf("wsURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestTTSTrimsLeadingSilence: silence before speech is cut to leadHead+leadTail, the
// speech itself and pauses inside it arrive as they are.
func TestTTSTrimsLeadingSilence(t *testing.T) {
	up := fakeTTSUpgrade()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		readTTSInput(t, c)
		writePCM(t, c, make([]int16, 24000))                          // a second of silence
		writePCM(t, c, append(make([]int16, 100), 5000, 0, 0, -5000)) // a little more, then sound
		writePCM(t, c, make([]int16, 3000))                           // a pause inside speech
		_ = c.WriteMessage(websocket.TextMessage, []byte(`{"type":"session.done"}`))
	}))
	defer srv.Close()

	var all []int16
	err := synthesize(NewTTS(srv.URL, ""), context.Background(), "test", func(p []int16) error {
		all = append(all, p...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	lead := leadHead + leadTail
	if want := lead + 4 + 3000; len(all) != want {
		t.Fatalf("%d samples, want %d (100 ms of silence + speech + pause)", len(all), want)
	}
	if all[lead] != 5000 || all[lead+3] != -5000 {
		t.Fatalf("speech shifted: %v", all[lead:lead+4])
	}
}

func TestUtterances(t *testing.T) {
	short := "Включила."
	if got := Utterances(short, 120); len(got) != 1 || got[0] != short {
		t.Fatalf("short text gets cut: %q", got)
	}
	long := "Берлин — столица и крупнейший город Германии, примерно три целых семь десятых миллиона жителей. " +
		"Он стоит на реке Шпрее. Известен Бранденбургскими воротами, Музейным островом и Берлинской стеной."
	got := Utterances(long, 120)
	want := []string{
		"Берлин — столица и крупнейший город Германии, примерно три целых семь десятых миллиона жителей. Он стоит на реке Шпрее.",
		"Известен Бранденбургскими воротами, Музейным островом и Берлинской стеной.",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("Utterances:\n got %q\nwant %q", got, want)
	}
}

// TestTTSLongTextByUtterances: a long answer is several flushes in one session.
func TestTTSLongTextByUtterances(t *testing.T) {
	texts := make(chan string, 4)
	up := fakeTTSUpgrade()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		for {
			var msg struct{ Type, Text string }
			if c.ReadJSON(&msg) != nil {
				return
			}
			switch msg.Type {
			case "input.text":
				texts <- msg.Text
			case "input.done":
				writePCM(t, c, []int16{1000})
				_ = c.WriteMessage(websocket.TextMessage, []byte(`{"type":"session.done"}`))
			}
		}
	}))
	defer srv.Close()
	long := strings.Repeat("Это довольно длинное предложение про погоду в Берлине. ", 4)
	n := 0
	err := synthesize(NewTTS(srv.URL, ""), context.Background(), strings.TrimSpace(long), func(p []int16) error {
		n += len(p)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(texts) != 2 || n != 2 {
		t.Fatalf("%d flushes, %d samples, want two each", len(texts), n)
	}
}

// TestTTSFrameRules: a broken text frame and audio.done with "error": false
// are skipped, an odd-sized PCM frame aborts the sentence.
func TestTTSFrameRules(t *testing.T) {
	up := fakeTTSUpgrade()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		readTTSInput(t, c)
		_ = c.WriteMessage(websocket.TextMessage, []byte(`not json`))
		_ = c.WriteMessage(websocket.TextMessage, []byte(`{"type":"audio.done","error":false}`))
		writePCM(t, c, []int16{5000, -5000})
		_ = c.WriteMessage(websocket.BinaryMessage, []byte{1, 2, 3})
	}))
	defer srv.Close()

	var got []int16
	err := synthesize(NewTTS(srv.URL, ""), context.Background(), "test", func(p []int16) error {
		got = append(got, p...)
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "odd-sized PCM frame (3 bytes)") {
		t.Fatalf("want the odd frame error, got %v", err)
	}
	if len(got) != 2 || got[0] != 5000 || got[1] != -5000 {
		t.Fatalf("PCM before the error: %v", got)
	}
}
