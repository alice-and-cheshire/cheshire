// phrases.go — the fixed-phrase cache: what the hub says without the model («Слушаю.», «Время
// вышло.», «Будильник отложен на пять минут.»; the hub owns the list, Config.Phrases) is
// synthesised while TTS is up and kept as a PCM file on the hub's PVC. When synthesis is down, the
// phrase plays from the cache (fallback.go): in the same voice rather than silence.
//
// The file key is a hash of the voice and the text: change TTS_VOICE and the old files are simply
// not found rather than playing in someone else's voice. An empty directory means a memory-only
// cache (tests, local runs).
package speechout

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/fsx"
	"github.com/alice-and-cheshire/cheshire/internal/rutext"
)

// phraseCache — PCM of the fixed phrases (24 kHz S16LE mono, like the live stream).
type phraseCache struct {
	dir   string
	voice string
	log   *slog.Logger
	// all — the fixed phrases in order (the owner's phrases and the self-test phrase); fixed — the
	// same as a set.
	all   []string
	fixed map[string]bool

	mu      sync.Mutex
	mem     map[string][]byte // key → PCM already read or synthesised
	onDisk  map[string]bool   // key → the file exists (scanned at start and on writes)
	warmAt  time.Time         // the last warm-up
	warnedW bool              // a disk write error is logged once
}

// newPhraseCache — the cache of phrases; the self-test phrase (the recognition check sound for when
// synthesis is down) is always in it: the owner puts it at its own place in the list
// (SelfTestPhrase), otherwise it is last.
func newPhraseCache(dir, voice string, phrases []string, log *slog.Logger) *phraseCache {
	c := &phraseCache{dir: dir, voice: voice, log: log, all: append([]string(nil), phrases...),
		fixed: map[string]bool{}, mem: map[string][]byte{}, onDisk: map[string]bool{}}
	if !slices.Contains(c.all, SelfTestPhrase) {
		c.all = append(c.all, SelfTestPhrase)
	}
	for _, p := range c.all {
		c.fixed[p] = true
	}
	if dir != "" {
		entries, err := os.ReadDir(dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Warn("phrase cache: directory unreadable", "dir", dir, "err", err)
		}
		for _, e := range entries {
			if k, ok := strings.CutSuffix(e.Name(), ".pcm"); ok {
				c.onDisk[k] = true
			}
		}
	}
	return c
}

func (c *phraseCache) key(text string) string {
	sum := sha256.Sum256([]byte(c.voice + "\x00" + text))
	return hex.EncodeToString(sum[:16])
}

// wants — the phrase is worth saving: it is fixed and not there yet.
func (c *phraseCache) wants(text string) bool {
	if c == nil || !c.fixed[text] {
		return false
	}
	k := c.key(text)
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.mem[k] == nil && !c.onDisk[k]
}

// get — the phrase's PCM; false if it is neither in memory nor on disk.
func (c *phraseCache) get(text string) ([]byte, bool) {
	if c == nil || text == "" {
		return nil, false
	}
	k := c.key(text)
	c.mu.Lock()
	pcm, disk := c.mem[k], c.onDisk[k]
	c.mu.Unlock()
	if pcm != nil {
		return pcm, true
	}
	if !disk || c.dir == "" {
		return nil, false
	}
	data, err := os.ReadFile(filepath.Join(c.dir, k+".pcm"))
	if err != nil || len(data) == 0 || len(data)%2 != 0 {
		c.mu.Lock()
		delete(c.onDisk, k)
		c.mu.Unlock()
		return nil, false
	}
	c.mu.Lock()
	c.mem[k] = data
	c.mu.Unlock()
	return data, true
}

// put — a fixed phrase's PCM into memory and onto disk. The write is atomic: a truncated file would
// play as a fragment.
func (c *phraseCache) put(text string, pcm []byte) {
	if c == nil || !c.fixed[text] || len(pcm) == 0 {
		return
	}
	k := c.key(text)
	c.mu.Lock()
	c.mem[k] = pcm
	c.mu.Unlock()
	if c.dir == "" {
		return
	}
	if err := fsx.WriteFileAtomic(filepath.Join(c.dir, k+".pcm"), pcm); err != nil {
		c.mu.Lock()
		warned := c.warnedW
		c.warnedW = true
		c.mu.Unlock()
		if !warned {
			c.log.Warn("phrase cache: cannot write to disk, keeping phrases in memory", "dir", c.dir, "err", err)
		}
		return
	}
	c.mu.Lock()
	c.onDisk[k] = true
	c.mu.Unlock()
}

// missing — fixed phrases not there yet.
func (c *phraseCache) missing() []string {
	var out []string
	for _, p := range c.all {
		if c.wants(p) {
			out = append(out, p)
		}
	}
	return out
}

// stats — how many phrases of how many are in the cache, and when it last caught up.
func (c *phraseCache) stats() (cached, total int, warmAt time.Time) {
	miss := len(c.missing())
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.all) - miss, len(c.all), c.warmAt
}

// warmPhrases — synthesises the phrases missing from the cache. The first error stops the warm-up:
// TTS is down, and the rest catches up next time (the self-test, selftest.go).
func (o *Out) warmPhrases(ctx context.Context) error {
	c := o.phrases
	if c == nil {
		return nil
	}
	defer func() {
		c.mu.Lock()
		c.warmAt = time.Now()
		c.mu.Unlock()
	}()
	for _, text := range c.missing() {
		pcm, err := o.synthesize(ctx, text)
		if err != nil {
			return err
		}
		c.put(text, pcm)
	}
	return nil
}

// synthesize — the whole phrase into PCM, bypassing stations (cache, self-test). Its errors end up
// in the self-test result the UI shows, so they are in Russian.
func (o *Out) synthesize(ctx context.Context, text string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	tts, err := o.tts.Session(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tts.Close() }()
	var out []byte
	err = tts.Speak(ctx, rutext.Speech(text), func(pcm []byte) error {
		out = append(out, pcm...)
		return nil
	})
	if err == nil && len(out) == 0 {
		err = errors.New("tts: синтез без звука") // "synthesis returned no audio": reaches SelfTest.Error, which the UI shows
	}
	return out, err
}
