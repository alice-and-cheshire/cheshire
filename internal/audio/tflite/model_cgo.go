//go:build cgo && linux && arm

// Model lifecycle: FlatBuffer, options, interpreter (with the stock
// or vendor resolver), tensor allocation, and freeing in
// a safe order.

package tflite

/*
#include "shim.h"
*/
import "C"

import (
	"fmt"
	"unsafe"
)

// Model owns the TFLite model, options and interpreter.
type Model struct {
	lib         *Library
	model       unsafe.Pointer // *C.TfLiteModel
	options     unsafe.Pointer // *C.TfLiteInterpreterOptions
	interpreter unsafe.Pointer // *C.TfLiteInterpreter
	resolver    unsafe.Pointer // void* from TfLiteCustomOpResolverCreate
	inputs      []TensorInfo
	outputs     []TensorInfo
}

// ReadModel loads the FlatBuffer and weights without creating an interpreter. This
// level suits models with vendor ops (for example RNN-T): the format and
// availability of the file are checked, while execution is explicitly marked unavailable.
func (l *Library) ReadModel(path string) (*Model, error) {
	if l == nil || l.h == nil {
		return nil, ErrUnavailable
	}
	if path == "" {
		return nil, fmt.Errorf("tflite: empty model path")
	}
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	cm := C.cht_model_create_from_file(l.lib(), cpath)
	if cm == nil {
		return nil, fmt.Errorf("tflite: TfLiteModelCreateFromFile %q: model not created", path)
	}
	return &Model{lib: l, model: unsafe.Pointer(cm)}, nil
}

// NewModel loads a model from a FlatBuffer file, creates a single-threaded
// interpreter and allocates the tensors. Input and output descriptions are copied into Go
// right away, so Inputs and Outputs never call into C again.
func (l *Library) NewModel(path string) (*Model, error) {
	m, err := l.ReadModel(path)
	if err != nil {
		return nil, err
	}

	co := C.cht_options_create(l.lib())
	if co == nil {
		_ = m.Close()
		return nil, fmt.Errorf("tflite: TfLiteInterpreterOptionsCreate: options not created")
	}
	m.options = unsafe.Pointer(co)
	C.cht_options_set_num_threads(l.lib(), co, 1)

	ci := C.cht_interpreter_create(l.lib(), (*C.TfLiteModel)(m.model), co)
	if ci == nil {
		_ = m.Close()
		return nil, fmt.Errorf("tflite: TfLiteInterpreterCreate %q: interpreter not created", path)
	}
	return m.adopt(ci, path)
}

// NewModelWithResolver creates an interpreter through the vendor custom op
// resolver. This ABI is optional: if libtflite.so lacks it, the basic Open,
// ReadModel and NewModel keep working, and this method returns ErrUnavailable.
func (l *Library) NewModelWithResolver(path, tag string, xnnpack, nnapi bool) (*Model, error) {
	return l.NewModelWithResolverThreads(path, tag, xnnpack, nnapi, 1)
}

// NewModelWithResolverThreads is NewModelWithResolver with an explicit thread count.
func (l *Library) NewModelWithResolverThreads(path, tag string, xnnpack, nnapi bool, threads int) (*Model, error) {
	m, err := l.ReadModel(path)
	if err != nil {
		return nil, err
	}

	buf := make([]byte, 512)
	if C.cht_resolve_custom_resolver(l.lib(), (*C.char)(unsafe.Pointer(&buf[0])), C.int(len(buf))) != 0 {
		_ = m.Close()
		return nil, fmt.Errorf("%w: %s", ErrUnavailable, cstr(buf))
	}

	co := C.cht_options_create(l.lib())
	if co == nil {
		_ = m.Close()
		return nil, fmt.Errorf("tflite: TfLiteInterpreterOptionsCreate: options not created")
	}
	m.options = unsafe.Pointer(co)
	if threads <= 0 {
		threads = 1
	}
	C.cht_options_set_num_threads(l.lib(), co, C.int(threads))
	C.cht_add_custom_ops_registrators(l.lib(), co)

	ctag := C.CString(tag)
	defer C.free(unsafe.Pointer(ctag))
	resolver := C.cht_custom_op_resolver_create(l.lib(), ctag)
	if resolver == nil {
		_ = m.Close()
		return nil, fmt.Errorf("tflite: TfLiteCustomOpResolverCreate %q: resolver not created", tag)
	}
	m.resolver = unsafe.Pointer(resolver)

	if xnnpack {
		if status := C.cht_enable_xnnpack_delegate(l.lib(), resolver); status != 0 {
			_ = m.Close()
			return nil, fmt.Errorf("tflite: TfLiteEnableXnnPackDelegate %q: status %d", tag, int(status))
		}
	}
	if nnapi {
		if status := C.cht_enable_nnapi_delegate(l.lib(), resolver); status != 0 {
			_ = m.Close()
			return nil, fmt.Errorf("tflite: TfLiteEnableNnApiDelegate %q: status %d", tag, int(status))
		}
	}

	// The argument order was recovered from the firmware's libtflite.so: the resolver goes
	// between the model and the options, not after them.
	ci := C.cht_interpreter_create_with_custom_resolver(l.lib(), (*C.TfLiteModel)(m.model), resolver, co)
	if ci == nil {
		_ = m.Close()
		return nil, fmt.Errorf("tflite: TfLiteInterpreterCreateWithCustomResolver %q: interpreter not created", path)
	}
	return m.adopt(ci, path)
}

// Close frees the objects in a safe order: interpreter, options,
// model, then resolver. Calling it again is safe.
func (m *Model) Close() error {
	if m == nil {
		return nil
	}
	if m.lib != nil && m.lib.h != nil {
		if m.interpreter != nil {
			C.cht_interpreter_delete(m.lib.lib(), (*C.TfLiteInterpreter)(m.interpreter))
		}
		if m.options != nil {
			C.cht_options_delete(m.lib.lib(), (*C.TfLiteInterpreterOptions)(m.options))
		}
		if m.model != nil {
			C.cht_model_delete(m.lib.lib(), (*C.TfLiteModel)(m.model))
		}
		if m.resolver != nil {
			C.cht_custom_op_resolver_delete(m.lib.lib(), m.resolver)
		}
	}
	m.interpreter = nil
	m.options = nil
	m.model = nil
	m.resolver = nil
	return nil
}

// adopt hands the created interpreter to the Model, allocates the tensors and
// copies the input and output descriptions into Go; after that Inputs and Outputs do not
// call into C. On any error the whole Model is closed: a half-built
// model never escapes.
func (m *Model) adopt(ci *C.TfLiteInterpreter, path string) (*Model, error) {
	m.interpreter = unsafe.Pointer(ci)
	if status := C.cht_interpreter_allocate_tensors(m.lib.lib(), ci); status != 0 {
		_ = m.Close()
		return nil, fmt.Errorf("tflite: TfLiteInterpreterAllocateTensors %q: status %d", path, int(status))
	}
	var err error
	if m.inputs, err = m.readTensorInfos(true); err != nil {
		_ = m.Close()
		return nil, err
	}
	if m.outputs, err = m.readTensorInfos(false); err != nil {
		_ = m.Close()
		return nil, err
	}
	return m, nil
}
