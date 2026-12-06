// selftest.go — the hub's voice self-test: every CHESHIRE_SELFTEST_INTERVAL (5 min) the hub
// synthesises a short phrase and recognises it. No stations, no people: a failure shows in the
// metrics (cheshire_hub_selftest_ok) and in the UI before someone asks a speaker and hears the error
// sound. The phrase cache (phrases.go) catches up at the same time: synthesis is alive, the right moment.
package speechout

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/provider"
	"github.com/alice-and-cheshire/cheshire/internal/rutext"
	"github.com/alice-and-cheshire/cheshire/internal/speech"

	"go.opentelemetry.io/otel/attribute"
)

// SelfTestPhrase — what the hub says to itself. No numbers or names: whisper writes them in various
// ways, and the text is what gets compared.
const SelfTestPhrase = "Проверка связи. Колонка слышит и говорит."

// selfTestMatch — the share of the phrase's words recognition must return: a case ending or a
// merged word must not fail the check, an empty or wrong text must.
const selfTestMatch = 0.75

// selfTestDelay — the first check after start: TTS and whisper in the cluster have time to come up
// together with the hub.
const selfTestDelay = 20 * time.Second

// selfTestTimeout — the ceiling of one whole check.
const selfTestTimeout = time.Minute

// llmCheckTimeout — the ceiling of the model check inside the self-test.
const llmCheckTimeout = 15 * time.Second

// SelfTest — the result of one self-test (the UI shows the latest). Error is shown verbatim, so the
// errors produced here are in Russian.
type SelfTest struct {
	At          time.Time
	OK          bool
	TTSOK       bool
	STTOK       bool
	RoundtripOK bool
	TTSMS       float64
	STTMS       float64
	Heard       string
	Error       string
	// Providers (docs/providers.md): who was checked, what is not configured (kind → variable).
	TTSProvider   string
	STTProvider   string
	LLMProvider   string
	NotConfigured map[string]string
	// LLMOK — the model answers a cheap check (key, server); nil means not checked.
	LLMOK *bool
	LLMMS float64
	// Warning — the check passed with a caveat (the model is not in the server's /models).
	Warning string
}

// selfTestState — the latest result; under mu.
type selfTestState struct {
	mu   sync.Mutex
	last *SelfTest
}

func (s *selfTestState) set(r SelfTest) {
	s.mu.Lock()
	s.last = &r
	s.mu.Unlock()
}

func (s *selfTestState) get() *SelfTest {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.last == nil {
		return nil
	}
	r := *s.last
	return &r
}

// LastSelfTest — the result of the latest self-test; nil if there has been none.
func (o *Out) LastSelfTest() *SelfTest { return o.selfTest.get() }

