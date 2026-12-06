//go:build cgo && linux && arm

// yevil-check self-tests the yevil wrapper on the station: dlopen, the VQE config
// (preset cucumber), a VQE instance on silence, the full «Алиса» spotter chain
// (conf → multi_conf → create), feeding N chunks of silence and draining events,
// then an ordered teardown (spotter → multi_conf → VQE → config → lib).
// Runs as root (models and NPU). The result is exit code 0/1; useful after
// every firmware change to check the C API without taking the binary apart by hand.
//
// Build (from a Mac): make yevil-check
package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

func main() {
	libPath := flag.String("lib", yevil.DefaultLibPath, "path to libyandex_evil.so")
	modelsDir := flag.String("vqe-models", yevil.DefaultVQEModelsDir, "vqe_models directory")
	spotDir := flag.String("spotter-dir", yevil.DefaultSpotterAlisa, "spotter config directory")
	preset := flag.String("preset", yevil.DefaultVQEPreset, "VQE preset")
	multiPreset := flag.String("multi-preset", yevil.StockMultiConfPreset, "spotter MultiConf preset")
	channelsCSV := flag.String("channels", "", "comma-separated spotter channels (stock: cucumber 0,3,4; mini 0,4)")
	chunks := flag.Int("chunks", 20, "chunks of silence for the spotter (0 means create only)")
	flag.Parse()
	os.Exit(run(*libPath, *modelsDir, *spotDir, *preset, *multiPreset, *channelsCSV, *chunks))
}

