//go:build cgo && linux && arm

// VQE (YandexVqeC): preset, processing a chunk of microphones and reference,
// output channels and optional array diagnostics.

package yevil

/*
#include "shim.h"
*/
import "C"

import (
	"fmt"
	"unsafe"
)

type (
	// VQEConfig is a VQE configuration from a preset (YandexVqeC_Config).
	VQEConfig struct {
		lib *Library
		h   unsafe.Pointer
	}
	// VQE is a VQE instance (YandexVqeC).
	VQE struct {
		lib *Library
		h   unsafe.Pointer
	}
)

// NewVQEConfig reads a VQE preset (YandexVqeC_Config_CreateFromPreset).
// Stock: preset "cucumber" → chunk 3072 @ 96 kHz, 4 microphones, 4 reference channels.
func (l *Library) NewVQEConfig(preset string) (*VQEConfig, error) {
	if l.y == nil {
		return nil, ErrUnavailable
	}
	cp := C.CString(preset)
	defer C.free(unsafe.Pointer(cp))
	var cfg *C.YandexVqeC_Config
	if err := l.vqeErr(C.chy_cfg_from_preset(l.ye(), cp, &cfg)); err != nil {
		return nil, err
	}
	if cfg == nil {
		return nil, fmt.Errorf("yevil: preset %q: config not created", preset)
	}
	return &VQEConfig{lib: l, h: unsafe.Pointer(cfg)}, nil
}

func (c *VQEConfig) cfg() *C.YandexVqeC_Config { return (*C.YandexVqeC_Config)(c.h) }

// InputChunkSize is the samples per channel for one Process (cucumber: 3072 @ 96 kHz;
// the ALSA period of hw:0,2 must match it).
func (c *VQEConfig) InputChunkSize() int { return int(C.chy_cfg_chunk(c.lib.ye(), c.cfg())) }

// InputSamplingRate is the input rate (cucumber: 96000).
func (c *VQEConfig) InputSamplingRate() int { return int(C.chy_cfg_in_rate(c.lib.ye(), c.cfg())) }

// OutputSamplingRate is the output rate (cucumber: 16000).
func (c *VQEConfig) OutputSamplingRate() int { return int(C.chy_cfg_out_rate(c.lib.ye(), c.cfg())) }

// MicsCount is the number of microphones (cucumber: 4).
func (c *VQEConfig) MicsCount() int { return int(C.chy_cfg_mics(c.lib.ye(), c.cfg())) }

// SpeakersCount is the number of reference channels (cucumber: 4).
func (c *VQEConfig) SpeakersCount() int { return int(C.chy_cfg_spk(c.lib.ye(), c.cfg())) }

// ProcessingFrame is the internal processing frame.
func (c *VQEConfig) ProcessingFrame() int { return int(C.chy_cfg_frame(c.lib.ye(), c.cfg())) }

// OutputChannelCount is how many channels of the given type the output has
// (after Process the data comes from VQE.OutputChannel(t, 0..n-1)).
func (c *VQEConfig) OutputChannelCount(t OutputChannelType) (int, error) {
	var n C.int
	if err := c.lib.vqeErr(C.chy_cfg_out_cnt(c.lib.ye(), c.cfg(), C.int(t), &n)); err != nil {
		return 0, err
	}
	return int(n), nil
}

// Close frees the configuration (YandexVqeC_Config_Free).
func (c *VQEConfig) Close() error {
	if c == nil || c.h == nil {
		return nil
	}
	C.chy_cfg_free(c.lib.ye(), c.cfg())
	c.h = nil
	return nil
}

// NewVQE creates a VQE instance (YandexVqeC_Create; stock parameters,
// params=NULL). modelsDir == "" means DefaultVQEModelsDir. The models are loaded
// from the rootfs (vqe_models) and, for cucumber, onto the NPU.
func (l *Library) NewVQE(cfg *VQEConfig, modelsDir string) (*VQE, error) {
	if l.y == nil {
		return nil, ErrUnavailable
	}
	if modelsDir == "" {
		modelsDir = DefaultVQEModelsDir
	}
	cd := C.CString(modelsDir)
	defer C.free(unsafe.Pointer(cd))
	var vqe *C.YandexVqeC
	if err := l.vqeErr(C.chy_vqe_create(l.ye(), cfg.cfg(), cd, &vqe)); err != nil {
		return nil, err
	}
	if vqe == nil {
		return nil, fmt.Errorf("yevil: VQE not created")
	}
	return &VQE{lib: l, h: unsafe.Pointer(vqe)}, nil
}

