//go:build cgo && linux && arm

// Working with a ready interpreter: inputs, execution, outputs, shape changes
// and reading tensor descriptions into Go.

package tflite

/*
#include "shim.h"
*/
import "C"

import (
	"fmt"
	"unsafe"
)

// SetInput copies the whole input tensor. Partial filling is forbidden: it
// would hide layout errors in PCM and other input buffers.
func (m *Model) SetInput(index int, data []byte) error {
	ci, err := m.executionInterpreter()
	if err != nil {
		return err
	}
	if C.cht_has_tensor_copy_from_buffer(m.lib.lib()) == 0 {
		return ErrUnavailable
	}
	if index < 0 || index >= len(m.inputs) {
		return fmt.Errorf("tflite: input index %d outside [0,%d)", index, len(m.inputs))
	}
	if len(data) != m.inputs[index].Bytes {
		return fmt.Errorf("tflite: input %d: data size %d, want %d", index, len(data), m.inputs[index].Bytes)
	}
	tensor := C.cht_get_input_tensor(m.lib.lib(), ci, C.int32_t(index))
	if tensor == nil {
		return fmt.Errorf("tflite: input %d: TfLiteTensor is nil", index)
	}
	var ptr unsafe.Pointer
	if len(data) > 0 {
		ptr = unsafe.Pointer(&data[0])
	}
	if status := C.cht_tensor_copy_from_buffer(m.lib.lib(), tensor, ptr, C.size_t(len(data))); status != 0 {
		return fmt.Errorf("tflite: TfLiteTensorCopyFromBuffer input %d: status %d", index, int(status))
	}
	return nil
}

// Invoke runs the interpreter with the inputs set before.
func (m *Model) Invoke() error {
	ci, err := m.executionInterpreter()
	if err != nil {
		return err
	}
	if C.cht_has_interpreter_invoke(m.lib.lib()) == 0 {
		return ErrUnavailable
	}
	if status := C.cht_interpreter_invoke(m.lib.lib(), ci); status != 0 {
		return fmt.Errorf("tflite: TfLiteInterpreterInvoke: status %d", int(status))
	}
	return nil
}

// Output returns a new Go buffer with the full contents of an output tensor.
func (m *Model) Output(index int) ([]byte, error) {
	ci, err := m.executionInterpreter()
	if err != nil {
		return nil, err
	}
	if C.cht_has_tensor_copy_to_buffer(m.lib.lib()) == 0 {
		return nil, ErrUnavailable
	}
	if index < 0 || index >= len(m.outputs) {
		return nil, fmt.Errorf("tflite: output index %d outside [0,%d)", index, len(m.outputs))
	}
	tensor := C.cht_get_output_tensor(m.lib.lib(), ci, C.int32_t(index))
	if tensor == nil {
		return nil, fmt.Errorf("tflite: output %d: TfLiteTensor is nil", index)
	}
	data := make([]byte, m.outputs[index].Bytes)
	var ptr unsafe.Pointer
	if len(data) > 0 {
		ptr = unsafe.Pointer(&data[0])
	}
	if status := C.cht_tensor_copy_to_buffer(m.lib.lib(), tensor, ptr, C.size_t(len(data))); status != 0 {
		return nil, fmt.Errorf("tflite: TfLiteTensorCopyToBuffer output %d: status %d", index, int(status))
	}
	return data, nil
}

