package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/alice-and-cheshire/cheshire/internal/audio/models"
	"github.com/alice-and-cheshire/cheshire/internal/audio/tflite"
)

type fakeTFLiteModelLibrary struct {
	method         string
	path           string
	tag            string
	xnnpack, nnapi bool
}

func (f *fakeTFLiteModelLibrary) ReadModel(path string) (*tflite.Model, error) {
	f.method, f.path = "read", path
	return &tflite.Model{}, nil
}

func (f *fakeTFLiteModelLibrary) NewModel(path string) (*tflite.Model, error) {
	f.method, f.path = "interpreter", path
	return &tflite.Model{}, nil
}

func (f *fakeTFLiteModelLibrary) NewModelWithResolver(path, tag string, xnnpack, nnapi bool) (*tflite.Model, error) {
	f.method, f.path, f.tag = "resolver", path, tag
	f.xnnpack, f.nnapi = xnnpack, nnapi
	return &tflite.Model{}, nil
}

func TestNewTFLiteModelSelectsAPI(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		resolverTag            string
		interpreter            bool
		xnnpack, nnapi         bool
		wantMethod             string
		wantXNNPack, wantNNAPI bool
	}{
		{name: "default read", wantMethod: "read"},
		{name: "generic interpreter", interpreter: true, wantMethod: "interpreter"},
		{name: "resolver without interpreter flag", resolverTag: "maind", xnnpack: true, nnapi: true, wantMethod: "resolver", wantXNNPack: true, wantNNAPI: true},
		{name: "resolver takes precedence", resolverTag: "maind", interpreter: true, wantMethod: "resolver"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lib := &fakeTFLiteModelLibrary{}
			if _, err := newTFLiteModel(lib, "model.tflite", tc.resolverTag, tc.interpreter, tc.xnnpack, tc.nnapi); err != nil {
				t.Fatal(err)
			}
			if lib.method != tc.wantMethod || lib.path != "model.tflite" {
				t.Fatalf("call = %s(%q), want %s(model.tflite)", lib.method, lib.path, tc.wantMethod)
			}
			if lib.tag != tc.resolverTag || lib.xnnpack != tc.wantXNNPack || lib.nnapi != tc.wantNNAPI {
				t.Fatalf("resolver args = %q, %v, %v", lib.tag, lib.xnnpack, lib.nnapi)
			}
		})
	}
}

func TestReadPCM(t *testing.T) {
	path := filepath.Join(t.TempDir(), "speech.pcm")
	if err := os.WriteFile(path, []byte{1, 0, 255, 255}, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readPCM(path)
	if err != nil || !reflect.DeepEqual(got, []int16{1, -1}) {
		t.Fatalf("readPCM = %v, %v", got, err)
	}
}

func TestAutomaticResolver(t *testing.T) {
	for _, tc := range []struct {
		kind models.Kind
		want string
	}{
		{models.KindAge, "clf"},
		{models.KindGender, "clf"},
		{models.KindVoiceProfile, "next"},
		{models.KindCounteractivation, "COUNTERACTIVATION"},
		{models.KindNoiseReducer, "VQE_GTCRN"},
		{models.KindUltrasound, "VQE_UD"},
		{models.KindASR, "FULL"},
		{models.KindCommand, "SPOTTER_ACTIVATION"},
		{models.KindUnknown, ""},
	} {
		if got := automaticResolver(models.Model{Kind: tc.kind}); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.kind, got, tc.want)
		}
	}
}

func TestNeedsSpotter(t *testing.T) {
	for _, tc := range []struct {
		name   string
		models []models.Model
		want   bool
	}{
		{"kaldi", []models.Model{{Format: models.FormatKaldiNnet3}}, true},
		{"npu verifier", []models.Model{{Format: models.FormatVPMN}}, true},
		{"tflite only", []models.Model{{Format: models.FormatTFLite}}, false},
		{"NPU tflite command", []models.Model{{Format: models.FormatTFLite, Path: "spotterRecognizer/model.tflite"}}, true},
		{"empty", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := needsSpotter(models.SpotterBundle{Models: tc.models}); got != tc.want {
				t.Fatalf("needsSpotter = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMiniStaticActivationChannels(t *testing.T) {
	bundle := models.SpotterBundle{Models: []models.Model{{Kind: models.KindActivation}}}
	if got := spotterChannels(bundle, "Yandex yandexmini"); !reflect.DeepEqual(got, []int{0, 4}) {
		t.Fatalf("Mini channels = %v", got)
	}
}

func TestSpotterChannels(t *testing.T) {
	for _, tc := range []struct {
		name    string
		kind    models.Kind
		dynamic bool
		want    []int
	}{
		{"Midi activation", models.KindActivation, false, []int{0, 3, 4}},
		{"Mini dynamic activation", models.KindActivation, true, []int{0, 4}},
		{"VAD", models.KindVAD, false, []int{0}},
		{"command", models.KindCommand, true, []int{0}},
		{"intonation", models.KindIntonation, false, []int{0, 4}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bundle := models.SpotterBundle{Models: []models.Model{{Kind: tc.kind, Dynamic: tc.dynamic}}}
			if got := spotterChannels(bundle, ""); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("channels = %v, want %v", got, tc.want)
			}
		})
	}
}
