package main

import (
	"errors"
	"log/slog"
	"strings"
	"testing"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"
)

// fakeModelEnv is a model file system and an opener without the library.
type fakeModelEnv struct {
	present map[string]bool
	broken  map[string]bool
	opened  map[string][]int
}

func (f *fakeModelEnv) env() modelEnv {
	return modelEnv{
		open: func(dir string, ch []int, _ bool) (spotterFace, error) {
			if f.broken[dir] {
				return nil, errors.New("spotter_create: bad config")
			}
			f.opened[dir] = ch
			return &fakeSpotter{}, nil
		},
		exists: func(p string) bool { return f.present[p] },
		resolve: func(t string) (string, bool) {
			if t == "vad" {
				return "/data/quasar/data/spotter_model/uuid-vad", true
			}
			return "", false
		},
		log: slog.New(slog.DiscardHandler),
	}
}

// By default «Яндекс» and «Ясмина» are off: false detections without a verifier.
func TestExtraWakeDisabledByDefault(t *testing.T) {
	f := &fakeModelEnv{opened: map[string][]int{}, present: map[string]bool{
		stockSpotterRoot + "activation/yandex": true,
	}}
	var m engineModels
	env := f.env()
	for _, s := range openModels(env, modelSpecs(profile(platformMini), env, &m)) {
		if s.Name == "yandex" && s.State != stationv1.ModelState_MODEL_STATE_DISABLED {
			t.Fatalf("yandex: %v, want DISABLED", s.State)
		}
	}
	if len(m.wakeExtras) != 0 {
		t.Fatal("extra wake words opened without CHESHIRE_EXTRA_WAKE=1")
	}
}

// Each model of the table is one ModelStatus: ACTIVE/DISABLED/ABSENT/FAILED.
func TestModelTableStatuses(t *testing.T) {
	f := &fakeModelEnv{opened: map[string][]int{}, present: map[string]bool{
		stockSpotterRoot + "command":               true,
		stockSpotterRoot + "activation/yandex":     true,
		stockSpotterRoot + "activation/yasmina":    true,
		contextModelRoot + "music":                 true,
		contextModelRoot + "music/words.txt":       true,
		contextModelRoot + "general":               true, // without words.txt it is ABSENT
		"/data/quasar/data/spotter_model/uuid-vad": true,
		stockSpotterRoot + "intonation":            true,
	}, broken: map[string]bool{stockSpotterRoot + "activation/yasmina": true}}
	cfg := profile(platformMini)
	cfg.ExtraWake = true // off by default: here their loading is tested
	var m engineModels
	env := f.env()
	statuses := openModels(env, modelSpecs(cfg, env, &m))
	got := map[string]stationv1.ModelState{}
	for _, s := range statuses {
		got[s.Name] = s.State
	}
	want := map[string]stationv1.ModelState{
		"command":                 stationv1.ModelState_MODEL_STATE_ACTIVE,
		"yandex":                  stationv1.ModelState_MODEL_STATE_ACTIVE,
		"yasmina":                 stationv1.ModelState_MODEL_STATE_FAILED,
		"context:music":           stationv1.ModelState_MODEL_STATE_ACTIVE,
		"context:general":         stationv1.ModelState_MODEL_STATE_ABSENT,
		"vad":                     stationv1.ModelState_MODEL_STATE_ACTIVE,
		"intonation":              stationv1.ModelState_MODEL_STATE_ACTIVE,
		"intonation_interruption": stationv1.ModelState_MODEL_STATE_ABSENT,
	}
	for name, st := range want {
		if got[name] != st {
			t.Errorf("%s: %v, want %v", name, got[name], st)
		}
	}
	if m.stopword == nil || len(m.wakeExtras) != 1 || m.contextCommands["music"] == nil || m.vad == nil ||
		m.intonation == nil || m.interruption != nil {
		t.Fatalf("engine models: %+v", m)
	}
	// extra words use the channels of the Mini's main spotter, not the ones named by the preset
	if ch := f.opened[stockSpotterRoot+"activation/yandex"]; len(ch) != 2 || ch[1] != 4 {
		t.Fatalf("yandex channels %v", ch)
	}
	for _, s := range statuses {
		if s.Name == "yasmina" && !strings.Contains(s.Detail, "bad config") {
			t.Fatalf("the detail of FAILED is the error text: %q", s.Detail)
		}
	}
	if w := wakeWords(m); len(w) != 2 || w[0] != "alisa" || w[1] != "yandex" {
		t.Fatalf("wake words %v", w)
	}
}

func TestModelTableDisabledByEnv(t *testing.T) {
	f := &fakeModelEnv{opened: map[string][]int{}, present: map[string]bool{stockSpotterRoot + "vad": true}}
	cfg := profile(platformMidi)
	cfg.ExtraWake, cfg.ContextCommands, cfg.VADModel, cfg.Intonation = false, false, false, false
	var m engineModels
	env := f.env()
	for _, s := range openModels(env, modelSpecs(cfg, env, &m)) {
		if s.Name != "command" && s.State != stationv1.ModelState_MODEL_STATE_DISABLED {
			t.Errorf("%s: %v", s.Name, s.State)
		}
	}
	if len(f.opened) != 0 {
		t.Fatal("disabled models opened")
	}
	if dir := env.dirOf("/override", "vad", "/stock"); dir != "/override" {
		t.Fatal("env overrides the directory")
	}
}
