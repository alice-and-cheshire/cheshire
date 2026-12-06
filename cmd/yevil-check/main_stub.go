//go:build !(cgo && linux && arm)

// Stub of yevil-check: on platforms without cgo/linux/arm the tool says that
// it must be built with toolchain/Dockerfile.armhf (see the Makefile).

package main

import (
	"fmt"
	"os"

	"github.com/alice-and-cheshire/cheshire/internal/audio/yevil"
)

func main() {
	fmt.Println("yevil-check is unavailable on this platform (needs linux/arm + cgo).")
	fmt.Println("Build for the station: make yevil-check")
	fmt.Println("Reason:", yevil.ErrUnavailable)
	os.Exit(1)
}
