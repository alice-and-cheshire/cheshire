//go:build linux

package main

import "golang.org/x/sys/unix"

// reboot reboots the speaker (linux only; on a dev machine the build goes without it).
// unix.Reboot passes both magic constants: without them the syscall silently returns EINVAL.
// Found on 2026-10-25, when a renumbered protocol turned UpdateAvailable
// into Reboot on old stations, and the broken reboot() saved them.
func reboot() {
	unix.Sync()
	_ = unix.Reboot(unix.LINUX_REBOOT_CMD_RESTART)
}
