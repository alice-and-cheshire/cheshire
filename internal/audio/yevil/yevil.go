// Package yevil wraps Yandex's proprietary library libyandex_evil.so
// (Station Midi, `cucumber`, firmware .46/.50, 32-bit ARM hard-float).
//
// The library exports a plain C API (143 functions, the firmware ships no headers)
// and is loaded AT RUN TIME with dlopen; it is not linked at build time,
// so the blob is needed neither for go build nor for go test, and never ends up
// in the repository (personal use only, see docs/design.md §4.4 and §8).
// Every signature was recovered by tracing the stock firmware (LD_PRELOAD
// interposer trace_spotters.so) and checked live on the station with the
// cheshire_live.c probe (2026-10-24): VQE preset cucumber, spotter «Алиса»
// with the NPU verifier, confirmed activations. The canonical signatures are the
// pointer table in shim.c; for reading and for C probes the same API is written
// out as a plain C header, yandex_evil.h (next to it, not part of the package build).
//
// Only linux/arm + cgo is supported: a 32-bit ELF cannot be loaded into a
// 64-bit process. On other platforms (the dev machine included) Open
// returns ErrUnavailable, so `go test ./...` builds the rest of the project.
//
// Thread safety was not checked: the stock firmware calls VQE and the spotter
// from one thread. audiod must keep processing on one locked OS thread
// (design.md §10, risk of GC pauses).
//
// The chain that mirrors the stock firmware (design.md §4.4):
//
//	lib, _ := yevil.Open("")                                   // /system/vendor/quasar/libs/libyandex_evil.so
//	cfg, _ := lib.NewVQEConfig("cucumber")                    // chunk=3072@96k, 4 mic + 4 spk
//	vqe, _ := lib.NewVQE(cfg, "")                             // /system/vendor/quasar/vqe_models
//	conf, _ := lib.ReadSpotterConf("/system/.../activation/alisa")
//	mc, _ := lib.NewMultiConf("Yandex cucumber", true)        // counter-activation preset from quasar.cfg
//	mc.Attach(conf)
//	sp, _ := lib.NewSpotter(mc, 16000, []int{0, 3, 4})         // channels = VQE outputs 1/0, 1/3, 2/0
//	// every ALSA period: mics/spk → vqe.Process, outputs 1/0,1/3,2/0 (int16)
//	// → sp.SubmitRawData, events → sp.NextEvent
package yevil

import "errors"

// Stock paths and values (station, rootfs .50).
const (
	DefaultLibPath      = "/system/vendor/quasar/libs/libyandex_evil.so"
	DefaultVQEPreset    = "cucumber"
	DefaultVQEModelsDir = "/system/vendor/quasar/vqe_models"
	DefaultSpotterAlisa = "/system/vendor/quasar/spotter_models/activation/alisa"
	// DefaultSpotterCommand is the command model («стоп», «хватит», «пауза»,
	// «громче»…, 26 words): barge-in during our own TTS.
	DefaultSpotterCommand = "/system/vendor/quasar/spotter_models/command"
	StockMultiConfPreset  = "Yandex cucumber" // multi_conf_create arg0, from quasar.cfg
)

// ErrUnavailable means the platform is not supported (needs linux/arm + cgo).
var ErrUnavailable = errors.New("yevil: unavailable on this platform (needs linux/arm + cgo)")

// OutputChannelType is a VQE output channel type. The set and numbering of channels
// were read from the device (design.md §4.4); the value is passed to
// YandexVqeC_GetOutputChannelData as is.
type OutputChannelType int

const (
	// OutputProcessedMic: processed microphones (speech + reference, no AEC),
	// indices 0..MicsCount-1. The stock firmware feeds channels 1/0 and 1/3 to the spotter.
	OutputProcessedMic OutputChannelType = 1
	// OutputMixed: mixed channel (2/0, the third spotter channel).
	OutputMixed OutputChannelType = 2
	// OutputLoopback: pass-through reference (what is actually playing), 0..3.
	OutputLoopback OutputChannelType = 4
	// OutputAECSpeech: AEC-cleaned speech (no music), ~96 ms delay.
	OutputAECSpeech OutputChannelType = 6
	// OutputOmniGain: the omni channel "for calls" (probably the stock vqe_gain, which
	// the SIP audio_source in quasar.cfg uses; the name is inferred, not confirmed). Outside a call
	// (CommNone) it is the AEC omni ×50, the preset's omniChannelGainCoefficient; in call
	// mode (CommRegularCall) it is the GTCRN neural noise suppressor output with gain 1.0, no
	// WebRTC NS/AGC, 256 samples behind the AEC channel (probe 2026-11-29, Midi).
	// It used to be called OutputHighEnergy, when its purpose was unknown.
	OutputOmniGain OutputChannelType = 9
)

