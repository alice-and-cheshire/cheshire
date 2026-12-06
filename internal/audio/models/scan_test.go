package models

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var (
	kaldiHeader  = []byte("\x00B<Nnet3> test-weights")
	tfliteHeader = []byte{0, 0, 0, 0, 'T', 'F', 'L', '3', 1, 2, 3}
	vpmnHeader   = []byte("VPMN\x01test-weights")
)

func writeTestFile(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func modelWithSuffix(t *testing.T, inventory Inventory, suffix string) Model {
	t.Helper()
	for _, model := range inventory.Models {
		if strings.HasSuffix(filepath.ToSlash(model.Path), suffix) {
			return model
		}
	}
	t.Fatalf("model with suffix %q not found in %#v", suffix, inventory.Models)
	return Model{}
}

func TestScanFormatsKindsAndSpotterBundles(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "system", "vendor", "quasar")
	dynamic := filepath.Join(tmp, "data", "quasar", "data")

	activation := filepath.Join(root, "spotter_models", "activation", "alisa")
	writeTestFile(t, filepath.Join(activation, "model.nnet"), kaldiHeader)
	writeTestFile(t, filepath.Join(activation, "verifier.nb"), vpmnHeader)
	writeTestFile(t, filepath.Join(activation, "intonation.nb"), vpmnHeader)
	writeTestFile(t, filepath.Join(activation, "flags.txt"), []byte("sample-rate 16000\nversion 1.2.3\n"))

	files := map[string][]byte{
		filepath.Join(root, "spotter_models", "command", "model.nnet"):             kaldiHeader,
		filepath.Join(root, "spotter_models", "spotterRecognizer", "model.tflite"): tfliteHeader,
		filepath.Join(root, "wake_words", "general", "model.nnet"):                 kaldiHeader,
		filepath.Join(root, "spotter_models", "command", "config.json"):            []byte(`{"version":"commands-4"}`),
		filepath.Join(root, "spotter_models", "vad", "voice.tflite"):               tfliteHeader,
		filepath.Join(root, "intonation-interruption", "model.nnet"):               kaldiHeader,
		filepath.Join(root, "counter_activation", "model.nnet"):                    kaldiHeader,
		filepath.Join(root, "vqe_models", "noise_reducer", "model_call.nnet"):      tfliteHeader,
		filepath.Join(root, "ultrasound", "model.tflite"):                          tfliteHeader,
		filepath.Join(root, "asr_lingware", "rnnt_recognizer", "model.tflite"):     tfliteHeader,
		filepath.Join(root, "bio_lingware", "voice-profile", "ecapa.tflite"):       tfliteHeader,
		filepath.Join(root, "bio_lingware", "age", "model.tflite"):                 tfliteHeader,
		filepath.Join(root, "bio_lingware", "gender", "model.tflite"):              tfliteHeader,
		filepath.Join(root, "misc", "mystery.nnet"):                                kaldiHeader,
		filepath.Join(root, "misc", "unrecognized.nnet"):                           []byte("not a model"),
		filepath.Join(root, "misc", "._appledouble.nnet"):                          tfliteHeader,
		filepath.Join(dynamic, "spotter_model", "uuid", "model.nnet"):              kaldiHeader,
		filepath.Join(dynamic, "spotter_model", "uuid", "flags.txt"):               []byte("version = mini-7\n"),
		filepath.Join(root, "not-a-model.txt"):                                     kaldiHeader,
	}
	for path, data := range files {
		writeTestFile(t, path, data)
	}

	inventory := Scan([]string{root}, []string{dynamic})
	if len(inventory.Issues) != 0 {
		t.Fatalf("unexpected errors: %v", inventory.Issues)
	}
	if got, want := len(inventory.Models), 18; got != want {
		t.Fatalf("model count = %d, want %d: %#v", got, want, inventory.Models)
	}

	checks := []struct {
		suffix string
		format Format
		kind   Kind
	}{
		{"activation/alisa/model.nnet", FormatKaldiNnet3, KindActivation},
		{"activation/alisa/verifier.nb", FormatVPMN, KindActivation},
		{"activation/alisa/intonation.nb", FormatVPMN, KindIntonation},
		{"command/model.nnet", FormatKaldiNnet3, KindCommand},
		{"spotterRecognizer/model.tflite", FormatTFLite, KindCommand},
		{"wake_words/general/model.nnet", FormatKaldiNnet3, KindCommand},
		{"vad/voice.tflite", FormatTFLite, KindVAD},
		{"intonation-interruption/model.nnet", FormatKaldiNnet3, KindIntonationInterruption},
		{"counter_activation/model.nnet", FormatKaldiNnet3, KindCounteractivation},
		{"noise_reducer/model_call.nnet", FormatTFLite, KindNoiseReducer},
		{"ultrasound/model.tflite", FormatTFLite, KindUltrasound},
		{"rnnt_recognizer/model.tflite", FormatTFLite, KindASR},
		{"voice-profile/ecapa.tflite", FormatTFLite, KindVoiceProfile},
		{"age/model.tflite", FormatTFLite, KindAge},
		{"gender/model.tflite", FormatTFLite, KindGender},
		{"misc/mystery.nnet", FormatKaldiNnet3, KindUnknown},
		{"spotter_model/uuid/model.nnet", FormatKaldiNnet3, KindActivation},
	}
	for _, check := range checks {
		model := modelWithSuffix(t, inventory, check.suffix)
		if model.Format != check.format || model.Kind != check.kind {
			t.Errorf("%s: format/kind = %s/%s, want %s/%s", check.suffix, model.Format, model.Kind, check.format, check.kind)
		}
		if !filepath.IsAbs(model.Path) {
			t.Errorf("%s: path is not absolute", model.Path)
		}
	}

	kaldi := modelWithSuffix(t, inventory, "activation/alisa/model.nnet")
	if kaldi.Size != int64(len(kaldiHeader)) {
		t.Errorf("Size = %d, want %d", kaldi.Size, len(kaldiHeader))
	}
	if kaldi.SpotterDir != activation || kaldi.Version != "1.2.3" || kaldi.Dynamic {
		t.Errorf("activation metadata: %#v", kaldi)
	}
	for _, suffix := range []string{"activation/alisa/verifier.nb", "activation/alisa/intonation.nb"} {
		model := modelWithSuffix(t, inventory, suffix)
		if model.SpotterDir != activation {
			t.Errorf("%s not linked to the bundle: %#v", suffix, model)
		}
	}
	if got := modelWithSuffix(t, inventory, "command/model.nnet").Version; got != "commands-4" {
		t.Errorf("version from config.json = %q", got)
	}
	dynamicModel := modelWithSuffix(t, inventory, "spotter_model/uuid/model.nnet")
	if !dynamicModel.Dynamic || dynamicModel.Version != "mini-7" {
		t.Errorf("dynamic model: %#v", dynamicModel)
	}
	if got := modelWithSuffix(t, inventory, "unrecognized.nnet").Format; got != FormatUnknown {
		t.Errorf("unknown magic = %s", got)
	}

	if got, want := len(inventory.Spotters), 2; got != want {
		t.Fatalf("bundle count = %d, want %d", got, want)
	}
	var activationBundle *SpotterBundle
	for i := range inventory.Spotters {
		if inventory.Spotters[i].Dir == activation {
			activationBundle = &inventory.Spotters[i]
		}
	}
	if activationBundle == nil || len(activationBundle.Models) != 3 || activationBundle.Version != "1.2.3" {
		t.Errorf("activation bundle: %#v", activationBundle)
	}
	for _, model := range inventory.Standalone() {
		if strings.HasSuffix(model.Path, ".nb") {
			t.Errorf("verifier/intonation ended up in standalone: %#v", model)
		}
	}
}

