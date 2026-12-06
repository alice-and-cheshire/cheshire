package speech

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestSpeachesTranscribe is the happy path: the full multipart contract
// (file audio.ogg of type audio/ogg, model, language ru, prompt,
// Bearer key), parsing the OpenAI response.
func TestSpeachesTranscribe(t *testing.T) {
	const fakeOgg = "OggS-fake-contents"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/audio/transcriptions" {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer secret" {
			http.Error(w, "no key", http.StatusUnauthorized)
			return
		}
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f, hdr, err := r.FormFile("file")
		if err != nil {
			http.Error(w, "no file", http.StatusBadRequest)
			return
		}
		defer func() { _ = f.Close() }()
		b, _ := io.ReadAll(f)
		if string(b) != fakeOgg {
			http.Error(w, "wrong file", http.StatusBadRequest)
			return
		}
		if hdr.Filename != "audio.ogg" {
			http.Error(w, "filename "+hdr.Filename, http.StatusBadRequest)
			return
		}
		if ct := hdr.Header.Get("Content-Type"); ct != "audio/ogg" {
			http.Error(w, "wrong content-type: "+ct, http.StatusBadRequest)
			return
		}
		if r.FormValue("model") != "m1" {
			http.Error(w, "wrong model: "+r.FormValue("model"), http.StatusBadRequest)
			return
		}
		if r.FormValue("language") != "ru" {
			http.Error(w, "wrong language: "+r.FormValue("language"), http.StatusBadRequest)
			return
		}
		if r.FormValue("prompt") != DefaultPrompt {
			http.Error(w, "wrong prompt: "+r.FormValue("prompt"), http.StatusBadRequest)
			return
		}
		if r.FormValue("vad_filter") != "true" || r.FormValue("response_format") != "verbose_json" {
			http.Error(w, "vad_filter/response_format: "+r.FormValue("vad_filter")+"/"+r.FormValue("response_format"), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"text": "привет", "duration": 1.5, "language": "ru"})
	}))
	defer srv.Close()

	s := NewSpeaches(srv.URL+"/v1/", "m1", "secret") // a trailing slash must not break the URL
	text, err := s.Transcribe(context.Background(), strings.NewReader(fakeOgg))
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if text != "привет" {
		t.Fatalf("text %q, want %q", text, "привет")
	}
}

// TestSpeachesEmptyText: an empty transcript is not an error, the turn simply
// ends with "did not hear".
func TestSpeachesEmptyText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"text": ""})
	}))
	defer srv.Close()
	s := NewSpeaches(srv.URL, "m1", "")
	text, err := s.Transcribe(context.Background(), strings.NewReader("ogg"))
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if text != "" {
		t.Fatalf("text %q, want empty", text)
	}
}

// TestSpeachesHTTPError: the error carries the status and the response body; without the body
// there is no telling what happened to the pod.
func TestSpeachesHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "the model is asleep", http.StatusInternalServerError)
	}))
	defer srv.Close()
	s := NewSpeaches(srv.URL, "m1", "")
	_, err := s.Transcribe(context.Background(), strings.NewReader("ogg"))
	if err == nil {
		t.Fatal("want an error, got nil")
	}
	if !strings.Contains(err.Error(), "500") || !strings.Contains(err.Error(), "the model is asleep") {
		t.Fatalf("the error must carry the status and body: %v", err)
	}
}

// TestSpeachesContextDeadline: the turn's timeout from ctx must reach
// the request instead of hanging on a sleeping server.
func TestSpeachesContextDeadline(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(map[string]string{"text": "поздно"})
	}))
	defer srv.Close()
	s := NewSpeaches(srv.URL, "m1", "")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := s.Transcribe(ctx, strings.NewReader("ogg"))
	if err == nil {
		t.Fatal("want a deadline error, got nil")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want context.DeadlineExceeded, got %v", err)
	}
}

