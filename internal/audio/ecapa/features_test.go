package ecapa

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Synthetic config: Kaldi-style keys, nesting, strings instead of numbers.
func TestParseFeaturesConfig(t *testing.T) {
	cfg, err := ParseFeaturesConfig([]byte(`{"type": "fbank", "options": {
		"sample_frequency": 8000, "frame_length_ms": 32, "frame-shift": "16",
		"Num_Mel_Bins": 40, "preemphasis_coefficient": 0.9, "dither": 0.5,
		"remove_dc_offset": false, "snip_edges": true}}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SampleRate != 8000 || cfg.FrameLength != 32*time.Millisecond || cfg.FrameShift != 16*time.Millisecond ||
		cfg.NumBins != 40 || cfg.Preemphasis != 0.9 || cfg.Dither != 0.5 || cfg.RemoveDC || !cfg.SnipEdges {
		t.Fatalf("cfg %+v", cfg)
	}
	// Seconds instead of milliseconds, and Kaldi defaults for the optional keys.
	cfg, err = ParseFeaturesConfig([]byte(`{"sample_rate": 16000, "frame_length": 0.03, "frame_shift": 0.015, "num_bins": 64}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.FrameLength != 30*time.Millisecond || cfg.FrameShift != 15*time.Millisecond ||
		cfg.Preemphasis != 0.97 || cfg.Dither != 1 || !cfg.RemoveDC || !cfg.SnipEdges {
		t.Fatalf("cfg %+v", cfg)
	}
}

func TestParseFeaturesConfigErrors(t *testing.T) {
	for in, want := range map[string]string{
		`{"sample_rate": 16000}`: "missing frame_length, frame_shift, num_bins",
		`{"sample_rate": "x", "frame_length": 25, "frame_shift": 10, "num_bins": 80}`:                    "sample_rate",
		`{"sample_rate": 16000, "frame_length": 25, "frame_shift": 10, "num_bins": 80, "snip_edges": 1}`: "snip_edges",
		`not json`: "invalid",
	} {
		if _, err := ParseFeaturesConfig([]byte(in)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err %v, want %q", in, err, want)
		}
	}
}

// The file is looked up in the model directory, then one level up; missing everywhere means an error with the paths.
func TestLoadFeaturesConfig(t *testing.T) {
	root := t.TempDir()
	model := filepath.Join(root, "ecapa")
	if err := os.MkdirAll(model, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFeaturesConfig(model); err == nil || !strings.Contains(err.Error(), FeaturesConfigFile) {
		t.Fatalf("without the file: %v", err)
	}
	body := `{"sample_rate": 16000, "frame_length": 25, "frame_shift": 10, "num_bins": 80}`
	if err := os.WriteFile(filepath.Join(root, FeaturesConfigFile), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if cfg, err := LoadFeaturesConfig(model); err != nil || cfg.FrameShift != 10*time.Millisecond {
		t.Fatalf("one level up: %+v %v", cfg, err)
	}
	if err := os.WriteFile(filepath.Join(model, FeaturesConfigFile), []byte(`{}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFeaturesConfig(model); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("own directory wins: %v", err)
	}
}
