// alice-models inventories and safely checks all of Alice's models on the station.
//
// Without -load it only reads headers and metadata. With -load each Kaldi/VPMN
// spotter bundle is created through libyandex_evil and each TFLite model through
// libtflite, then freed right away. Nothing is added to the realtime audio
// path: the ABI and resources are checked first, features are turned on separately.
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/alice-and-cheshire/cheshire/internal/audio/models"
	"github.com/alice-and-cheshire/cheshire/internal/audio/tflite"
	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
	"github.com/alice-and-cheshire/cheshire/internal/pcmle"
)

type report struct {
	Spotters int
	TFLite   int
	Failures int
}

type tfliteModelLibrary interface {
	ReadModel(path string) (*tflite.Model, error)
	NewModel(path string) (*tflite.Model, error)
	NewModelWithResolver(path, tag string, xnnpack, nnapi bool) (*tflite.Model, error)
}

func main() {
	staticRoot := flag.String("root", "/system/vendor/quasar", "root of the stock models")
	dynamicRoot := flag.String("data", "/data/quasar/data", "root of the dynamically downloaded models")
	load := flag.Bool("load", false, "create and free every model, not only find the files")
	kind := flag.String("kind", "", "when loading, limit to one model kind (age, asr, activation, …)")
	pcmPath := flag.String("pcm", "", "raw s16le 16 kHz: feed it to the selected spotters and show the events")
	interpreter := flag.Bool("interpreter", false, "experiment: create a generic TFLite interpreter, not only ReadModel")
	resolverTag := flag.String("resolver", "", "tag of the vendor TFLite custom op resolver")
	xnnpack := flag.Bool("xnnpack", false, "enable the XNNPACK delegate on the custom op resolver")
	nnapi := flag.Bool("nnapi", false, "enable the NNAPI delegate on the custom op resolver")
	yevilLib := flag.String("yevil-lib", "", "path to libyandex_evil.so")
	tfliteLib := flag.String("tflite-lib", "", "path to libtflite.so")
	multiPreset := flag.String("multi-preset", yevil.StockMultiConfPreset, "spotter MultiConf preset")
	flag.Parse()

	inventory := models.Scan([]string{*staticRoot}, []string{*dynamicRoot})
	for _, model := range inventory.Models {
		fmt.Printf("FOUND %-22s %-12s %9d %s\n", model.Kind, model.Format, model.Size, model.Path)
	}
	for _, issue := range inventory.Issues {
		fmt.Printf("ISSUE %v\n", issue)
	}
	fmt.Printf("SUMMARY models=%d spotter_bundles=%d issues=%d\n",
		len(inventory.Models), len(inventory.Spotters), len(inventory.Issues))
	if !*load {
		if len(inventory.Issues) > 0 {
			os.Exit(1)
		}
		return
	}

	r := report{}
	var pcm []int16
	var err error
	if *pcmPath != "" {
		pcm, err = readPCM(*pcmPath)
		if err != nil {
			fmt.Printf("FAIL read pcm: %v\n", err)
			os.Exit(1)
		}
	}
	var selected []models.SpotterBundle
	for _, bundle := range inventory.Spotters {
		if needsSpotter(bundle) && (*kind == "" || bundleHasKind(bundle, models.Kind(*kind))) {
			selected = append(selected, bundle)
		}
	}
	if len(selected) > 0 {
		ylib, err := yevil.Open(*yevilLib)
		if err != nil {
			fmt.Printf("FAIL open yevil: %v\n", err)
			os.Exit(1)
		}
		for _, bundle := range selected {
			r.Spotters++
			if err := loadSpotter(ylib, bundle, *multiPreset, pcm); err != nil {
				r.Failures++
				fmt.Printf("FAIL spotter %s: %v\n", bundle.Dir, err)
			} else {
				fmt.Printf("OK spotter %s\n", bundle.Dir)
			}
		}
		if err := ylib.Close(); err != nil {
			r.Failures++
			fmt.Printf("FAIL close yevil: %v\n", err)
		}
	}

	var selectedTFLite []models.Model
	for _, model := range inventory.Models {
		if model.Format == models.FormatTFLite && (*kind == "" || model.Kind == models.Kind(*kind)) {
			selectedTFLite = append(selectedTFLite, model)
		}
	}
	if len(selectedTFLite) > 0 {
		tflib, err := tflite.Open(*tfliteLib)
		if err != nil {
			r.Failures++
			fmt.Printf("FAIL open tflite: %v\n", err)
		} else {
			for _, model := range selectedTFLite {
				r.TFLite++
				tag := *resolverTag
				if tag == "auto" {
					tag = automaticResolver(model)
				}
				m, err := newTFLiteModel(tflib, model.Path, tag, *interpreter, *xnnpack, *nnapi)
				if err != nil {
					r.Failures++
					fmt.Printf("FAIL tflite %s: %v\n", model.Path, err)
					continue
				}
				if *interpreter || *resolverTag != "" {
					fmt.Printf("OK tflite %s inputs=%v outputs=%v\n", model.Path, m.Inputs(), m.Outputs())
				} else {
					fmt.Printf("OK tflite %s (FlatBuffer and weights loaded)\n", model.Path)
				}
				if err := m.Close(); err != nil {
					r.Failures++
					fmt.Printf("FAIL close tflite %s: %v\n", model.Path, err)
				}
			}
			if err := tflib.Close(); err != nil {
				r.Failures++
				fmt.Printf("FAIL close tflite library: %v\n", err)
			}
		}
	}
	fmt.Printf("LOADED spotters=%d tflite=%d failures=%d\n", r.Spotters, r.TFLite, r.Failures)
	if r.Failures > 0 || len(inventory.Issues) > 0 {
		os.Exit(1)
	}
}