// StartSelfTest — the self-test in the background: the first after selfTestDelay, then every
// `every`; every 0 means off.
func (o *Out) StartSelfTest(ctx context.Context, every time.Duration) {
	if every <= 0 {
		return
	}
	go func() {
		wait := time.NewTimer(selfTestDelay)
		defer wait.Stop()
		select {
		case <-ctx.Done():
			return
		case <-wait.C:
		}
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			o.RunSelfTest(ctx)
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

// RunSelfTest — one check: synthesis → recognition → comparison, then warming the phrase cache. If
// synthesis is down, the phrase from the cache is recognised: STT is checked even then.
func (o *Out) RunSelfTest(ctx context.Context) SelfTest {
	ctx, cancel := context.WithTimeout(ctx, selfTestTimeout)
	defer cancel()
	ctx, span := o.tracer().Start(ctx, "selftest")
	defer span.End()
	r := SelfTest{At: time.Now().UTC(), TTSProvider: speech.ProviderName(o.tts), STTProvider: speech.ProviderName(o.stt),
		LLMProvider: o.llmProvider}
	if m := o.notConfigured; len(m) > 0 {
		r.NotConfigured = maps.Clone(m)
	}
	span.SetAttributes(attribute.String("cheshire.tts.provider", r.TTSProvider), attribute.String("cheshire.stt.provider", r.STTProvider))
	var errs []error

	errs = append(errs, o.testVoice(ctx, &r)...)
	r.RoundtripOK = r.TTSOK && r.STTOK && rutext.WordMatch(SelfTestPhrase, r.Heard) >= selfTestMatch
	if r.TTSOK && r.STTOK && !r.RoundtripOK {
		errs = append(errs, errors.New("распознано не то, что сказано")) // "heard something else": Russian, the UI shows SelfTest.Error verbatim
	}
	o.metrics.Features().RecordSelfTest(ctx, "roundtrip", r.RoundtripOK, time.Duration((r.TTSMS+r.STTMS)*float64(time.Millisecond)))
	r.OK = r.RoundtripOK
	// The model: key and server, without generation (no tokens spent).
	if o.llmCheck != nil {
		errs = append(errs, o.testLLM(ctx, &r))
		r.OK = r.OK && *r.LLMOK
	}
	if err := errors.Join(errs...); err != nil {
		r.Error = err.Error()
		spanError(span, err)
	}

	if r.TTSOK {
		if err := o.warmPhrases(ctx); err != nil {
			o.log.Warn("phrase cache: warm-up stopped", "err", err)
		}
	}
	cached, total, _ := o.phrases.stats()
	o.metrics.Features().SetPhraseCache(ctx, cached, total-cached)
	o.metrics.Features().SetSelfTestRun(ctx, time.Now())
	o.selfTest.set(r)

	level := o.log.Info
	if !r.OK {
		level = o.log.Warn
	}
	level("selftest", "ok", r.OK, "tts_ok", r.TTSOK, "stt_ok", r.STTOK, "llm_ok", r.LLMOK, "tts_ms", int(r.TTSMS),
		"stt_ms", int(r.STTMS), "llm_ms", int(r.LLMMS), "heard", r.Heard, "phrases_cached", cached, "phrases_total", total,
		"tts", r.TTSProvider, "stt", r.STTProvider, "llm", r.LLMProvider, "err", r.Error)
	return r
}

// testVoice — synthesises the self-test phrase and recognises it into r; if synthesis is down, the
// phrase from the cache is recognised. Errors are in stage order.
func (o *Out) testVoice(ctx context.Context, r *SelfTest) []error {
	var errs []error
	started := time.Now()
	pcm, err := o.synthesize(ctx, SelfTestPhrase)
	r.TTSMS = msSince(started)
	r.TTSOK = err == nil
	o.metrics.Features().RecordSelfTest(ctx, "tts", r.TTSOK, time.Since(started))
	if err != nil {
		errs = append(errs, err)
		pcm, _ = o.phrases.get(SelfTestPhrase)
	} else {
		o.phrases.put(SelfTestPhrase, pcm)
	}

	if len(pcm) == 0 {
		errs = append(errs, errors.New("stt: нет звука для проверки (синтез лежит, кэша нет)")) // "no audio to check: synthesis down, no cache"; shown in the UI
		o.metrics.Features().RecordSelfTest(ctx, "stt", false, 0)
		return errs
	}
	started = time.Now()
	heard, err := o.stt.Transcribe(ctx, bytes.NewReader(speech.WAV(pcm, BytesPerSecond/2)))
	r.STTMS = msSince(started)
	r.STTOK = err == nil
	o.metrics.Features().RecordSelfTest(ctx, "stt", r.STTOK, time.Since(started))
	if err != nil {
		errs = append(errs, err)
	}
	r.Heard = strings.TrimSpace(heard)
	return errs
}

// testLLM — a cheap model check into r (LLMOK, LLMMS, a caveat if the model is not in /models); the
// error is for the self-test result.
func (o *Out) testLLM(ctx context.Context, r *SelfTest) error {
	lctx, cancel := context.WithTimeout(ctx, llmCheckTimeout)
	started := time.Now()
	err := o.llmCheck(lctx)
	cancel()
	r.LLMMS = msSince(started)
	if errors.Is(err, provider.ErrModelNotListed) {
		r.Warning, err = "llm: "+err.Error(), nil
	}
	ok := err == nil
	r.LLMOK = &ok
	o.metrics.Features().RecordSelfTest(ctx, "llm", ok, time.Since(started))
	switch {
	case errors.Is(err, provider.ErrNotConfigured):
		return err // already "llm: provider not configured: set …"
	case err != nil:
		return fmt.Errorf("llm: %w", err)
	}
	return nil
}

func msSince(t time.Time) float64 { return float64(time.Since(t).Microseconds()) / 1000 }