func TestScanNearestMetadata(t *testing.T) {
	root := filepath.Join(t.TempDir(), "quasar")
	writeTestFile(t, filepath.Join(root, "outer", "flags.txt"), []byte("version outer\n"))
	writeTestFile(t, filepath.Join(root, "outer", "model.nnet"), kaldiHeader)
	writeTestFile(t, filepath.Join(root, "outer", "inner", "flags.txt"), []byte("version inner\n"))
	writeTestFile(t, filepath.Join(root, "outer", "inner", "model.nnet"), kaldiHeader)
	writeTestFile(t, filepath.Join(root, "json", "config.json"), []byte(`{"model":{"version":42}}`))
	writeTestFile(t, filepath.Join(root, "json", "model.nnet"), kaldiHeader)
	writeTestFile(t, filepath.Join(root, "meta", "meta.json"), []byte(`{"version":"meta-1"}`))
	writeTestFile(t, filepath.Join(root, "meta", "model.nnet"), kaldiHeader)

	inventory := Scan([]string{root}, nil)
	if got := modelWithSuffix(t, inventory, "outer/model.nnet"); got.Version != "outer" || got.SpotterDir != filepath.Join(root, "outer") {
		t.Errorf("outer flags: %#v", got)
	}
	if got := modelWithSuffix(t, inventory, "outer/inner/model.nnet"); got.Version != "inner" || got.SpotterDir != filepath.Join(root, "outer", "inner") {
		t.Errorf("nearest flags: %#v", got)
	}
	if got := modelWithSuffix(t, inventory, "json/model.nnet").Version; got != "42" {
		t.Errorf("numeric version = %q", got)
	}
	if got := modelWithSuffix(t, inventory, "meta/model.nnet").Version; got != "meta-1" {
		t.Errorf("meta.json version = %q", got)
	}
}

