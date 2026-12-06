// fbank-dump prints the log-fbank of the first PCM frames for comparison with Kaldi.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/audio/fbank"
	"github.com/alice-and-cheshire/cheshire/internal/pcmle"
)

func main() {
	pcmPath := flag.String("pcm", "", "raw s16le mono 16 kHz")
	flag.Parse()
	data, err := os.ReadFile(*pcmPath)
	if err != nil {
		panic(err)
	}
	pcm := pcmle.DecodeInt16(data)
	computer, err := fbank.New(fbank.Config{SampleRate: 16000, FrameLength: 20 * time.Millisecond, FrameShift: 10 * time.Millisecond,
		NumBins: 80, Preemphasis: 0.97, Dither: 0.001, RemoveDC: true, SnipEdges: true})
	if err != nil {
		panic(err)
	}
	frames := computer.PushPCM(pcm)
	if err := json.NewEncoder(os.Stdout).Encode(frames); err != nil {
		panic(err)
	}
	fmt.Fprintln(os.Stderr, "frames:", len(frames))
}
