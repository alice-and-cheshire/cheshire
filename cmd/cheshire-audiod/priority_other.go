//go:build !linux

package main

import "log/slog"

// raiseCapturePriority: real time is only needed on the speaker (linux).
func raiseCapturePriority(*slog.Logger) {}