// Process feeds a chunk of audio: interleaved float32.
// mics is MicsCount()*InputChunkSize() samples, spk is SpeakersCount()*
// InputChunkSize() (for cucumber: 4*3072 and 4*3072). The caller converts
// S16 to float (÷32768).
func (v *VQE) Process(mics, spk []float32) error {
	if len(mics) == 0 || len(spk) == 0 {
		return fmt.Errorf("yevil: Process: empty buffers (mics=%d spk=%d)", len(mics), len(spk))
	}
	return v.lib.vqeErr(C.chy_vqe_process(v.lib.ye(), (*C.YandexVqeC)(v.h),
		(*C.float)(unsafe.Pointer(&mics[0])), C.size_t(len(mics)),
		(*C.float)(unsafe.Pointer(&spk[0])), C.size_t(len(spk))))
}

// OutputChannel returns the data of an output channel after Process.
// The slice shares memory with the C struct and lives UNTIL the next Process.
// Do not modify it.
func (v *VQE) OutputChannel(t OutputChannelType, index int) ([]float32, error) {
	var data *C.float
	var n C.size_t
	if err := v.lib.vqeErr(C.chy_vqe_out_data(v.lib.ye(), (*C.YandexVqeC)(v.h), C.int(t), C.int(index),
		&data, &n)); err != nil {
		return nil, err
	}
	if data == nil || n == 0 {
		return nil, fmt.Errorf("yevil: output t=%d i=%d is empty", int(t), index)
	}
	return unsafe.Slice((*float32)(unsafe.Pointer(data)), int(n)), nil
}

// HasMicHealth reports whether the library exports microphone diagnostics.
func (l *Library) HasMicHealth() bool {
	return l != nil && l.y != nil && C.chy_has_mic_health(l.ye()) != 0
}

// MicHealth returns the per-microphone confidence. Signature recovered from
// libyandex_evil.so: the function returns a pointer to a vector<float> and its length,
// 0 is success. The data is copied into Go, so it does not depend on the next Process.
func (v *VQE) MicHealth() ([]float32, error) {
	if v == nil || v.h == nil || !v.lib.HasMicHealth() {
		return nil, ErrUnavailable
	}
	var data *C.float
	var n C.int
	if rc := C.chy_vqe_mic_health(v.lib.ye(), (*C.YandexVqeC)(v.h), (**C.float)(unsafe.Pointer(&data)), &n); rc != 0 {
		return nil, fmt.Errorf("yevil: mic health: status %d", int(rc))
	}
	if n < 0 || n > 64 || (n > 0 && data == nil) {
		return nil, fmt.Errorf("yevil: mic health: bad length %d", int(n))
	}
	return append([]float32(nil), unsafe.Slice((*float32)(unsafe.Pointer(data)), int(n))...), nil
}

// HasDoa reports whether the library exports the direction of arrival.
func (l *Library) HasDoa() bool {
	return l != nil && l.y != nil && C.chy_has_doa(l.ye()) != 0
}

// Doa returns the direction of arrival in degrees (GetDoa).
func (v *VQE) Doa() (float32, error) {
	if v == nil || v.h == nil || !v.lib.HasDoa() {
		return 0, ErrUnavailable
	}
	var out C.float
	if rc := C.chy_vqe_doa(v.lib.ye(), (*C.YandexVqeC)(v.h), &out); rc != 0 {
		return 0, fmt.Errorf("yevil: DoA: status %d", int(rc))
	}
	return float32(out), nil
}

// HasActiveZone reports whether the library exports the current zone of the microphone array.
func (l *Library) HasActiveZone() bool {
	return l != nil && l.y != nil && C.chy_has_active_zone(l.ye()) != 0
}

// ActiveZone returns the index of the active zone (GetCurrentActiveZone).
func (v *VQE) ActiveZone() (int, error) {
	if v == nil || v.h == nil || !v.lib.HasActiveZone() {
		return 0, ErrUnavailable
	}
	var out C.int
	if rc := C.chy_vqe_active_zone(v.lib.ye(), (*C.YandexVqeC)(v.h), &out); rc != 0 {
		return 0, fmt.Errorf("yevil: active zone: status %d", int(rc))
	}
	return int(out), nil
}

// HasCommunicationMode reports whether the library exports YandexVqeC_SetCommunicationMode.
func (l *Library) HasCommunicationMode() bool {
	return l != nil && l.y != nil && C.chy_has_comm_mode(l.ye()) != 0
}

// SetCommunicationMode switches the communication mode. Call it between Process calls, from
// the same thread: VQE is not thread-safe. Every switch to CommRegularCall reloads the
// noise suppressor model (~5 ms on a Midi); switching off takes ~1.3 ms.
func (v *VQE) SetCommunicationMode(m CommMode) error {
	if v == nil || v.h == nil || !v.lib.HasCommunicationMode() {
		return ErrUnavailable
	}
	return v.lib.vqeErr(C.chy_vqe_comm_mode(v.lib.ye(), (*C.YandexVqeC)(v.h), C.int(m)))
}

// Close frees the VQE instance (YandexVqeC_Free).
func (v *VQE) Close() error {
	if v == nil || v.h == nil {
		return nil
	}
	C.chy_vqe_free(v.lib.ye(), (*C.YandexVqeC)(v.h))
	v.h = nil
	return nil
}
