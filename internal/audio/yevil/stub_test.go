//go:build !(cgo && linux && arm)

package yevil

import (
	"errors"
	"testing"
)

// On a dev machine (no cgo/linux/arm) the package builds and honestly returns
// ErrUnavailable. Live tests on the station are cmd/yevil-check (built with
// toolchain/Dockerfile.armhf, run over SSH).

func TestStubUnavailable(t *testing.T) {
	_, err := Open("")
	if err == nil {
		t.Fatalf("this platform must get the stub: want an error, got a Library")
	}
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("want errors.Is(err, ErrUnavailable), got: %v", err)
	}
}
