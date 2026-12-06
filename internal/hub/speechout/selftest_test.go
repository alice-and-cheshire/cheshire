package speechout

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/provider"
)

func TestSelfTestRoundtrip(t *testing.T) {
	heard := "Проверка связи, колонка слышит и говорит!"
	o := newOut(t, &fakeTTS{}, &fakeSTT{heard: heard}, "", phraseListening)
	if o.LastSelfTest() != nil {
		t.Fatal("a result before the check")
	}
	r := o.RunSelfTest(context.Background())
	if !r.OK || !r.TTSOK || !r.STTOK || !r.RoundtripOK || r.Heard != heard {
		t.Fatalf("self-test: %+v", r)
	}
	if got := o.LastSelfTest(); got == nil || !got.OK {
		t.Fatalf("result not saved: %+v", got)
	}
	// The phrase cache was warmed up together with the check.
	if miss := o.phrases.missing(); len(miss) != 0 {
		t.Fatalf("cache not warmed up: %v", miss)
	}
}

// Recognised the wrong thing: synthesis and STT are alive, but the check is not.
func TestSelfTestMismatch(t *testing.T) {
	o := newOut(t, &fakeTTS{}, &fakeSTT{heard: "Субтитры сделал кто-то."}, "")
	r := o.RunSelfTest(context.Background())
	if r.OK || !r.TTSOK || !r.STTOK || r.RoundtripOK || r.Error == "" {
		t.Fatalf("self-test: %+v", r)
	}
}

// Synthesis is down: STT is checked with the phrase from the cache.
func TestSelfTestWithoutTTSUsesCache(t *testing.T) {
	stt := &fakeSTT{heard: SelfTestPhrase}
	o := newOut(t, &fakeTTS{err: errTTSDown}, stt, "")
	r := o.RunSelfTest(context.Background())
	if r.TTSOK || r.STTOK || stt.calls.Load() != 0 {
		t.Fatalf("without synthesis and cache: %+v, stt %d", r, stt.calls.Load())
	}
	o.phrases.put(SelfTestPhrase, make([]byte, 4800))
	r = o.RunSelfTest(context.Background())
	if r.TTSOK || !r.STTOK || r.RoundtripOK || stt.calls.Load() != 1 {
		t.Fatalf("from the cache: %+v, stt %d", r, stt.calls.Load())
	}

	down := newOut(t, &fakeTTS{err: errTTSDown}, &fakeSTT{err: errors.New("stt: 502 Bad Gateway")}, "")
	down.phrases.put(SelfTestPhrase, make([]byte, 4800))
	if r := down.RunSelfTest(context.Background()); r.STTOK || r.Error == "" {
		t.Fatalf("STT is down: %+v", r)
	}
}

// The self-test names the providers and checks the model: a model failure fails the check, a model
// missing from /models is a caveat.
func TestSelfTestLLMCheck(t *testing.T) {
	var llmErr error
	o := New(Config{Log: discardLog(), Tracer: newOut(t, nil, nil, "").tracer,
		TTS: &fakeTTS{name: "stream"}, STT: &fakeSTT{heard: SelfTestPhrase, name: "openai"},
		LLMProvider: "anthropic", LLMCheck: func(context.Context) error { return llmErr }})

	r := o.RunSelfTest(context.Background())
	if !r.OK || r.LLMOK == nil || !*r.LLMOK || r.LLMProvider != "anthropic" || r.TTSProvider != "stream" || r.STTProvider != "openai" {
		t.Fatalf("all alive: %+v", r)
	}
	llmErr = errors.New("401 invalid x-api-key")
	r = o.RunSelfTest(context.Background())
	if r.OK || *r.LLMOK || !r.RoundtripOK || !strings.Contains(r.Error, "llm: 401") {
		t.Fatalf("the model refuses: %+v", r)
	}
	llmErr = fmt.Errorf("%w: %q", provider.ErrModelNotListed, "m")
	r = o.RunSelfTest(context.Background())
	if !r.OK || !*r.LLMOK || r.Warning == "" {
		t.Fatalf("the model is not in the list: %+v", r)
	}
	llmErr = fmt.Errorf("llm: %w: set LLM_API_KEY", provider.ErrNotConfigured)
	r = o.RunSelfTest(context.Background())
	if r.OK || *r.LLMOK || strings.Contains(r.Error, "llm: llm:") {
		t.Fatalf("the model is not configured: %+v", r)
	}
}

// Unconfigured providers: the self-test says which variables are missing.
func TestSelfTestNotConfigured(t *testing.T) {
	missing := map[string]string{"stt": "STT_URL", "tts": "TTS_URL"}
	o := New(Config{Log: discardLog(), Tracer: newOut(t, nil, nil, "").tracer, NotConfigured: missing,
		TTS: &fakeTTS{err: fmt.Errorf("%w: set TTS_URL", provider.ErrNotConfigured), name: "none"},
		STT: &fakeSTT{err: fmt.Errorf("%w: set STT_URL", provider.ErrNotConfigured), name: "none"}})
	r := o.RunSelfTest(context.Background())
	if r.OK || r.TTSOK || r.TTSProvider != "none" || r.NotConfigured["tts"] != "TTS_URL" || r.NotConfigured["stt"] != "STT_URL" ||
		!strings.Contains(r.Error, "set TTS_URL") {
		t.Fatalf("not configured: %+v", r)
	}
	missing["llm"] = "LLM_API_KEY" // the result keeps its own copy
	if _, ok := o.LastSelfTest().NotConfigured["llm"]; ok {
		t.Fatal("the result shares the map with the settings")
	}
}

// The background self-test: every 0 means off; if ctx ended before the first, there is none.
func TestStartSelfTest(t *testing.T) {
	o := newOut(t, &fakeTTS{}, &fakeSTT{heard: SelfTestPhrase}, "")
	o.StartSelfTest(context.Background(), 0)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	o.StartSelfTest(ctx, time.Minute)
	time.Sleep(20 * time.Millisecond)
	if o.LastSelfTest() != nil {
		t.Fatal("a self-test without a schedule")
	}
}
