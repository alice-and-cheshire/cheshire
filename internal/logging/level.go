// Package logging holds small slog helpers shared by the station daemons: the trace level and
// parsing the level from a flag or env. Both used to live as copies in each daemon's main and
// drifted apart.
package logging

import (
	"log/slog"
	"strings"
)

// LevelTrace is finer than DEBUG: every audio period, every IPC frame.
const LevelTrace = slog.Level(-8)

// ParseLevel accepts trace|debug|info|warn|error; anything else is info, so a typo in env does
// not switch the log off.
func ParseLevel(s string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "trace":
		return LevelTrace
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