// TestSpeachesSegmentLoop: a decoder loop in a segment collapses into one sentence,
// a one-word loop is dropped.
func TestSpeachesSegmentLoop(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"text": "ignored", "segments": []map[string]any{
			{"text": " Алиса, громкость 40. Алиса, громкость 40. Алиса, громкость 40.", "compression_ratio": 5.1},
			{"text": " ты, ты, ты, ты, ты, ты", "compression_ratio": 9.0},
		}})
	}))
	defer srv.Close()
	text, err := NewSpeaches(srv.URL, "m1", "").Transcribe(context.Background(), strings.NewReader("ogg"))
	if err != nil {
		t.Fatal(err)
	}
	if text != "Алиса, громкость 40." {
		t.Fatalf("text %q", text)
	}
}

// TestSpeachesEchoRecheck: a prompt phrase in the answer means asking again without the prompt;
// if they differ in meaning the second answer is right, if they agree the first.
func TestSpeachesEchoRecheck(t *testing.T) {
	for _, tc := range []struct{ first, plain, want string }{
		{"Алиса, открой шторы в спальне.", "Продолжение следует...", "Продолжение следует..."},
		{"Алиса, открой шторы в спальне.", "Алиса, открой шторы в спальню.", "Алиса, открой шторы в спальне."},
		{"Алиса, включи подсветку в прихожей.", "Алиса, включи свет на кухне.", "Алиса, включи свет на кухне."},
		{"Алиса, какая погода в Праге на неделю?", "", ""},
		{"Алиса, громкость 70.", "Алиса, громкость 70.", "Алиса, громкость 70."},
	} {
		var prompts []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = r.ParseMultipartForm(1 << 20)
			p := r.FormValue("prompt")
			prompts = append(prompts, p)
			text := tc.first
			if p == "" {
				text = tc.plain
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"text": text, "segments": []map[string]any{{"text": text, "compression_ratio": 1.0}}})
		}))
		got, err := NewSpeaches(srv.URL, "m1", "").Transcribe(context.Background(), strings.NewReader("ogg"))
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("%q / %q: got %q, want %q", tc.first, tc.plain, got, tc.want)
		}
		if len(prompts) != 2 || prompts[0] != DefaultPrompt || prompts[1] != "" {
			t.Errorf("%q: requests with prompts %q, want DefaultPrompt and empty", tc.first, prompts)
		}
	}
}

// TestEchoesPrompt: frequent short commands are not asked again, prompt phrases
// and its baits are.
func TestEchoesPrompt(t *testing.T) {
	for text, want := range map[string]bool{
		"Алиса, громче.":                      false,
		"Алиса, какая погода?":                false,
		"Алиса, включи музыку.":               false,
		"Алиса, включи свет на кухне.":        false,
		"Алиса, выключи свет в прихожей.":     false,
		"Алиса, открой шторы.":                false,
		"Алиса, открой шторы в спальне.":      true,
		"Алиса, громкость 70.":                true,
		"Алиса, какая погода в Праге?":        true,
		"Какая погода в Праге на неделю.":     true,
		"Алиса, включи подсветку в прихожей.": true,
		"": false,
	} {
		if got := echoesPrompt(text, DefaultPrompt); got != want {
			t.Errorf("echoesPrompt(%q) = %v, want %v", text, got, want)
		}
	}
}

// TestSpeachesPromptLoopRechecked: a loop of a short prompt phrase is an echo too.
func TestSpeachesPromptLoopRechecked(t *testing.T) {
	loop := strings.Repeat("Алиса, громче. ", 15)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(1 << 20)
		text, ratio := loop, 9.5
		if r.FormValue("prompt") == "" {
			text, ratio = "", 0
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"text": text, "segments": []map[string]any{{"text": text, "compression_ratio": ratio}}})
	}))
	defer srv.Close()
	got, err := NewSpeaches(srv.URL, "m1", "").Transcribe(context.Background(), strings.NewReader("ogg"))
	if err != nil {
		t.Fatal(err)
	}
	if got != "" {
		t.Fatalf("prompt loop slipped through: %q", got)
	}
}