// CommMode is the VQE communication mode (YandexVqeC_SetCommunicationMode). The stock
// firmware turns the neural noise suppressor on only during calls: preset cucumber, regularCallConfig.
type CommMode int

const (
	// CommNone: no call, the normal assistant mode, noise suppressor off.
	CommNone CommMode = 0
	// CommRegularCall: a call, GTCRN (vqe_models/noise_reducer/model_call.nnet)
	// on the OutputOmniGain channel. Every switch reloads the model (~5 ms).
	// Value 2 is probably the baby monitor, not confirmed.
	CommRegularCall CommMode = 1
)

// Event is a spotter event code (spotter_get_next_event). The enum values were read
// from a running station with event_id_to_str (cmd/yevil-check, 2026-10-25,
// firmware .50; the library is byte-identical in .46/.50).
//
// The chain observed after the phrase «Алиса»: EventFirstStageHit
// (Kaldi first stage), then EventConfirmationNPU (verifier on the NPU).
// is_hit_or_subhit_event from the library = {1, 2, 5}.
type Event int

const (
	EventNeedMoreDataFirst      Event = 0 // EVENT_NEED_MORE_DATA_FOR_1ST_STAGE
	EventSubhit                 Event = 1 // EVENT_SUBHIT
	EventConfirmationFirstStage Event = 2 // EVENT_CONFIRMATION_1ST_STAGE
	EventFirstStageHit          Event = 3 // EVENT_1ST_STAGE_HIT
	EventNeedMoreDataSecond     Event = 4 // EVENT_NEED_MORE_DATA_FOR_2ND_STAGE
	EventConfirmationNPU        Event = 5 // EVENT_CONFIRMATION_2ND_STAGE (NPU verifier)
	EventRejectionNPU           Event = 6 // EVENT_REJECTION_2ND_STAGE
	EventFinish                 Event = 7 // EVENT_FINISH
	EventActivationSeamless     Event = 8 // EVENT_ACTIVATION_SEAMLESS
	EventNeedMoreDataSeamVAD    Event = 9 // EVENT_NEED_MORE_DATA_FOR_SEAM_VAD
)

// IsConfirmedActivation reports whether the event is a confirmed wake word
// activation. Midi (cucumber model): NPU verifier → EventConfirmationNPU.
// Mini 1 (umhqdes minispeakers, one-stage model, no verifier-model in
// the config): confirmation by the first stage → EventConfirmationFirstStage
// (found live 2026-10-25: the event came on every «Алиса», but the turn
// never opened).
func (e Event) IsConfirmedActivation() bool {
	return e == EventConfirmationNPU || e == EventConfirmationFirstStage
}

// String returns the event name as the library itself names it
// (values checked against event_id_to_str on the station, cmd/yevil-check).
func (e Event) String() string {
	switch e {
	case EventNeedMoreDataFirst:
		return "EVENT_NEED_MORE_DATA_FOR_1ST_STAGE"
	case EventSubhit:
		return "EVENT_SUBHIT"
	case EventConfirmationFirstStage:
		return "EVENT_CONFIRMATION_1ST_STAGE"
	case EventFirstStageHit:
		return "EVENT_1ST_STAGE_HIT"
	case EventNeedMoreDataSecond:
		return "EVENT_NEED_MORE_DATA_FOR_2ND_STAGE"
	case EventConfirmationNPU:
		return "EVENT_CONFIRMATION_2ND_STAGE"
	case EventRejectionNPU:
		return "EVENT_REJECTION_2ND_STAGE"
	case EventFinish:
		return "EVENT_FINISH"
	case EventActivationSeamless:
		return "EVENT_ACTIVATION_SEAMLESS"
	case EventNeedMoreDataSeamVAD:
		return "EVENT_NEED_MORE_DATA_FOR_SEAM_VAD"
	default:
		return "EVENT_UNKNOWN"
	}
}

// VQEError is an error of the VQE part of the API (YandexVqeC_Error). The message is copied
// before the C struct is freed.
type VQEError struct {
	Message string
}

func (e *VQEError) Error() string { return "yevil/vqe: " + e.Message }

// SpotterError is a spotter error (spotter_error): type code, C function name,
// message. Copied before spotter_error_free.
type SpotterError struct {
	Type    int    // spotter_error_get_type
	Func    string // spotter_error_get_func_name
	Message string // spotter_error_get_message
}

func (e *SpotterError) Error() string {
	return "yevil/spotter: " + e.Func + ": " + e.Message
}

// Library, VQEConfig, VQE, SpotterConf, MultiConf and Spotter are declared
// separately in each build: in cgo (lib_cgo.go, vqe_cgo.go, spotter_cgo.go) they
// hold the library descriptors, in the stub (stub.go) they are empty, so that on the
// dev machine the type carries no pointers nobody touches.
