//go:build cgo && linux && arm

// Loading libyandex_evil.so, mapping its errors to Go, and event names.
// The library is not linked at build time (design.md §4.4): dlsym in shim.c
// resolves the symbols; every signature comes from firmware .46/.50, see the package doc.

package yevil

/*
#cgo LDFLAGS: -ldl
#include "shim.h"
*/
import "C"

import (
	"fmt"
	"path/filepath"
	"unsafe"
)

// Library is libyandex_evil.so loaded with dlopen.
type Library struct {
	y *C.struct_yevil
}

// Dependencies of libyandex_evil.so without RUNPATH (snapshot .50): TFLite.
var libDeps = []string{"libtflite.so"}

// Open loads libyandex_evil.so with dlopen(RTLD_NOW|RTLD_LOCAL).
// path == "" means DefaultLibPath. Dependencies without RUNPATH (libtflite.so)
// are loaded first from the same directory, as the stock rpath does.
// On the station the library is owned by root, like our process; dlopen is local,
// so the symbols do not leak into the process-wide table.
func Open(path string) (*Library, error) {
	if path == "" {
		path = DefaultLibPath
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		for _, dep := range libDeps {
			// a failure is not fatal: if a dependency is missing, the main
			// dlopen below returns an error naming it
			cdep := C.CString(filepath.Join(dir, dep))
			C.chy_preload(cdep)
			C.free(unsafe.Pointer(cdep))
		}
	}
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	buf := make([]byte, 512)
	y := C.chy_open(cpath, (*C.char)(unsafe.Pointer(&buf[0])), C.int(len(buf)))
	if y == nil {
		return nil, fmt.Errorf("yevil: %s: %s", path, cstr(buf))
	}
	return &Library{y: y}, nil
}

// Close unloads the library (dlclose). Every object created from it must be
// closed before.
func (l *Library) Close() error {
	if l == nil || l.y == nil {
		return nil
	}
	C.chy_close(l.y)
	l.y = nil
	return nil
}

// vqeErr turns a YandexVqeC_Error* into a Go error and frees the C struct.
func (l *Library) vqeErr(e *C.YandexVqeC_Error) error {
	if e == nil {
		return nil
	}
	msg := gostr(C.chy_vqe_err_msg(l.ye(), e))
	C.chy_vqe_err_free(l.ye(), e)
	return &VQEError{Message: msg}
}

// spErr turns a spotter_error* into a Go error and frees it.
func (l *Library) spErr(e *C.spotter_error) error {
	err := l.spErrKeep(e)
	if err == nil {
		return nil
	}
	C.chy_sp_err_free(l.ye(), e)
	return err
}

// spErrKeep is spErr WITHOUT the free: after a failed spotter creation
// in libyandex_evil (spotter.cpp:26, channel count mismatch)
// spotter_error_free segfaults on the half-initialised object
// (seen live on a Mini 1, 2026-10-25): reading the fields is fine, free is not.
// One leaked object per failed engine build is cheaper than a dead
// audiod that the launcher restarts in a loop.
func (l *Library) spErrKeep(e *C.spotter_error) error {
	if e == nil {
		return nil
	}
	return &SpotterError{
		Type:    int(C.chy_sp_type(l.ye(), e)),
		Func:    gostr(C.chy_sp_func(l.ye(), e)),
		Message: gostr(C.chy_sp_msg(l.ye(), e)),
	}
}

func (l *Library) ye() *C.struct_yevil { return l.y }

func gostr(s *C.char) string { return C.GoString(s) }

func cstr(b []byte) string {
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}

// EventName is the event name from the library itself (event_id_to_str),
// so debugging output matches the firmware.
func (l *Library) EventName(ev Event) string {
	if l.y == nil {
		return ev.String()
	}
	return C.GoString(C.chy_ev_name(l.ye(), C.int(ev)))
}

// IsHitOrSubhit is is_hit_or_subhit_event from the library (tells
// activations from service events).
func (l *Library) IsHitOrSubhit(ev Event) bool {
	if l.y == nil {
		return false
	}
	return C.chy_is_hit(l.ye(), C.int(ev)) != 0
}