func run(libPath, modelsDir, spotDir, preset, multiPreset, channelsCSV string, chunks int) (code int) {
	fail := func(what string, err error) int {
		fmt.Printf("FAIL %s: %v\n", what, err)
		return 1
	}
	printf := func(f string, a ...any) { fmt.Printf(f, a...) }

	// teardown in reverse order of creation; every step is printed
	// so that a crashing C function can be pinpointed.
	var (
		lib  *yevil.Library
		cfg  *yevil.VQEConfig
		vqe  *yevil.VQE
		conf *yevil.SpotterConf
		mc   *yevil.MultiConf
		sp   *yevil.Spotter
	)
	defer func() {
		for _, step := range []struct {
			name string
			fn   func() error
		}{
			{"spotter_destroy", func() error { return sp.Close() }},
			{"multi_conf_free", func() error { return mc.Close() }},
			{"conf_free (no-op after attach)", func() error { return conf.Close() }},
			{"YandexVqeC_Free", func() error { return vqe.Close() }},
			{"YandexVqeC_Config_Free", func() error { return cfg.Close() }},
			{"dlclose", func() error { return lib.Close() }},
		} {
			printf("teardown %s… ", step.name)
			if err := step.fn(); err != nil {
				printf("FAIL: %v\n", err)
				if code == 0 {
					code = 1
				}
				continue
			}
			printf("ok\n")
		}
	}()

	lib, err := yevil.Open(libPath)
	if err != nil {
		return fail("dlopen", err)
	}
	printf("dlopen %s: ok\n", libPath)

	// The event table from the library itself.
	printf("event_id_to_str / is_hit_or_subhit:\n")
	for ev := yevil.Event(0); ev <= 9; ev++ {
		printf("  %2d %-40s hit=%v\n", int(ev), lib.EventName(ev), lib.IsHitOrSubhit(ev))
	}

	// --- VQE ---
	cfg, err = lib.NewVQEConfig(preset)
	if err != nil {
		return fail("VQE config", err)
	}
	printf("VQE %q: chunk=%d, in=%d Hz, out=%d Hz, mics=%d, spk=%d, frame=%d\n", preset,
		cfg.InputChunkSize(), cfg.InputSamplingRate(), cfg.OutputSamplingRate(),
		cfg.MicsCount(), cfg.SpeakersCount(), cfg.ProcessingFrame())
	for _, t := range []yevil.OutputChannelType{yevil.OutputProcessedMic, yevil.OutputMixed,
		yevil.OutputLoopback, yevil.OutputAECSpeech, yevil.OutputOmniGain} {
		n, err := cfg.OutputChannelCount(t)
		if err != nil {
			return fail(fmt.Sprintf("channel count t=%d", int(t)), err)
		}
		printf("  out t=%d: %d channels\n", int(t), n)
	}

	vqe, err = lib.NewVQE(cfg, modelsDir)
	if err != nil {
		return fail("VQE instance", err)
	}
	mics := make([]float32, cfg.MicsCount()*cfg.InputChunkSize())
	spk := make([]float32, cfg.SpeakersCount()*cfg.InputChunkSize())
	for i := 0; i < 3; i++ { // a few chunks of silence
		if err := vqe.Process(mics, spk); err != nil {
			return fail("VQE Process (silence)", err)
		}
	}
	out, err := vqe.OutputChannel(yevil.OutputProcessedMic, 0)
	if err != nil {
		return fail("VQE output t=1 i=0", err)
	}
	printf("VQE Process ×3 (silence): output t=1 i=0 = %d samples, ok\n", len(out))
	if lib.HasMicHealth() {
		health, err := vqe.MicHealth()
		if err != nil {
			return fail("VQE mic health", err)
		}
		printf("VQE mic health: %v\n", health)
	}
	if lib.HasDoa() {
		doa, err := vqe.Doa()
		if err != nil {
			return fail("VQE DoA", err)
		}
		printf("VQE DoA: %.1f°\n", doa)
	}
	if lib.HasActiveZone() {
		zone, err := vqe.ActiveZone()
		if err != nil {
			return fail("VQE active zone", err)
		}
		printf("VQE active zone: %d\n", zone)
	}

	// --- Spotter ---
	conf, err = lib.ReadSpotterConf(spotDir)
	if err != nil {
		return fail("spotter_conf_read", err)
	}
	rate, err := conf.NativeSampleRate()
	if err != nil {
		return fail("spotter_conf_native_sample_rate", err)
	}
	printf("spotter %s: native rate=%d\n", spotDir, rate)

	mc, err = lib.NewMultiConf(multiPreset, true)
	if err != nil {
		return fail("multi_conf_create", err)
	}
	if err := mc.Attach(conf); err != nil {
		return fail("attach", err)
	}
	channels, err := parseChannels(channelsCSV, preset)
	if err != nil {
		return fail("spotter channels", err)
	}
	sp, err = lib.NewSpotter(mc, rate, channels)
	if err != nil {
		return fail("spotter_create_from_multi_conf", err)
	}
	printf("spotter created (channels %v, %d Hz, stock tail 1,0)\n", channels, rate)

	if chunks > 0 {
		pcm := make([]int16, len(channels)*512)
		events := map[yevil.Event]int{}
		for i := 0; i < chunks; i++ {
			consumed, err := sp.SubmitRawData(pcm)
			if err != nil {
				return fail("submit_raw_data (silence)", err)
			}
			if !consumed {
				printf("chunk %d: spotter queue full (rc=0)\n", i)
			}
			for {
				ev, ok, err := sp.NextEvent()
				if err != nil {
					return fail("get_next_event", err)
				}
				if !ok {
					break
				}
				events[ev]++
				printf("  EVENT %d (%s) hit=%v\n", int(ev), lib.EventName(ev), lib.IsHitOrSubhit(ev))
			}
		}
		printf("fed %d chunks of silence, event types: %d\n", chunks, len(events))
		if len(events) > 0 {
			printf("WARNING: no events are expected on silence\n")
		}
	}

	printf("OK: the yevil wrapper works, the firmware C API is available\n")
	return 0
}

func parseChannels(value, preset string) ([]int, error) {
	if value == "" {
		if preset == "yandexmini" {
			return []int{0, 4}, nil
		}
		return []int{0, 3, 4}, nil
	}
	parts := strings.Split(value, ",")
	out := make([]int, 0, len(parts))
	for _, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("bad channel %q", part)
		}
		out = append(out, n)
	}
	return out, nil
}