func automaticResolver(model models.Model) string {
	switch model.Kind {
	case models.KindAge, models.KindGender:
		return "clf"
	case models.KindVoiceProfile:
		return "next"
	case models.KindCounteractivation:
		return "COUNTERACTIVATION"
	case models.KindNoiseReducer:
		return "VQE_GTCRN"
	case models.KindUltrasound:
		return "VQE_UD"
	case models.KindASR:
		return "FULL"
	case models.KindCommand:
		return "SPOTTER_ACTIVATION"
	default:
		return ""
	}
}

func newTFLiteModel(lib tfliteModelLibrary, path, resolverTag string, interpreter, xnnpack, nnapi bool) (*tflite.Model, error) {
	if resolverTag != "" {
		return lib.NewModelWithResolver(path, resolverTag, xnnpack, nnapi)
	}
	if interpreter {
		return lib.NewModel(path)
	}
	return lib.ReadModel(path)
}

// needsSpotter skips directories where flags.txt describes only TFLite features
// (counteractivation). spotterRecognizer is the exception: its TFLite runs
// through the NPU/resolver of libyandex_evil, not as a standalone classifier.
func needsSpotter(bundle models.SpotterBundle) bool {
	for _, model := range bundle.Models {
		if model.Format == models.FormatKaldiNnet3 || model.Format == models.FormatVPMN ||
			strings.Contains(model.Path, "spotterRecognizer") {
			return true
		}
	}
	return false
}

func loadSpotter(lib *yevil.Library, bundle models.SpotterBundle, preset string, pcm []int16) error {
	conf, err := lib.ReadSpotterConf(bundle.Dir)
	if err != nil {
		return err
	}
	attached := false
	defer func() {
		if !attached {
			_ = conf.Close()
		}
	}()
	rate, err := conf.NativeSampleRate()
	if err != nil {
		return err
	}
	mc, err := lib.NewMultiConf(preset, isActivation(bundle))
	if err != nil {
		return err
	}
	defer func() { _ = mc.Close() }()
	if err := mc.Attach(conf); err != nil {
		return err
	}
	attached = true
	channels := spotterChannels(bundle, preset)
	sp, err := lib.NewSpotter(mc, rate, channels)
	if err != nil {
		return err
	}
	if len(pcm) > 0 {
		if err := feedSpotter(lib, sp, pcm, len(channels)); err != nil {
			_ = sp.Close()
			return err
		}
	}
	return sp.Close()
}

func readPCM(path string) ([]int16, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data)%2 != 0 {
		return nil, fmt.Errorf("s16le: odd number of bytes")
	}
	return pcmle.DecodeInt16(data), nil
}

func feedSpotter(lib *yevil.Library, sp *yevil.Spotter, pcm []int16, channels int) error {
	const frame = 512
	interleaved := make([]int16, frame*channels)
	for offset := 0; offset < len(pcm); offset += frame {
		n := min(frame, len(pcm)-offset)
		for i := 0; i < n; i++ {
			for ch := 0; ch < channels; ch++ {
				interleaved[i*channels+ch] = pcm[offset+i]
			}
		}
		if _, err := sp.SubmitRawData(interleaved[:n*channels]); err != nil {
			return err
		}
		for {
			ev, ok, err := sp.NextEvent()
			if err != nil {
				return err
			}
			if !ok {
				break
			}
			phrase, err := sp.CurrentPhraseID()
			if err != nil {
				return err
			}
			fmt.Printf("EVENT %s phrase_id=%d sample=%d\n", lib.EventName(ev), phrase, offset+n)
		}
	}
	return nil
}

// spotterChannels repeats the known stock layouts. The alternative wake
// words of the Midi use the same three-channel VQE feed as «Алиса»; the dynamic
// model of the Mini 1 expects {0,4}; single-channel auxiliary models need only mic 0.
func spotterChannels(bundle models.SpotterBundle, preset string) []int {
	for _, model := range bundle.Models {
		switch model.Kind {
		case models.KindActivation:
			if model.Dynamic || strings.Contains(preset, "yandexmini") {
				return []int{0, 4}
			}
			return []int{0, 3, 4}
		case models.KindIntonation:
			return []int{0, 4}
		}
	}
	return []int{0}
}

func bundleHasKind(bundle models.SpotterBundle, kind models.Kind) bool {
	for _, model := range bundle.Models {
		if model.Kind == kind {
			return true
		}
	}
	return false
}

func isActivation(bundle models.SpotterBundle) bool {
	for _, model := range bundle.Models {
		if model.Kind == models.KindActivation {
			return true
		}
	}
	return false
}