func TestScanSymlinksStayInsideRoot(t *testing.T) {
	tmp := t.TempDir()
	root := filepath.Join(tmp, "quasar")
	outside := filepath.Join(tmp, "outside")
	writeTestFile(t, filepath.Join(root, "inside", "model.nnet"), kaldiHeader)
	writeTestFile(t, filepath.Join(outside, "secret.nnet"), kaldiHeader)

	links := map[string]string{
		filepath.Join(root, "escape.nnet"):   filepath.Join(outside, "secret.nnet"),
		filepath.Join(root, "escape-dir"):    outside,
		filepath.Join(root, "alias.nnet"):    filepath.Join(root, "inside", "model.nnet"),
		filepath.Join(root, "cycle"):         root,
		filepath.Join(root, "dangling.nnet"): filepath.Join(tmp, "missing"),
	}
	for path, target := range links {
		if err := os.Symlink(target, path); err != nil {
			t.Skipf("symlink unavailable: %v", err)
		}
	}

	inventory := Scan([]string{root}, nil)
	if got, want := len(inventory.Models), 1; got != want {
		t.Fatalf("models through safe paths = %d, want %d: %#v", got, want, inventory.Models)
	}
	if got := inventory.Models[0].Path; got != filepath.Join(root, "alias.nnet") {
		t.Errorf("chosen path %q", got)
	}
	if len(inventory.Issues) != 1 || !strings.HasSuffix(inventory.Issues[0].Path, "dangling.nnet") {
		t.Errorf("broken link error not collected separately: %#v", inventory.Issues)
	}
}

func TestScanDeterministic(t *testing.T) {
	tmp := t.TempDir()
	firstRoot := filepath.Join(tmp, "a")
	secondRoot := filepath.Join(tmp, "b")
	dynamicRoot := filepath.Join(tmp, "dynamic")
	for _, path := range []string{
		filepath.Join(firstRoot, "z", "model.nnet"),
		filepath.Join(firstRoot, "a", "model.nb"),
		filepath.Join(secondRoot, "m", "model.tflite"),
		filepath.Join(dynamicRoot, "spotter_model", "id", "model.nnet"),
	} {
		data := kaldiHeader
		if filepath.Ext(path) == ".nb" {
			data = vpmnHeader
		} else if filepath.Ext(path) == ".tflite" {
			data = tfliteHeader
		}
		writeTestFile(t, path, data)
	}
	writeTestFile(t, filepath.Join(dynamicRoot, "spotter_model", "id", "flags.txt"), []byte("version 1\n"))

	first := Scan([]string{firstRoot, secondRoot}, []string{dynamicRoot})
	second := Scan([]string{secondRoot, firstRoot, firstRoot}, []string{dynamicRoot})
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("result depends on the order of roots:\n%#v\n%#v", first, second)
	}
	for i := 1; i < len(first.Models); i++ {
		if first.Models[i-1].Path >= first.Models[i].Path {
			t.Errorf("models not sorted: %q >= %q", first.Models[i-1].Path, first.Models[i].Path)
		}
	}
}

