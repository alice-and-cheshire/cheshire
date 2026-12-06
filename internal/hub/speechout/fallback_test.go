package speechout

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const (
	phraseListening = "Слушаю."
	phraseTimeUp    = "Время вышло."
)

// Synthesis is down, nothing in the cache: the error sound instead of silence, and the last marker.
func TestTTSDownPlaysEarcon(t *testing.T) {
	o := newOut(t, &fakeTTS{err: errTTSDown}, &fakeSTT{}, "", phraseListening)
	s := newFakeSession()
	res, err := o.Say(context.Background(), s, Utterance{Text: "Поставила."})
	if err == nil || res.Fallback != FallbackEarcon {
		t.Fatalf("replacement %q, error %v", res.Fallback, err)
	}
	if pcm, last := s.played(); !bytes.Equal(pcm, ErrorPCM) || !last {
		t.Fatalf("played %d bytes, last %v", len(pcm), last)
	}
	if got := o.Fallbacks(); got[FallbackEarcon] != 1 || got[FallbackCached] != 0 || got[FallbackGeneric] != 0 {
		t.Fatalf("replacement counters: %v", got)
	}
}

// A fixed phrase from the cache plays in the same voice even when synthesis is down.
func TestTTSDownPlaysCachedPhrase(t *testing.T) {
	o := newOut(t, &fakeTTS{err: errTTSDown}, &fakeSTT{}, "", phraseListening)
	cached := bytes.Repeat([]byte{7, 1}, 3000)
	o.phrases.put(phraseListening, cached)
	s := newFakeSession()
	res, err := o.Say(context.Background(), s, Utterance{Text: phraseListening})
	if res.Fallback != FallbackCached || err == nil {
		t.Fatalf("replacement %q, error %v", res.Fallback, err)
	}
	if pcm, last := s.played(); !bytes.Equal(pcm, cached) || !last {
		t.Fatalf("played %d bytes, the cache has %d", len(pcm), len(cached))
	}
}

