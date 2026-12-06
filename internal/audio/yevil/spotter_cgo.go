//go:build cgo && linux && arm

// Spotter: configurations from model directories, the multi-configuration
// with counter-activation, the instance, PCM input and events.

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
	// SpotterConf is a spotter configuration read from a directory.
	// After Attach it is owned by MultiConf (multi_conf_free frees it
	// itself; a double free corrupted the heap, checked on the station),
	// and Close becomes a no-op.
	SpotterConf struct {
		lib      *Library
		h        unsafe.Pointer
		attached bool
	}
	// MultiConf is the spotter multi-configuration (counter-activation etc.).
	MultiConf struct {
		lib *Library
		h   unsafe.Pointer
	}
	// Spotter is a spotter instance (ready to take audio).
	Spotter struct {
		lib *Library
		h   unsafe.Pointer
	}
)

// ReadSpotterConf reads a spotter configuration from a model directory
// (spotter_conf_read). Stock: DefaultSpotterAlisa. Inside is a Kaldi
// nnet3 model plus the VPMN verifier running on the NPU.
func (l *Library) ReadSpotterConf(dir string) (*SpotterConf, error) {
	if l.y == nil {
		return nil, ErrUnavailable
	}
	cd := C.CString(dir)
	defer C.free(unsafe.Pointer(cd))
	var err *C.spotter_error
	conf := C.chy_sp_conf_read(l.ye(), cd, &err)
	// On a damaged or unsupported config error_free may crash too:
	// a diagnostic probe must not take the whole process down over one model.
	if e := l.spErrKeep(err); e != nil {
		return nil, e
	}
	if conf == nil {
		return nil, fmt.Errorf("yevil: conf_read %s: config not created", dir)
	}
	return &SpotterConf{lib: l, h: unsafe.Pointer(conf)}, nil
}

// NativeSampleRate is the native rate of the spotter configuration
// (spotter_conf_native_sample_rate; 16000 for «Алиса»).
func (c *SpotterConf) NativeSampleRate() (int, error) {
	var err *C.spotter_error
	rate := int(C.chy_sp_conf_rate(c.lib.ye(), (*C.spotter_conf)(c.h), &err))
	if e := c.lib.spErr(err); e != nil {
		return 0, e
	}
	return rate, nil
}

// Close frees the configuration (spotter_conf_free). A no-op if the config
// is attached to a MultiConf, which frees it itself.
func (c *SpotterConf) Close() error {
	if c == nil || c.h == nil || c.attached {
		return nil
	}
	var err *C.spotter_error
	C.chy_sp_conf_free(c.lib.ye(), (*C.spotter_conf)(c.h), &err)
	c.h = nil
	return c.lib.spErr(err)
}

// NewMultiConf creates a spotter multi-configuration (spotter_multi_conf_create).
// preset is the counter-activation string from quasar.cfg (stock: "Yandex cucumber"),
// use turns on local counter-activation (stock: true).
func (l *Library) NewMultiConf(preset string, use bool) (*MultiConf, error) {
	if l.y == nil {
		return nil, ErrUnavailable
	}
	cp := C.CString(preset)
	defer C.free(unsafe.Pointer(cp))
	u := 0
	if use {
		u = 1
	}
	var err *C.spotter_error
	mc := C.chy_mc_create(l.ye(), cp, C.int(u), &err)
	if e := l.spErr(err); e != nil {
		return nil, e
	}
	if mc == nil {
		return nil, fmt.Errorf("yevil: multi_conf %q not created", preset)
	}
	return &MultiConf{lib: l, h: unsafe.Pointer(mc)}, nil
}

// Attach attaches a spotter configuration to the multi-configuration
// (spotter_multi_conf_attach_spotter_conf). From then on the configuration
// belongs to MultiConf: multi_conf_free frees it, and Close on SpotterConf
// becomes a no-op (a double free corrupted the heap, checked on the
// station 2026-10-25).
func (m *MultiConf) Attach(conf *SpotterConf) error {
	var err *C.spotter_error
	C.chy_mc_attach(m.lib.ye(), (*C.spotter_multi_conf)(m.h), (*C.spotter_conf)(conf.h), &err)
	if e := m.lib.spErr(err); e != nil {
		return e
	}
	conf.attached = true
	return nil
}

// Close frees the multi-configuration (spotter_multi_conf_free).
func (m *MultiConf) Close() error {
	if m == nil || m.h == nil {
		return nil
	}
	C.chy_mc_free(m.lib.ye(), (*C.spotter_multi_conf)(m.h))
	m.h = nil
	return nil
}

// NewSpotter creates a spotter from the multi-configuration
// (spotter_create_from_multi_conf). Mirrors the stock firmware: trailing arguments
// (1, 0), meaning not recovered. channels selects which channels of the input
// PCM to listen to: the stock firmware feeds VQE outputs 1/0, 1/3, 2/0 as channels {0, 3, 4}.
// sampleRate is 16000.
func (l *Library) NewSpotter(mc *MultiConf, sampleRate int, channels []int) (*Spotter, error) {
	if l.y == nil {
		return nil, ErrUnavailable
	}
	if len(channels) == 0 {
		return nil, fmt.Errorf("yevil: NewSpotter: empty channel list")
	}
	ch := make([]C.int, len(channels))
	for i, c := range channels {
		ch[i] = C.int(c)
	}
	var err *C.spotter_error
	sp := C.chy_sp_create(l.ye(), (*C.spotter_multi_conf)(mc.h), C.uint(sampleRate),
		C.int(len(ch)), &ch[0], 1, 0, &err)
	// spErrKeep: see the comment on spErrKeep, free segfaults here.
	if e := l.spErrKeep(err); e != nil {
		return nil, e
	}
	if sp == nil {
		return nil, fmt.Errorf("yevil: spotter not created")
	}
	return &Spotter{lib: l, h: unsafe.Pointer(sp)}, nil
}

