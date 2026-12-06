package tflite

import (
	"errors"
	"reflect"
	"testing"
)

func TestDefaultSearchPaths(t *testing.T) {
	want := []string{
		"/system/vendor/quasar/libs/libtflite.so",
		"/usr/lib/libtflite.so",
		"/data/cheshire/lib/libtflite.so", // Mini 1: only our bundle
	}
	if !reflect.DeepEqual(DefaultSearchPaths, want) {
		t.Fatalf("DefaultSearchPaths = %v, want %v", DefaultSearchPaths, want)
	}
}

func TestOpenExplicitPathFails(t *testing.T) {
	if _, err := Open("/nonexistent/libtflite.so"); err == nil {
		t.Fatal("want an error for a nonexistent path")
	}
}

func TestZeroAndNilHandles(t *testing.T) {
	var lib Library
	if _, err := lib.NewModel("model.tflite"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("NewModel on a nil Library: %v, want ErrUnavailable", err)
	}
	if _, err := lib.NewModelWithResolver("model.tflite", "maind", false, false); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("NewModelWithResolver on a nil Library: %v, want ErrUnavailable", err)
	}
	if err := lib.Close(); err != nil {
		t.Fatalf("Close of a nil Library: %v", err)
	}
	if err := (*Library)(nil).Close(); err != nil {
		t.Fatalf("Close nil Library: %v", err)
	}

	var model Model
	if err := model.SetInput(0, nil); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("SetInput of a nil Model: %v, want ErrUnavailable", err)
	}
	if err := model.Invoke(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Invoke of a nil Model: %v, want ErrUnavailable", err)
	}
	if _, err := model.Output(0); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Output of a nil Model: %v, want ErrUnavailable", err)
	}
	if err := model.ResizeInput(0, []int{1}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ResizeInput of a nil Model: %v, want ErrUnavailable", err)
	}
	if err := model.Close(); err != nil {
		t.Fatalf("Close of a nil Model: %v", err)
	}
	if err := (*Model)(nil).Close(); err != nil {
		t.Fatalf("Close nil Model: %v", err)
	}
	if (*Model)(nil).Inputs() != nil || (*Model)(nil).Outputs() != nil {
		t.Fatal("Inputs/Outputs of a nil Model must return nil")
	}
}

func TestTensorInfoShapeCopied(t *testing.T) {
	m := &Model{
		inputs: []TensorInfo{{Index: 0, Name: "audio", Type: 1, Shape: []int{1, 16000}, Bytes: 64000}},
		outputs: []TensorInfo{
			{Index: 0, Type: 9, Shape: []int{1, 12}, Bytes: 12},
			{Index: 1, Type: 2, Shape: []int{1, 1}, Bytes: 4},
		},
	}

	inputs := m.Inputs()
	inputs[0].Index = 42
	inputs[0].Shape[1] = 1
	got := m.Inputs()
	if got[0].Index != 0 || got[0].Name != "audio" || !reflect.DeepEqual(got[0].Shape, []int{1, 16000}) {
		t.Fatalf("Inputs shares memory with the result of the previous call: %+v", got[0])
	}

	outputs := m.Outputs()
	outputs[0].Shape[1] = 99
	outputs[1].Shape[0] = 99
	gotOutputs := m.Outputs()
	if !reflect.DeepEqual(gotOutputs, m.outputs) {
		t.Fatalf("Outputs shares Shape with the result of the previous call: %+v", gotOutputs)
	}
	if len(gotOutputs) > 0 && len(inputs) > 0 && &gotOutputs[0] == &inputs[0] {
		t.Fatal("Inputs and Outputs must be independent slices")
	}
}
