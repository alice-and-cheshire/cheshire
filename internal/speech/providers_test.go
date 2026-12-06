package speech

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func pcmBytes(pcm []int16) []byte {
	b := make([]byte, 2*len(pcm))
	for i, v := range pcm {
		binary.LittleEndian.PutUint16(b[2*i:], uint16(v))
	}
	return b
}

func TestResamplerPassthroughAndRate(t *testing.T) {
	same := newResampler(24000, 24000)
	in := []int16{1, 2, 3}
	if got := same.push(in); len(got) != 3 || got[2] != 3 {
		t.Fatalf("an equal rate changes the sound: %v", got)
	}

	// 22050 → 24000 in chunks of different lengths: the output length is that of a whole resample, no seam.
	r := newResampler(22050, 24000)
	ramp := make([]int16, 22050)
	for i := range ramp {
		ramp[i] = int16(i % 1000)
	}
	var out []int16
	for i := 0; i < len(ramp); {
		n := min(1+i%777, len(ramp)-i)
		out = append(out, r.push(ramp[i:i+n])...)
		i += n
	}
	if d := len(out) - 24000; d < -2 || d > 2 {
		t.Fatalf("a second at 22050 Hz gave %d samples, want ~24000", len(out))
	}
	// A linear saw between the teeth is monotonic: a seam between chunks would jump back.
	for i := 1; i < 500; i++ {
		if out[i] < out[i-1] {
			t.Fatalf("jump at %d: %d → %d", i, out[i-1], out[i])
		}
	}

	down := newResampler(48000, 24000)
	if got := down.push([]int16{0, 10, 20, 30, 40, 50}); len(got) != 3 || got[1] != 20 {
		t.Fatalf("48 → 24 kHz: %v", got)
	}
}

func TestOpenAITTS(t *testing.T) {
	var got openAISpeechRequest
	var auth, path string
	want := []int16{100, -200, 300, -400, 500}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("body: %v", err)
		}
		w.Header().Set("Content-Type", "audio/pcm")
		raw := pcmBytes(want)
		// Chunks with an odd boundary: a sample is split between writes.
		f := w.(http.Flusher)
		for _, part := range [][]byte{raw[:3], raw[3:7], raw[7:]} {
			_, _ = w.Write(part)
			f.Flush()
		}
	}))
	defer srv.Close()

	s, err := NewOpenAITTS(srv.URL+"/v1/", "", "", "sk-test", 0).Session(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	var all []int16
	if err := s.Speak(context.Background(), "Привет.", samples(func(p []int16) error { all = append(all, p...); return nil })); err != nil {
		t.Fatalf("Speak: %v", err)
	}
	if path != "/v1/audio/speech" || auth != "Bearer sk-test" {
		t.Fatalf("path %q auth %q", path, auth)
	}
	if got.Model != DefaultOpenAITTSModel || got.Voice != DefaultOpenAITTSVoice || got.ResponseFormat != "pcm" || got.Input != "Привет." {
		t.Fatalf("request %+v", got)
	}
	if len(all) != len(want) {
		t.Fatalf("PCM %v, want %v", all, want)
	}
	for i := range want {
		if all[i] != want[i] {
			t.Fatalf("PCM %v, want %v", all, want)
		}
	}
	if ProviderName(NewOpenAITTS("http://x", "", "", "", 0)) != "openai" {
		t.Fatal("provider name")
	}
}

func TestOpenAITTSFullURLAndRate(t *testing.T) {
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		if r.Header.Get("Authorization") != "" {
			t.Error("there must be no header without a key")
		}
		_, _ = w.Write(pcmBytes(make([]int16, 12000))) // a second at the server's 12 kHz
	}))
	defer srv.Close()
	s, _ := NewOpenAITTS(srv.URL+"/api/audio/speech", "m", "v", "", 12000).Session(context.Background())
	n := 0
	if err := s.Speak(context.Background(), "x", samples(func(p []int16) error { n += len(p); return nil })); err != nil {
		t.Fatal(err)
	}
	if path != "/api/audio/speech" {
		t.Fatalf("the full URL got appended: %q", path)
	}
	if n < 23990 || n > 24000 {
		t.Fatalf("12 kHz → 24 kHz: %d samples", n)
	}
}

func TestOpenAITTSErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/mp3") {
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("ID3"))
			return
		}
		http.Error(w, `{"error":{"message":"bad voice"}}`, http.StatusBadRequest)
	}))
	defer srv.Close()
	s, _ := NewOpenAITTS(srv.URL, "", "", "", 0).Session(context.Background())
	err := s.Speak(context.Background(), "x", samples(func([]int16) error { return nil }))
	if err == nil || !strings.Contains(err.Error(), "HTTP 400") || !strings.Contains(err.Error(), "bad voice") {
		t.Fatalf("server error: %v", err)
	}
	s, _ = NewOpenAITTS(srv.URL+"/mp3", "", "", "", 0).Session(context.Background())
	if err := s.Speak(context.Background(), "x", samples(func([]int16) error { return nil })); err == nil || !strings.Contains(err.Error(), "PCM") {
		t.Fatalf("mp3 instead of PCM: %v", err)
	}
}

// A speech stream with provider settings: language, rate, model and key reach the server, PCM
// at another rate is resampled.
func TestTTSWithOptions(t *testing.T) {
	cfgCh := make(chan map[string]any, 1)
	authCh := make(chan string, 1)
	up := fakeTTSUpgrade()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authCh <- r.Header.Get("Authorization")
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		cfg, _ := readTTSInput(t, c)
		cfgCh <- cfg
		loud := make([]int16, 4800) // 0.1 s at 48 kHz
		for i := range loud {
			loud[i] = 10000
		}
		writePCM(t, c, loud)
		_ = c.WriteMessage(websocket.TextMessage, []byte(`{"type":"session.done"}`))
	}))
	defer srv.Close()

	tts := NewTTSWith(TTSOptions{URL: srv.URL, Language: "English", SampleRate: 48000, Model: "m", APIKey: "k"})
	n := 0
	if err := synthesize(tts, context.Background(), "Hi.", func(p []int16) error { n += len(p); return nil }); err != nil {
		t.Fatal(err)
	}
	cfg := <-cfgCh
	if cfg["language"] != "English" || cfg["sample_rate"] != float64(48000) || cfg["model"] != "m" {
		t.Fatalf("session.config %v", cfg)
	}
	if a := <-authCh; a != "Bearer k" {
		t.Fatalf("Authorization %q", a)
	}
	if n < 2390 || n > 2400 {
		t.Fatalf("48 → 24 kHz: %d samples", n)
	}

	// By default exactly what the hub has always sent: no model and no key.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authCh <- r.Header.Get("Authorization")
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		cfg, _ := readTTSInput(t, c)
		cfgCh <- cfg
		_ = c.WriteMessage(websocket.TextMessage, []byte(`{"type":"session.done"}`))
	}))
	defer srv2.Close()
	if err := synthesize(NewTTS(srv2.URL, ""), context.Background(), "x", func([]int16) error { return nil }); err != nil {
		t.Fatal(err)
	}
	cfg = <-cfgCh
	if _, has := cfg["model"]; has || cfg["sample_rate"] != float64(24000) || cfg["language"] != "Russian" {
		t.Fatalf("default session.config %v", cfg)
	}
	if a := <-authCh; a != "" {
		t.Fatalf("Authorization without a key %q", a)
	}
	if ProviderName(NewTTS(srv2.URL, "").Synthesizer()) != "stream" {
		t.Fatal("provider name")
	}
}

