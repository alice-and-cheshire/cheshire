// ecapa-check runs the local ECAPA model and prints only the count and
// norm of the voiceprints, never the biometric values themselves.
package main

import (
	"flag"
	"fmt"
	"math"
	"os"

	"github.com/alice-and-cheshire/cheshire/internal/audio/ecapa"
	"github.com/alice-and-cheshire/cheshire/internal/audio/tflite"
	"github.com/alice-and-cheshire/cheshire/internal/pcmle"
)

func main() {
	dir := flag.String("dir", "/system/vendor/quasar/bio_lingware/tflite-online-ecapa-tdnn-frontend", "body/head directory")
	pcmPath := flag.String("pcm", "", "raw s16le mono 16 kHz")
	libPath := flag.String("lib", "", "path to libtflite.so")
	soakN := flag.Int("soak", 0, "N utterances of synthetic noise of different lengths through Utterance, RSS every 10")
	flag.Parse()
	if *soakN > 0 {
		if err := soak(*dir, *libPath, *soakN); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *pcmPath == "" {
		fmt.Fprintln(os.Stderr, "-pcm is required")
		os.Exit(2)
	}
	if err := run(*dir, *pcmPath, *libPath); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(dir, pcmPath, libPath string) error {
	data, err := os.ReadFile(pcmPath)
	if err != nil {
		return err
	}
	if len(data)%2 != 0 {
		return fmt.Errorf("s16le: odd number of bytes")
	}
	pcm := pcmle.DecodeInt16(data)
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
	count := 0
	for offset := 0; offset < len(pcm); offset += 1600 {
		end := min(offset+1600, len(pcm))
		embeddings, err := engine.PushPCM(pcm[offset:end])
		if err != nil {
			return err
		}
		for _, embedding := range embeddings {
			var sum float64
			for _, value := range embedding {
				sum += float64(value) * float64(value)
			}
			fmt.Printf("VOICEPRINT index=%d norm=%.6f\n", count, math.Sqrt(sum))
			count++
		}
	}
	fmt.Printf("TOTAL voiceprints=%d\n", count)
	return nil
}
