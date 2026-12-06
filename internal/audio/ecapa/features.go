package ecapa

// features.go: the fbank parameters of the voiceprint. They are not hard-coded: they come from
// features_config.json, which sits next to the models on the owner's station.
// A missing file or a missing required key is an error with the path and key names, not
// a silent substitute: features with someone else's parameters would give voiceprints that match no
// profile.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/alice-and-cheshire/cheshire/internal/audio/fbank"
)

// FeaturesConfigFile is the name of the fbank parameter file. It is looked up in the model directory, then
// one level up (the classifier directory, shared by several models).
const FeaturesConfigFile = "features_config.json"

// featureKeys lists the names each parameter may have: names are compared ignoring
// case, "_" and "-", and a key is found at any JSON depth. Sample rate, window,
// hop and number of bands are required; the rest defaults to Kaldi's values.
var featureKeys = map[string][]string{
	"sample_rate":  {"samplerate", "samplefrequency", "sampfreq", "samplingrate"},
	"frame_length": {"framelengthms", "framelength", "windowsizems", "windowlengthms", "windowms"},
	"frame_shift":  {"frameshiftms", "frameshift", "windowstepms", "windowshiftms", "hopms", "hoplengthms"},
	"num_bins":     {"nummelbins", "numbins", "melbins", "nmels", "numfilters"},
	"preemphasis":  {"preemphasiscoefficient", "preemphcoeff", "preemphasis", "preemph"},
	"dither":       {"dither"},
	"remove_dc":    {"removedcoffset", "removedc"},
	"snip_edges":   {"snipedges"},
}

var requiredFeatureKeys = []string{"sample_rate", "frame_length", "frame_shift", "num_bins"}

// LoadFeaturesConfig reads the fbank parameters for the model directory dir.
func LoadFeaturesConfig(dir string) (fbank.Config, error) {
	var tried []string
	for _, d := range []string{dir, filepath.Dir(dir)} {
		path := filepath.Join(d, FeaturesConfigFile)
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			tried = append(tried, path)
			continue
		}
		if err != nil {
			return fbank.Config{}, fmt.Errorf("ecapa features: %w", err)
		}
		cfg, err := ParseFeaturesConfig(data)
		if err != nil {
			return fbank.Config{}, fmt.Errorf("ecapa features %s: %w", path, err)
		}
		return cfg, nil
	}
	return fbank.Config{}, fmt.Errorf("ecapa features: no %s (tried %s): copy it from your own device next to the model",
		FeaturesConfigFile, strings.Join(tried, ", "))
}

// ParseFeaturesConfig parses the contents of features_config.json.
func ParseFeaturesConfig(data []byte) (fbank.Config, error) {
	var root any
	if err := json.Unmarshal(data, &root); err != nil {
		return fbank.Config{}, err
	}
	found := map[string]any{}
	collectFeatureKeys(root, found)
	var missing []string
	for _, k := range requiredFeatureKeys {
		if _, ok := found[k]; !ok {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		return fbank.Config{}, fmt.Errorf("missing %s", strings.Join(missing, ", "))
	}
	cfg := fbank.Config{Preemphasis: 0.97, Dither: 1, RemoveDC: true, SnipEdges: true}
	var errs []error
	num := func(key string) float64 {
		v, err := asFloat(found[key])
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", key, err))
		}
		return v
	}
	flag := func(key string, dst *bool) {
		if v, ok := found[key]; ok {
			b, isBool := v.(bool)
			if !isBool {
				errs = append(errs, fmt.Errorf("%s: want true/false, got %v", key, v))
			}
			*dst = b
		}
	}
	cfg.SampleRate = int(math.Round(num("sample_rate")))
	cfg.FrameLength = msDuration(num("frame_length"))
	cfg.FrameShift = msDuration(num("frame_shift"))
	cfg.NumBins = int(math.Round(num("num_bins")))
	if _, ok := found["preemphasis"]; ok {
		cfg.Preemphasis = num("preemphasis")
	}
	if _, ok := found["dither"]; ok {
		cfg.Dither = num("dither")
	}
	flag("remove_dc", &cfg.RemoveDC)
	flag("snip_edges", &cfg.SnipEdges)
	if err := errors.Join(errs...); err != nil {
		return fbank.Config{}, err
	}
	if cfg.SampleRate <= 0 || cfg.FrameLength <= 0 || cfg.FrameShift <= 0 || cfg.NumBins <= 0 {
		return fbank.Config{}, fmt.Errorf("non-positive value: %+v", cfg)
	}
	return cfg, nil
}

// collectFeatureKeys walks the JSON in key order and remembers the first value found
// for each parameter.
func collectFeatureKeys(v any, found map[string]any) {
	switch t := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			norm := strings.NewReplacer("_", "", "-", "").Replace(strings.ToLower(k))
			for name, aliases := range featureKeys {
				if _, done := found[name]; done {
					continue
				}
				for _, a := range aliases {
					if norm == a {
						found[name] = t[k]
					}
				}
			}
			collectFeatureKeys(t[k], found)
		}
	case []any:
		for _, x := range t {
			collectFeatureKeys(x, found)
		}
	}
}

func asFloat(v any) (float64, error) {
	switch t := v.(type) {
	case float64:
		return t, nil
	case string:
		var f float64
		if _, err := fmt.Sscan(t, &f); err != nil {
			return 0, fmt.Errorf("not a number: %q", t)
		}
		return f, nil
	}
	return 0, fmt.Errorf("not a number: %v", v)
}

// msDuration is a duration from milliseconds; a value below one is seconds
// (0.025 instead of 25): no window is shorter than a millisecond.
func msDuration(v float64) time.Duration {
	if v > 0 && v < 1 {
		return time.Duration(math.Round(v * float64(time.Second)))
	}
	return time.Duration(math.Round(v * float64(time.Millisecond)))
}