// An OpenAI-compatible server without the speaches fields: 400 on vad_filter/verbose_json, then the same
// request without them, and only like that from then on.
func TestSpeachesPlainFallback(t *testing.T) {
	var calls, verbose atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_ = r.ParseMultipartForm(1 << 20)
		if r.FormValue("vad_filter") != "" || r.FormValue("response_format") == "verbose_json" {
			verbose.Add(1)
			http.Error(w, `{"error":{"message":"Unrecognized request argument supplied: vad_filter"}}`, http.StatusBadRequest)
			return
		}
		if r.FormValue("response_format") != "json" || r.FormValue("language") != "de" {
			t.Errorf("plain request: %v", r.MultipartForm.Value)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"text": "hallo"})
	}))
	defer srv.Close()
	s := NewSpeaches(srv.URL, "whisper-1", "")
	s.Language, s.Prompt = "de", ""
	for range 2 {
		text, err := s.Transcribe(context.Background(), strings.NewReader("ogg"))
		if err != nil || text != "hallo" {
			t.Fatalf("Transcribe %q %v", text, err)
		}
	}
	if calls.Load() != 3 || verbose.Load() != 1 {
		t.Fatalf("%d requests, %d of them with speaches fields; want 3 and 1", calls.Load(), verbose.Load())
	}
}

// A 400 on the plain request too: the first error is returned (it has the real reason), the mode does not change.
func TestSpeachesPlainFallbackFails(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		http.Error(w, "model not found", http.StatusBadRequest)
	}))
	defer srv.Close()
	s := NewSpeaches(srv.URL, "nope", "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := s.Transcribe(ctx, strings.NewReader("ogg")); err == nil || !strings.Contains(err.Error(), "model not found") {
		t.Fatalf("error %v", err)
	}
	if s.plain.Load() || calls.Load() != 2 {
		t.Fatalf("plain %v, %d requests", s.plain.Load(), calls.Load())
	}
}

// TestOpenAITTSStreamErrors: a receiver error, a cut-off and a too long body, a dead server and a cancel
// mid-stream, each with its own text.
func TestOpenAITTSStreamErrors(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cut/audio/speech":
			w.Header().Set("Content-Length", "1000")
			_, _ = w.Write(pcmBytes([]int16{1, 2, 3}))
		case "/big/audio/speech":
			_, _ = w.Write(make([]byte, maxPCMBytes+2))
		case "/hang/audio/speech":
			_, _ = w.Write(pcmBytes([]int16{1, 2, 3}))
			w.(http.Flusher).Flush()
			<-release
		default:
			_, _ = w.Write(pcmBytes([]int16{1, 2, 3}))
		}
	}))
	defer srv.Close()
	defer close(release)
	speak := func(ctx context.Context, url string, onPCM func([]int16) error) error {
		s, _ := NewOpenAITTS(url, "", "", "", 0).Session(ctx)
		return s.Speak(ctx, "x", samples(onPCM))
	}
	ok := func([]int16) error { return nil }

	sink := errors.New("receiver down")
	if err := speak(context.Background(), srv.URL, func([]int16) error { return sink }); !errors.Is(err, sink) ||
		!strings.HasPrefix(err.Error(), "speech/openai-tts: PCM receiver: ") {
		t.Fatalf("receiver error: %v", err)
	}
	if err := speak(context.Background(), srv.URL+"/cut", ok); err == nil ||
		!strings.HasPrefix(err.Error(), "speech/openai-tts: read: ") {
		t.Fatalf("cut-off body: %v", err)
	}
	if err := speak(context.Background(), srv.URL+"/big", ok); err == nil ||
		err.Error() != "speech/openai-tts: PCM exceeded 8 MB" {
		t.Fatalf("PCM too long: %v", err)
	}
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	if err := speak(context.Background(), dead.URL, ok); err == nil ||
		!strings.HasPrefix(err.Error(), "speech/openai-tts: request: ") {
		t.Fatalf("dead server: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := speak(ctx, srv.URL+"/hang", func([]int16) error { cancel(); return nil }); !errors.Is(err, context.Canceled) ||
		!strings.HasPrefix(err.Error(), "speech/openai-tts: cancelled: ") {
		t.Fatalf("cancel mid-stream: %v", err)
	}
	cancel()
	if err := speak(ctx, srv.URL, ok); !errors.Is(err, context.Canceled) ||
		!strings.HasPrefix(err.Error(), "speech/openai-tts: cancelled: ") {
		t.Fatalf("cancel before the request: %v", err)
	}
}
