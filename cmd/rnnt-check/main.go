// rnnt-check runs local offline ASR on the full dynamic RNNT model.
// Used as a diagnostic before wiring the fallback into cheshire-hub.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/alice-and-cheshire/cheshire/internal/audio/rnnt"
	"github.com/alice-and-cheshire/cheshire/internal/audio/tflite"
	"github.com/alice-and-cheshire/cheshire/internal/pcmle"
)

func main() {
	dir := flag.String("dir", "", "directory of the full dynamic RNNT model")
	pcmPath := flag.String("pcm", "", "raw s16le mono 16 kHz")
	featuresPath := flag.String("features", "", "JSON [][]float32 of ready Kaldi fbank frames instead of PCM")
	libPath := flag.String("lib", "", "path to libtflite.so")
	debug := flag.Bool("debug", false, "print the top logits of the first joint calls")
	encoderOutput := flag.Int("encoder-output", 0, "encoder output index (0 or 2)")
	endpointFrame := flag.Int("endpoint-frame", 0, "limit the number of encoder frames before EOS (0 means all)")
	useEOU := flag.Bool("eou", false, "run the EOU graphs and print threshold diagnostics")
	eouOnly := flag.Bool("eou-only", false, "encoder and EOU only, no ASR decoder/joint")
	beamSize := flag.Int("beam", 7, "beam size (1 = greedy)")
	topK := flag.Int("top", 8, "frame top limit")
	flag.Parse()
	if *dir == "" || (*pcmPath == "" && *featuresPath == "") {
		fmt.Fprintln(os.Stderr, "-dir and -pcm or -features are required")
		os.Exit(2)
	}
	if err := run(*dir, *pcmPath, *featuresPath, *libPath, *debug, *encoderOutput, *endpointFrame, *useEOU, *eouOnly, *beamSize, *topK); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(dir, pcmPath, featuresPath, libPath string, debug bool, encoderOutput, endpointFrame int, useEOU, eouOnly bool, beamSize, topK int) error {
	var pcm []int16
	if featuresPath == "" {
		data, err := os.ReadFile(pcmPath)
		if err != nil {
			return err
		}
		if len(data)%2 != 0 {
			return fmt.Errorf("s16le: odd number of bytes")
		}
		pcm = pcmle.DecodeInt16(data)
	}
	lib, err := tflite.Open(libPath)
	if err != nil {
		return err
	}
	defer func() { _ = lib.Close() }()
	engine, err := rnnt.Open(lib, rnnt.Config{Dir: dir, BlankID: 1003, Debug: debug, EncoderOutput: encoderOutput, EndpointFrame: endpointFrame, UseEOU: useEOU || eouOnly, SkipASR: eouOnly, BeamSize: beamSize, FrameTopLimit: topK})
	if err != nil {
		return err
	}
	defer func() { _ = engine.Close() }()
	if useEOU || eouOnly {
		defer func() {
			results := engine.EOUResults()
			firstPre, firstEOU := -1, -1
			for _, result := range results {
				if firstPre < 0 && result.EOUHead >= 0.63 {
					firstPre = result.Frame
				}
				if firstEOU < 0 && result.EOUHead >= 0.84 {
					firstEOU = result.Frame
				}
			}
			fmt.Printf("EOU frames=%d first_0.63=%d first_0.84=%d\n", len(results), firstPre, firstEOU)
			for _, result := range results[:min(2, len(results))] {
				fmt.Printf("EOU frame=%d head=%.4f partial=%.4f agg=%.4f\n", result.Frame, result.EOUHead, result.Partial, result.Aggregation)
			}
			for _, result := range results {
				if result.Frame%50 == 0 {
					fmt.Printf("EOU frame=%d head=%.4f partial=%.4f agg=%.4f\n", result.Frame, result.EOUHead, result.Partial, result.Aggregation)
				}
			}
			for _, result := range results[max(0, len(results)-5):] {
				fmt.Printf("EOU frame=%d head=%.4f partial=%.4f agg=%.4f\n", result.Frame, result.EOUHead, result.Partial, result.Aggregation)
			}
		}()
	}
	if featuresPath != "" {
		data, err := os.ReadFile(featuresPath)
		if err != nil {
			return err
		}
		var frames [][]float32
		if err := json.Unmarshal(data, &frames); err != nil {
			return err
		}
		_, err = engine.PushFeatures(frames)
		if err != nil {
			return err
		}
		tail, err := engine.Flush()
		if err != nil {
			return err
		}
		fmt.Printf("FINAL %s\n", tail)
		return nil
	}
	for offset := 0; offset < len(pcm); offset += 1600 {
		end := min(offset+1600, len(pcm))
		text, err := engine.PushPCM(pcm[offset:end])
		if err != nil {
			return err
		}
		if text != "" {
			fmt.Printf("PARTIAL %s\n", text)
		}
	}
	text, err := engine.Flush()
	if err != nil {
		return err
	}
	fmt.Printf("FINAL %s\n", text)
	return nil
}