// SubmitRawData feeds PCM to the spotter: interleaved int16,
// dataSize is len(pcm)*2 bytes. The stock firmware feeds one chunk of
// 3 channels × 512 samples (3072 bytes) per ALSA period.
// consumed=false means the internal queue is full (stock pattern rc==0);
// such a chunk counts as lost.
func (s *Spotter) SubmitRawData(pcm []int16) (consumed bool, err error) {
	if len(pcm) == 0 {
		return false, fmt.Errorf("yevil: SubmitRawData: empty buffer")
	}
	var cerr *C.spotter_error
	rc := C.chy_sp_submit(s.lib.ye(), (*C.spotter)(s.h),
		(*C.short)(unsafe.Pointer(&pcm[0])), C.int(len(pcm)*2), &cerr)
	if e := s.lib.spErr(cerr); e != nil {
		return false, e
	}
	return rc != 0, nil
}

// NextEvent fetches the next spotter event; ok=false means there are no more
// events, call again after the next SubmitRawData.
func (s *Spotter) NextEvent() (ev Event, ok bool, err error) {
	var cerr *C.spotter_error
	rc := C.chy_sp_next_event(s.lib.ye(), (*C.spotter)(s.h), &cerr)
	if e := s.lib.spErr(cerr); e != nil {
		return 0, false, e
	}
	if rc == 0 {
		return 0, false, nil
	}
	return Event(rc), true, nil
}

// HasPhraseID reports whether the library returns the ID of the recognised phrase
// (spotter_get_current_phrase_id): the full voice remote.
func (l *Library) HasPhraseID() bool {
	return l != nil && l.y != nil && C.chy_has_phrase_id(l.ye()) != 0
}

// CurrentPhraseID is the ID of the recognised phrase (from the model's words.txt);
// call it after IsConfirmedActivation. -1 means the symbol is missing in this
// library build (old firmware): control degrades to a plain
// stop word.
func (s *Spotter) CurrentPhraseID() (int, error) {
	if s == nil || s.h == nil || !s.lib.HasPhraseID() {
		return -1, nil
	}
	var cerr *C.spotter_error
	rc := C.chy_sp_phrase_id(s.lib.ye(), (*C.spotter)(s.h), &cerr)
	if e := s.lib.spErr(cerr); e != nil {
		return -1, e
	}
	return int(rc), nil
}

// HasCounteractivation reports whether the library can score local counter-activation.
func (l *Library) HasCounteractivation() bool {
	return l != nil && l.y != nil && C.chy_has_ca_score(l.ye()) != 0
}

// CounteractivationScore is the local counter-activation score of model (client_fallback
// is the built-in linear model, present on both stations) for the last activation.
// Call it right after a confirmed event: after a SUBHIT the library returns
// the error «No spotter triggered». The stock mm features (what is playing, alarm) are not
// passed: the score is acoustics only, plus the station-type correction from the
// MultiConf preset. The error is not freed (spErrKeep): whether spotter_error_free is safe
// on this path is unchecked, and a leak on a rare error is cheaper than a crashed audio thread.
func (s *Spotter) CounteractivationScore(model string) (float32, error) {
	if s == nil || s.h == nil || !s.lib.HasCounteractivation() {
		return 0, ErrUnavailable
	}
	cm := C.CString(model)
	defer C.free(unsafe.Pointer(cm))
	var cerr *C.spotter_error
	score := C.chy_sp_ca_score(s.lib.ye(), (*C.spotter)(s.h), cm, &cerr)
	if e := s.lib.spErrKeep(cerr); e != nil {
		return 0, e
	}
	return float32(score), nil
}

// CounteractivationModels lists the counter-activation models of MultiConf (use=true gives
// client_fallback; the attached Midi counteractivation directory adds
// local-ab1-tiny-husky-53).
func (m *MultiConf) CounteractivationModels() ([]string, error) {
	if m == nil || m.h == nil || m.lib.y == nil || C.chy_has_ca_models(m.lib.ye()) == 0 {
		return nil, ErrUnavailable
	}
	var cerr *C.spotter_error
	n := int(C.chy_mc_ca_count(m.lib.ye(), (*C.spotter_multi_conf)(m.h), &cerr))
	if e := m.lib.spErrKeep(cerr); e != nil {
		return nil, e
	}
	out := make([]string, 0, max(n, 0))
	for i := range n {
		name := C.chy_mc_ca_name(m.lib.ye(), (*C.spotter_multi_conf)(m.h), C.int(i), &cerr)
		if e := m.lib.spErrKeep(cerr); e != nil {
			return nil, e
		}
		out = append(out, gostr(name))
	}
	return out, nil
}

// Close frees the spotter (spotter_destroy).
func (s *Spotter) Close() error {
	if s == nil || s.h == nil {
		return nil
	}
	var err *C.spotter_error
	C.chy_sp_destroy(s.lib.ye(), (*C.spotter)(s.h), &err)
	s.h = nil
	return s.lib.spErr(err)
}
