package main

import (
	"log/slog"
	"syscall"
	"unsafe"
)

const (
	schedFIFO       = 1
	capturePriority = 10
)

// raiseCapturePriority gives the microphone read thread real-time priority. It sleeps in ALSA almost
// all the time and wakes for fractions of a millisecond, and being late costs more than anything else on
// the speaker: on the Mini a read after an interrupt has 16 ms, then audio is lost. If it fails (not root),
// we work as is.
func raiseCapturePriority(log *slog.Logger) {
	param := struct{ priority int32 }{capturePriority}
	_, _, errno := syscall.Syscall(syscall.SYS_SCHED_SETSCHEDULER, 0, schedFIFO, uintptr(unsafe.Pointer(&param)))
	if errno != 0 {
		log.Warn("capture: failed to set real-time priority", "err", errno)
	}
}