// ResizeInput changes an input's shape, reallocates the tensors and refreshes the metadata
// of both sides of the interpreter: RNNT output shapes may depend on the input.
func (m *Model) ResizeInput(index int, shape []int) error {
	ci, err := m.executionInterpreter()
	if err != nil {
		return err
	}
	if C.cht_has_interpreter_resize_input_tensor(m.lib.lib()) == 0 {
		return ErrUnavailable
	}
	if index < 0 || index >= len(m.inputs) {
		return fmt.Errorf("tflite: input index %d outside [0,%d)", index, len(m.inputs))
	}
	if len(shape) == 0 {
		return fmt.Errorf("tflite: input %d: empty shape", index)
	}
	if int64(len(shape)) > int64(1<<31-1) {
		return fmt.Errorf("tflite: input %d: %d dimensions do not fit in int32", index, len(shape))
	}
	dims := make([]C.int32_t, len(shape))
	for i, dim := range shape {
		if int64(dim) < int64(-1<<31) || int64(dim) > int64(1<<31-1) {
			return fmt.Errorf("tflite: input %d: dimension %d with value %d does not fit in int32", index, i, dim)
		}
		dims[i] = C.int32_t(dim)
	}
	if status := C.cht_interpreter_resize_input_tensor(m.lib.lib(), ci, C.int32_t(index), &dims[0], C.int32_t(len(dims))); status != 0 {
		return fmt.Errorf("tflite: TfLiteInterpreterResizeInputTensor input %d: status %d", index, int(status))
	}
	if status := C.cht_interpreter_allocate_tensors(m.lib.lib(), ci); status != 0 {
		return fmt.Errorf("tflite: TfLiteInterpreterAllocateTensors after ResizeInput: status %d", int(status))
	}
	inputs, err := m.readTensorInfos(true)
	if err != nil {
		return err
	}
	outputs, err := m.readTensorInfos(false)
	if err != nil {
		return err
	}
	m.inputs = inputs
	m.outputs = outputs
	return nil
}

func (m *Model) executionInterpreter() (*C.TfLiteInterpreter, error) {
	if m == nil || m.lib == nil || m.lib.h == nil || m.interpreter == nil {
		return nil, ErrUnavailable
	}
	return (*C.TfLiteInterpreter)(m.interpreter), nil
}

func (m *Model) readTensorInfos(input bool) ([]TensorInfo, error) {
	if m == nil || m.lib == nil || m.lib.h == nil || m.interpreter == nil {
		return nil, ErrUnavailable
	}
	ci := (*C.TfLiteInterpreter)(m.interpreter)
	var count C.int32_t
	kind := "output"
	if input {
		kind = "input"
		count = C.cht_get_input_tensor_count(m.lib.lib(), ci)
	} else {
		count = C.cht_get_output_tensor_count(m.lib.lib(), ci)
	}
	if count < 0 {
		return nil, fmt.Errorf("tflite: number of %s tensors: %d", kind, int(count))
	}

	infos := make([]TensorInfo, int(count))
	for i := range infos {
		var tensor *C.TfLiteTensor
		if input {
			tensor = C.cht_get_input_tensor(m.lib.lib(), ci, C.int32_t(i))
		} else {
			tensor = C.cht_get_output_tensor(m.lib.lib(), ci, C.int32_t(i))
		}
		if tensor == nil {
			return nil, fmt.Errorf("tflite: %s %d: TfLiteTensor is nil", kind, i)
		}
		ndims := C.cht_tensor_num_dims(m.lib.lib(), tensor)
		if ndims < 0 {
			return nil, fmt.Errorf("tflite: %s %d: number of dimensions %d", kind, i, int(ndims))
		}
		shape := make([]int, int(ndims))
		for d := range shape {
			shape[d] = int(C.cht_tensor_dim(m.lib.lib(), tensor, C.int32_t(d)))
		}
		bytes := C.cht_tensor_byte_size(m.lib.lib(), tensor)
		if uint64(bytes) > uint64(^uint(0)>>1) {
			return nil, fmt.Errorf("tflite: %s %d: size %d does not fit in int", kind, i, uint64(bytes))
		}
		infos[i] = TensorInfo{
			Index: i,
			Type:  int(C.cht_tensor_type(m.lib.lib(), tensor)),
			Shape: shape,
			Bytes: int(bytes),
		}
		if name := C.cht_tensor_name(m.lib.lib(), tensor); name != nil {
			infos[i].Name = C.GoString(name)
		}
	}
	return infos, nil
}
