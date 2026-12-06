// proclog.go — logs of external processes (Soloist, pulseaudio) into slog. Soloist with --verbose
// writes 100 lines a minute, all about the garbage collector: over 3.5 days that was 2/3 of the hub's
// log, with the turns lost in it. What matters stays at its level, the rest goes to trace.
package music

import (
	"context"
	"io"
	"log/slog"
	"regexp"
	"strings"

	"github.com/alice-and-cheshire/cheshire/internal/logging"
)

// classifyFunc decides a line's fate: level and text.
type classifyFunc func(line string) (slog.Level, string)

// maxProcLine — the line ceiling: a process without newlines must not eat memory.
const maxProcLine = 64 << 10

// newProcLog — an io.Writer for the stderr of process name: lines (logging.Lines) without ANSI
// colours, with the level and text from classify, into the log.
func newProcLog(log *slog.Logger, name string, classify classifyFunc) io.Writer {
	return logging.Lines(maxProcLine, func(raw string) {
		line := strings.TrimSpace(ansiRe.ReplaceAllString(raw, ""))
		if line == "" {
			return
		}
		lvl, text := classify(line)
		log.Log(context.Background(), lvl, name, "line", text)
	})
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

// classifyPulse — pulseaudio prefixes lines with E:/W:/I:/D:. The system in the container has no
// dbus, and the cookie is created on the first run: complaints about them at every start are noise.
func classifyPulse(line string) (slog.Level, string) {
	switch {
	case strings.Contains(line, "system bus"), strings.Contains(line, "D-Bus"), strings.Contains(line, "authkey.c"):
		return slog.LevelDebug, line
	case strings.HasPrefix(line, "E:"):
		return slog.LevelError, line
	case strings.HasPrefix(line, "W:"):
		return slog.LevelWarn, line
	}
	return slog.LevelDebug, line
}

// soloistLineRe — "08:18:28.321 I [f:81      ] text".
var soloistLineRe = regexp.MustCompile(`^\d\d:\d\d:\d\d\.\d+ ([A-Z]) \[[^\]]*\]\s*(.*)$`)

// soloistPlayingRe — `playing spotify:track:ID "Track" by "Artist" [0:40 / 3:44]`.
var soloistPlayingRe = regexp.MustCompile(`^playing (\S+) (.*?)\s*\[\d+:\d+ / \d+:\d+\]$`)

// newSoloistClassifier: a track change is an event worth seeing, while "playing" every 10 s and the
// garbage collector are not. CURL error 42 is our own request cancellation. onPlaying (may be nil)
// learns the new track: the UI shows what is playing without Web API requests.
func newSoloistClassifier(log *slog.Logger, station string, onPlaying func(track string)) classifyFunc {
	current := ""
	return func(line string) (slog.Level, string) {
		m := soloistLineRe.FindStringSubmatch(line)
		if m == nil {
			return logging.LevelTrace, line
		}
		level, text := m[1], m[2]
		if p := soloistPlayingRe.FindStringSubmatch(text); p != nil && p[1] != current {
			current = p[1]
			log.Info("spotify: playing", "station", station, "track", p[2], "uri", p[1])
			if onPlaying != nil {
				onPlaying(p[2])
			}
			return logging.LevelTrace, text
		}
		switch level {
		case "E", "F":
			return slog.LevelError, text
		case "W":
			if strings.Contains(text, "CURL error") {
				return slog.LevelDebug, text
			}
			return slog.LevelWarn, text
		}
		return logging.LevelTrace, text
	}
}
