package heal

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// DefaultStampsPath is where the self-healing stamps live. On the station /run is tmpfs:
// it is cleared at boot, and the window limits restart loops on dead
// hardware (the process restarts, the memory of past heals lives in the file).
const DefaultStampsPath = "/run/cheshire/pdm-heals"

const (
	// Window and Max: at most Max heals per Window, otherwise an endless
	// restart loop on dead hardware.
	Window = 10 * time.Minute
	Max    = 4
	// keepStamps is how many stamps to keep: the heals counter in telemetry
	// shows heals per session, and the file does not grow forever.
	keepStamps = 1000
)

// Limiter limits how often healing happens, using timestamps in a file. The clock and
// file system are injected; zero fields mean the real ones.
type Limiter struct {
	Path      string
	Now       func() time.Time
	ReadFile  func(string) ([]byte, error)
	WriteFile func(string, []byte) error
}

func (l *Limiter) path() string {
	if l.Path == "" {
		return DefaultStampsPath
	}
	return l.Path
}

func (l *Limiter) now() time.Time {
	if l.Now == nil {
		return time.Now()
	}
	return l.Now()
}

func (l *Limiter) stamps() []time.Time {
	read := l.ReadFile
	if read == nil {
		read = os.ReadFile
	}
	b, err := read(l.path())
	if err != nil {
		return nil
	}
	var out []time.Time
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if t, err := time.Parse(time.RFC3339, line); err == nil {
			out = append(out, t)
		}
	}
	return out
}

// Allow reports whether healing is allowed now; if so, the stamp is written at once: healing
// by exiting the process leaves no chance to write it later.
func (l *Limiter) Allow() bool {
	now := l.now()
	stamps := l.stamps()
	recent := 0
	for _, t := range stamps {
		if now.Sub(t) < Window {
			recent++
		}
	}
	if recent >= Max {
		return false
	}
	stamps = append(stamps, now)
	if n := len(stamps) - keepStamps; n > 0 {
		stamps = stamps[n:]
	}
	var b strings.Builder
	for _, t := range stamps {
		fmt.Fprintf(&b, "%s\n", t.Format(time.RFC3339))
	}
	write := l.WriteFile
	if write == nil {
		write = func(path string, data []byte) error {
			_ = os.MkdirAll(filepath.Dir(path), 0o755)
			return os.WriteFile(path, data, 0o644)
		}
	}
	_ = write(l.path(), []byte(b.String())) // a dev machine without /run is fine
	return true
}

// Count is how many heals were recorded since boot (tmpfs), for telemetry.
func (l *Limiter) Count() int { return len(l.stamps()) }
