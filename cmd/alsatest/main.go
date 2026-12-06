// alsatest brings up the output: a sine through the same alsa package as the engine.
// Usage: alsatest [-freq 440] [-sec 2] [-device plug:default]
// The device that plays is heard by ear: whichever device beeps is the output.
package main

import (
	"flag"
	"log/slog"
	"math"
	"os"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/audio/alsa"
)

func main() {
	device := flag.String("device", "plug:default", "ALSA PCM (default/plug:default/dmixer…)")
	freq := flag.Float64("freq", 440, "Hz")
	secs := flag.Int("sec", 2, "duration")
	rate := flag.Int("rate", 24000, "sample rate (as in the engine)")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	lib, err := alsa.Open()
	if err != nil {
		log.Error("open", "err", err)
		os.Exit(1)
	}
	pb, err := lib.NewPlayback(alsa.Config{
		Device:       *device,
		Channels:     2,
		Rate:         *rate,
		PeriodFrames: 480, // 20 ms, like the engine mixer's chunks
		BufferFrames: *rate,
	})
	if err != nil {
		log.Error("playback open", "device", *device, "err", err)
		os.Exit(1)
	}
	defer func() { _ = pb.Close() }()

	log.Info("playing", "device", *device, "freq", *freq, "sec", *secs)
	// 20 ms buffer: like the engine mixer, any length works for Write.
	buf := make([]int16, 2*480)
	phase := 0.0
	step := 2 * math.Pi * *freq / float64(*rate)
	for t := 0; t < *secs*50; t++ {
		for i := 0; i < 480; i++ {
			v := int16(12000 * math.Sin(phase))
			buf[2*i], buf[2*i+1] = v, v
			phase += step
		}
		if err := pb.Write(buf); err != nil {
			log.Error("write", "err", err)
			os.Exit(1)
		}
	}
	log.Info("done", "device", *device)
	time.Sleep(100 * time.Millisecond)
}
