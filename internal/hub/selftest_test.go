package hub

import (
	"context"
	"testing"
)

// The hub's speech runs the self-test (internal/hub/speechout); the UI overview shows its result and
// the phrase cache warmed up along with it.
func TestSelfTestInOverview(t *testing.T) {
	tts := newFakeTTS(t)
	heard := "Проверка связи, колонка слышит и говорит!"
	stt := fakeSTT(t, func() (string, int) { return heard, 0 })
	h := newTestHub(discardLog(), Config{TTSURL: tts.url, SpeachesURL: stt}, testRegistry(t))
	if ov := h.overview().Hub; ov.SelfTest != nil || ov.PhraseCache.Cached != 0 {
		t.Fatalf("before the check: %+v", ov)
	}
	if r := h.out.RunSelfTest(context.Background()); !r.OK || r.Heard != heard {
		t.Fatalf("self-test: %+v", r)
	}
	ov := h.overview().Hub
	if ov.SelfTest == nil || !ov.SelfTest.OK || ov.SelfTest.Heard != heard || ov.PhraseCache.Cached != ov.PhraseCache.Total ||
		ov.PhraseCache.Total != len(fixedPhrases()) || ov.PhraseCache.WarmedAt == nil {
		t.Fatalf("overview: %+v", ov)
	}
}