func TestVerifierModelBelongsToActivationBundle(t *testing.T) {
	root := t.TempDir()
	activation := filepath.Join(root, "spotter_models", "activation", "alisa")
	verifier := filepath.Join(activation, "verifier-model")
	writeTestFile(t, filepath.Join(activation, "flags.txt"), []byte("version activation-1\n"))
	writeTestFile(t, filepath.Join(activation, "acoustic_model.nnet"), kaldiHeader)
	writeTestFile(t, filepath.Join(verifier, "flags.txt"), []byte("version verifier-1\n"))
	writeTestFile(t, filepath.Join(verifier, "model.nb"), vpmnHeader)

	inventory := Scan([]string{root}, nil)
	if len(inventory.Spotters) != 1 || inventory.Spotters[0].Dir != activation {
		t.Fatalf("verifier split out as a separate spotter: %#v", inventory.Spotters)
	}
	model := modelWithSuffix(t, inventory, "verifier-model/model.nb")
	if model.SpotterDir != activation || model.Version != "activation-1" {
		t.Fatalf("verifier not linked to the activation: %#v", model)
	}
}

func TestResolveSpotter(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "spotter_model", "uuid")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(root, "spotter.json"), []byte(`{"models":[{"path":`+fmt.Sprintf("%q", dir)+`,"type":"activation/alisa"}]}`))
	if got, ok := ResolveSpotter(root, "activation/alisa"); !ok || got != dir {
		t.Fatalf("ResolveSpotter = %q, %v", got, ok)
	}
	if _, ok := ResolveSpotter(root, "vad"); ok {
		t.Fatal("an unknown type must not resolve")
	}
	if _, ok := ResolveSpotter(root, "missing"); ok {
		t.Fatal("a missing directory must not resolve")
	}
}

func TestDynamicRegistryDefinesModelKind(t *testing.T) {
	root := t.TempDir()
	paths := map[string]string{
		"command-id": "command",
		"vad-id":     "vad",
		"alisa-id":   "activation/alisa",
	}
	var entries []string
	for id, kind := range paths {
		dir := filepath.Join(root, "spotter_model", id)
		writeTestFile(t, filepath.Join(dir, "acoustic_model.nnet"), kaldiHeader)
		writeTestFile(t, filepath.Join(dir, "flags.txt"), []byte("version dynamic-1\n"))
		entries = append(entries, fmt.Sprintf(`{"path":%q,"type":%q}`, dir, kind))
	}
	writeTestFile(t, filepath.Join(root, "spotter.json"), []byte(`{"models":[`+strings.Join(entries, ",")+`]}`))

	inventory := Scan(nil, []string{root})
	for id, want := range paths {
		model := modelWithSuffix(t, inventory, id+"/acoustic_model.nnet")
		if got := model.Kind; got != Kind(want) && (want != "activation/alisa" || got != KindActivation) {
			t.Errorf("kind %s = %s, want %s", id, got, want)
		}
	}
}

func TestDetectFormatDoesNotTrustExtension(t *testing.T) {
	tests := []struct {
		name   string
		header []byte
		want   Format
	}{
		{"kaldi", kaldiHeader, FormatKaldiNnet3},
		{"tflite", tfliteHeader, FormatTFLite},
		{"vpmn", vpmnHeader, FormatVPMN},
		{"short", []byte("TFL3"), FormatUnknown},
		{"text kaldi", []byte("<Nnet3>"), FormatUnknown},
		{"empty", nil, FormatUnknown},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := detectFormat(test.header); got != test.want {
				t.Fatalf("detectFormat() = %s, want %s", got, test.want)
			}
		})
	}
}
