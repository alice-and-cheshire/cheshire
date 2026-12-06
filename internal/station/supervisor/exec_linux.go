//go:build linux

package supervisor

import "syscall"

// sysProcAttr: its own group, and the death of cheshired (panic, SIGKILL) takes audiod with it:
// otherwise an orphaned audiod would hold the microphone, and the next cheshired would step aside.
func sysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
}
