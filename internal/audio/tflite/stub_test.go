//go:build !(cgo && linux && arm)

package tflite

import (
	"errors"
	"testing"
)

// On the dev machine the package builds without libtflite.so and honestly reports that
// the implementation is unavailable. The test needs no live models, and they never go into git.
func TestStubUnavailable(t *testing.T) {
	if _, err := Open(""); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Open on the stub: %v, want ErrUnavailable", err)
	}
	lib := &Library{}
	if _, err := lib.ReadModel("model.tflite"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ReadModel on the stub: %v, want ErrUnavailable", err)
	}
	if _, err := lib.NewModel("model.tflite"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("NewModel on the stub: %v, want ErrUnavailable", err)
	}
	if _, err := lib.NewModelWithResolver("model.tflite", "maind", true, true); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("NewModelWithResolver on the stub: %v, want ErrUnavailable", err)
	}
	model := &Model{}
	if err := model.SetInput(0, nil); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("SetInput on the stub: %v, want ErrUnavailable", err)
	}
	if err := model.Invoke(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Invoke on the stub: %v, want ErrUnavailable", err)
	}
	if _, err := model.Output(0); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Output on the stub: %v, want ErrUnavailable", err)
	}
	if err := model.ResizeInput(0, []int{1}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ResizeInput on the stub: %v, want ErrUnavailable", err)
	}
}
