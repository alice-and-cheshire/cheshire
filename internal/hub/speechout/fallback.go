// fallback.go — what plays when synthesis gave not a single frame. There is no second TTS engine
// (the owner's decision): the same phrase from the cache (phrases.go) if it is fixed; a generic
// phrase from the cache with the error sound if the phrase is dynamic («Таймер «чай» закончился» →
// «Таймер закончился»); otherwise just the error sound. Silence is worse: the person does not know
// whether they were heard.
package speechout

import (
	"context"
	"sync"
)

// fallbackCounts — synthesis replacements since the hub started, by kind (UI).
type fallbackCounts struct {
	mu sync.Mutex
	n  map[string]int
}

func (c *fallbackCounts) add(kind string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.n == nil {
		c.n = map[string]int{}
	}
	c.n[kind]++
}

func (c *fallbackCounts) snapshot() map[string]int {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := map[string]int{FallbackCached: 0, FallbackGeneric: 0, FallbackEarcon: 0}
	for k, v := range c.n {
		out[k] = v
	}
	return out
}

// What replaced synthesis (metric, the turn journal's tts_fallback).
const (
	FallbackCached  = "cached"
	FallbackGeneric = "generic"
	FallbackEarcon  = "earcon"
)

// fallback — a synthesis replacement in the already started stream w; "" means even that failed (the session is closed).
func (o *Out) fallback(ctx context.Context, sess Session, w *liveWriter, u Utterance) string {
	kind := ""
	if pcm, ok := o.phrases.get(u.Text); ok {
		if w.write(pcm) != nil {
			return ""
		}
		kind = FallbackCached
	} else if pcm, ok := o.phrases.get(u.Generic); ok {
		if w.write(ErrorPCM) != nil || w.write(pcm) != nil {
			return ""
		}
		kind = FallbackGeneric
	} else {
		// The error sound already played before the phrase (a recognition failure): no need for a second time.
		if !u.errorLead() && w.write(ErrorPCM) != nil {
			return ""
		}
		kind = FallbackEarcon
	}
	st := sess.Station()
	o.metrics.Features().AddTTSFallback(ctx, st.Name, kind)
	o.fallbacks.add(kind)
	o.log.WarnContext(ctx, "tts unavailable, fallback played", "device", st.DeviceID, "fallback", kind, "text", u.Text)
	return kind
}

// errorLead — the error sound already plays before the phrase.
func (u Utterance) errorLead() bool {
	return len(u.Lead) == len(ErrorPCM) && len(u.Lead) > 0 && &u.Lead[0] == &ErrorPCM[0]
}