// A live synthesis of a fixed phrase lands in the cache by itself; an arbitrary phrase does not.
func TestSpokenFixedPhraseIsCached(t *testing.T) {
	o := newOut(t, &fakeTTS{}, &fakeSTT{}, "", phraseListening)
	for _, text := range []string{phraseListening, "Произвольный ответ модели."} {
		if _, err := o.Say(context.Background(), newFakeSession(), Utterance{Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	if pcm, ok := o.phrases.get(phraseListening); !ok || len(pcm) != 3*960 {
		t.Fatalf("%d bytes in the cache, ok=%v", len(pcm), ok)
	}
	if _, ok := o.phrases.get("Произвольный ответ модели."); ok {
		t.Fatal("a non-fixed phrase in the cache")
	}
}

// A dynamic phrase without synthesis: the error sound and a generic phrase from the cache.
func TestDynamicPhraseFallsBackToGeneric(t *testing.T) {
	o := newOut(t, &fakeTTS{err: errTTSDown}, &fakeSTT{}, "", phraseTimeUp)
	generic := bytes.Repeat([]byte{3, 0}, 500)
	o.phrases.put(phraseTimeUp, generic)
	s := newFakeSession()
	res, _ := o.Say(context.Background(), s, Utterance{Text: "Время вышло: чай.", Generic: phraseTimeUp})
	want := append(append([]byte(nil), ErrorPCM...), generic...)
	if pcm, _ := s.played(); res.Fallback != FallbackGeneric || !bytes.Equal(pcm, want) {
		t.Fatalf("replacement %q: played %d bytes, want %d", res.Fallback, len(pcm), len(want))
	}
}

// The error sound already played before the phrase: it is not played a second time.
func TestErrorLeadIsNotRepeated(t *testing.T) {
	o := newOut(t, &fakeTTS{err: errTTSDown}, &fakeSTT{}, "")
	s := newFakeSession()
	res, _ := o.Say(context.Background(), s, Utterance{Text: "Не могу разобрать речь.", Lead: ErrorPCM})
	if pcm, _ := s.played(); res.Fallback != FallbackEarcon || !bytes.Equal(pcm, ErrorPCM) {
		t.Fatalf("replacement %q, played %d bytes", res.Fallback, len(pcm))
	}
}

// A closed session gets no replacement, and an empty answer closes the turn by dropping the live stream.
func TestClosedSessionAndSilence(t *testing.T) {
	o := newOut(t, &fakeTTS{}, &fakeSTT{}, "")
	closed := newFakeSession()
	closed.closed = true
	if res, err := o.Say(context.Background(), closed, Utterance{Text: "Поставила."}); !errors.Is(err, ErrSessionClosed) ||
		res.Fallback != "" || closed.stops != 1 || o.Fallbacks()[FallbackEarcon] != 0 {
		t.Fatalf("closed session: %+v %v, %d drops", res, err, closed.stops)
	}
	silent := newFakeSession()
	if res, err := newOut(t, &fakeTTS{}, &fakeSTT{}, "").Say(context.Background(), silent, Utterance{Text: "https://example.com"}); err != nil ||
		res.Frames != 0 || silent.stops != 1 {
		t.Fatalf("nothing to say: %+v %v, %d drops", res, err, silent.stops)
	}
	// A ready sound goes the same stream and the same queue.
	s := newFakeSession()
	if err := o.PlayPCM(context.Background(), s, ChimePCM); err != nil {
		t.Fatal(err)
	}
	if pcm, last := s.played(); !bytes.Equal(pcm, ChimePCM) || !last {
		t.Fatalf("sound: %d bytes, last %v", len(pcm), last)
	}
}

func TestPhraseCacheOnDisk(t *testing.T) {
	dir := t.TempDir()
	c := newPhraseCache(dir, "voice-a", []string{phraseTimeUp}, discardLog())
	if !c.wants(phraseTimeUp) || c.wants("Произвольный ответ модели.") {
		t.Fatal("wants: fixed phrases are wanted, others are not")
	}
	c.put(phraseTimeUp, []byte{1, 2, 3, 4})
	c.put("Произвольный ответ модели.", []byte{1, 2})
	if cached, total, _ := c.stats(); cached != 1 || total != 2 { // and the self-test phrase
		t.Fatalf("stats %d/%d", cached, total)
	}

	again := newPhraseCache(dir, "voice-a", []string{phraseTimeUp}, discardLog())
	if pcm, ok := again.get(phraseTimeUp); !ok || !bytes.Equal(pcm, []byte{1, 2, 3, 4}) {
		t.Fatalf("after a restart: %v %v", pcm, ok)
	}
	if _, ok := again.get("Произвольный ответ модели."); ok {
		t.Fatal("a non-fixed phrase in the cache")
	}
	// Another voice means other files: the cache does not speak in someone else's voice.
	other := newPhraseCache(dir, "voice-b", []string{phraseTimeUp}, discardLog())
	if _, ok := other.get(phraseTimeUp); ok {
		t.Fatal("a phrase of another voice")
	}
}

// The disk is not writable: the phrase stays in memory; a broken file on disk does not play as a fragment.
func TestPhraseCacheDiskTrouble(t *testing.T) {
	dir := t.TempDir()
	blocked := filepath.Join(dir, "file")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c := newPhraseCache(filepath.Join(blocked, "cache"), "v", []string{phraseTimeUp}, discardLog())
	c.put(phraseTimeUp, []byte{1, 2})
	c.put(phraseTimeUp, []byte{1, 2})
	if pcm, ok := c.get(phraseTimeUp); !ok || !bytes.Equal(pcm, []byte{1, 2}) {
		t.Fatalf("from memory: %v %v", pcm, ok)
	}

	odd := newPhraseCache(dir, "v", []string{phraseTimeUp}, discardLog())
	if err := os.WriteFile(filepath.Join(dir, odd.key(phraseTimeUp)+".pcm"), []byte{1, 2, 3}, 0o600); err != nil {
		t.Fatal(err)
	}
	odd = newPhraseCache(dir, "v", []string{phraseTimeUp}, discardLog())
	if _, ok := odd.get(phraseTimeUp); ok {
		t.Fatal("a sample fragment from disk would play")
	}
	if !odd.wants(phraseTimeUp) {
		t.Fatal("a broken file must leave the cache, and the phrase must be wanted again")
	}
}

// The self-test phrase stands where the owner put it: the warm-up goes in the owner's order.
func TestPhraseOrder(t *testing.T) {
	c := newPhraseCache("", "v", []string{"А.", SelfTestPhrase, "Б."}, discardLog())
	if got := c.missing(); len(got) != 3 || got[1] != SelfTestPhrase || got[2] != "Б." {
		t.Fatalf("order: %v", got)
	}
}

// The warm-up synthesises the missing phrases while TTS is alive.
func TestWarmPhrases(t *testing.T) {
	o := newOut(t, &fakeTTS{}, &fakeSTT{}, "", phraseListening, phraseTimeUp)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := o.warmPhrases(ctx); err != nil {
		t.Fatal(err)
	}
	if miss := o.phrases.missing(); len(miss) != 0 {
		t.Fatalf("not warmed up: %v", miss)
	}
	if cached, total, at := o.PhraseStats(); cached != 3 || total != 3 || at.IsZero() {
		t.Fatalf("stats %d/%d %v", cached, total, at)
	}
	dead := newOut(t, &fakeTTS{err: errTTSDown}, &fakeSTT{}, "", phraseListening)
	if dead.warmPhrases(ctx) == nil {
		t.Fatal("a warm-up without synthesis gave no error")
	}
}
