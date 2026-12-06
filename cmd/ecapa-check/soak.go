package main

import (
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"strings"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/audio/ecapa"
	"github.com/alice-and-cheshire/cheshire/internal/audio/tflite"
)

// soak runs n utterances of different lengths through Utterance, as audiod sees them: the head gets
// a new sequence length each time. It prints the process RSS every 10 utterances, which shows
// whether the memory of re-planning the head levels off. The sound is synthetic (noise with
// an envelope): memory does not care about the content, and it holds no biometrics.
func soak(dir, libPath string, n int) error {
	lib, err := tflite.Open(libPath)
	if err != nil {
		return err
	}
	defer func() { _ = lib.Close() }()
	engine, err := ecapa.Open(lib, dir)
	if err != nil {
		return err
	}
	defer func() { _ = engine.Close() }()
	rng := rand.New(rand.NewPCG(1, 2))
	fmt.Printf("SOAK start rss_kb=%d\n", rssKB())
	for i := 1; i <= n; i++ {
		// 1-12 s: the whole range of audiod utterances (MaxMs 12 s), each with its own length T
		samples := 16000 + rng.IntN(11*16000)
		pcm := make([]int16, samples)
		for k := range pcm {
			env := 0.5 + 0.5*math.Sin(float64(k)/1600)
			pcm[k] = int16(env * 3000 * rng.NormFloat64())
		}
		start := time.Now()
		if _, err := engine.Utterance(pcm); err != nil {
			return fmt.Errorf("utterance %d (%d samples): %w", i, samples, err)
		}
		if i%10 == 0 {
			fmt.Printf("SOAK n=%d rss_kb=%d last_ms=%d len_s=%.1f\n", i, rssKB(), time.Since(start).Milliseconds(), float64(samples)/16000)
		}
	}
	return nil
}

func rssKB() int {
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return -1
	}
	for _, line := range strings.Split(string(data), "\n") {
		if v, ok := strings.CutPrefix(line, "VmRSS:"); ok {
			var kb int
			_, _ = fmt.Sscan(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(v), "kB")), &kb)
			return kb
		}
	}
	return -1
}
