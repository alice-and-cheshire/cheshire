//go:build !linux

package main

// reboot is a stub for dev machines (the speaker is built for linux/arm).
func reboot() {}
