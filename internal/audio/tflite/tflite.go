// Package tflite is a minimal wrapper of the stock libtflite.so through dlopen.
//
// Neither the library nor its headers are needed at build time: every call is resolved through
// dlsym on linux/arm+cgo, where the stations' 32-bit library lives. On other
// platforms Open returns ErrUnavailable, so the package can be tested
// on the dev machine without the firmware and models.
//
// ReadModel loads a FlatBuffer without an interpreter and is suitable for a safe
// probe of the whole firmware. NewModel creates the model and a single-threaded interpreter and
// allocates the tensors; stock models with vendor ops need
// NewModelWithResolver and the matching registry tag inside libtflite.so.
// Close the Model first, then the Library: unloading the library before
// its objects are freed is not allowed. One Model is not thread-safe.
package tflite

import "errors"

// DefaultSearchPaths are the locations of libtflite.so on the Mini and Midi. Open("") tries
// them in order. The last one is our Mini 1 bundle: its rootfs has no such library, it
// sits next to the new glibc and libyandex_evil.so (docs/mini-port.md).
var DefaultSearchPaths = []string{
	"/system/vendor/quasar/libs/libtflite.so",
	"/usr/lib/libtflite.so",
	"/data/cheshire/lib/libtflite.so",
}

// ErrUnavailable: the platform is not supported, or the library is already closed.
var ErrUnavailable = errors.New("tflite: unavailable on this platform (needs linux/arm + cgo)")

// TensorInfo describes an input or output after AllocateTensors.
// Type is the TfLiteType value; Shape and Bytes are copied from the C structs. Name
// stays empty if an old libtflite.so does not export TfLiteTensorName.
type TensorInfo struct {
	Index int
	Name  string
	Type  int
	Shape []int
	Bytes int
}

// Library and Model are declared separately in each build: in cgo (lib_cgo.go,
// model_cgo.go) they hold the libtflite.so handles, in the stub (stub.go)
// only the tensor descriptions that Inputs and Outputs read, so that on the
// dev machine the type carries no pointers nobody touches.

// Inputs returns the input descriptions in TFLite order. The slice and Shape are
// independent copies: changing them does not affect the Model.
func (m *Model) Inputs() []TensorInfo {
	if m == nil {
		return nil
	}
	return cloneTensorInfos(m.inputs)
}

// Outputs returns the output descriptions in TFLite order. The slice and Shape are
// independent copies: changing them does not affect the Model.
func (m *Model) Outputs() []TensorInfo {
	if m == nil {
		return nil
	}
	return cloneTensorInfos(m.outputs)
}

func cloneTensorInfos(src []TensorInfo) []TensorInfo {
	if src == nil {
		return nil
	}
	dst := make([]TensorInfo, len(src))
	for i := range src {
		dst[i] = src[i]
		if src[i].Shape != nil {
			dst[i].Shape = make([]int, len(src[i].Shape))
			copy(dst[i].Shape, src[i].Shape)
		}
	}
	return dst
}
