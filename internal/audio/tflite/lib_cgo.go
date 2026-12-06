//go:build cgo && linux && arm

// Loading libtflite.so. The library is not linked at build time: dlsym in shim.c
// resolves the symbols of the public tensorflow/lite/c/c_api.h.

package tflite

/*
#cgo LDFLAGS: -ldl
#include "shim.h"
*/
import "C"

import (
	"fmt"
	"strings"
	"unsafe"
)

// Library is libtflite.so loaded with dlopen.
type Library struct {
	h *C.struct_tflite_lib
}

// Open loads libtflite.so with dlopen(RTLD_NOW|RTLD_LOCAL).
// path == "" tries DefaultSearchPaths until the first success.
func Open(path string) (*Library, error) {
	if path != "" {
		return openPath(path)
	}
	var errs []string
	for _, candidate := range DefaultSearchPaths {
		lib, err := openPath(candidate)
		if err == nil {
			return lib, nil
		}
		errs = append(errs, err.Error())
	}
	return nil, fmt.Errorf("tflite: libtflite.so not found: %s", strings.Join(errs, "; "))
}

func openPath(path string) (*Library, error) {
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	buf := make([]byte, 512)
	l := C.cht_open(cpath, (*C.char)(unsafe.Pointer(&buf[0])), C.int(len(buf)))
	if l == nil {
		return nil, fmt.Errorf("tflite: %s: %s", path, cstr(buf))
	}
	return &Library{h: l}, nil
}

// Close unloads the library (dlclose). Every Model created from it must
// be closed before.
func (l *Library) Close() error {
	if l == nil || l.h == nil {
		return nil
	}
	C.cht_close(l.h)
	l.h = nil
	return nil
}

func (l *Library) lib() *C.struct_tflite_lib { return l.h }

func cstr(b []byte) string {
	for i, c := range b {
		if c == 0 {
			return string(b[:i])
		}
	}
	return string(b)
}
