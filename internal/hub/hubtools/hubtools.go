// Package hubtools holds the agent tools the hub executes itself rather than the turn's station:
// intercom between stations, do-not-disturb, the sleep timer, noise, memory about the speaker and
// complaints to the developers.
// Each tool needs its own narrow port over internal/hub (Ports), so the tools are tested against a
// fake of their port, without gRPC and stations, and the hub does not depend on ADK. Tool
// descriptions and the errors the model reads are in Russian, like the agent's prompt.
package hubtools

import (
	"context"
	"errors"
	"time"

	"google.golang.org/adk/v2/tool"
)

// IntercomResult — where the intercom phrase went.
type IntercomResult struct {
	Spoken  []string // stations where the phrase will play (in turn with their speech)
	Offline []string // stations that are not connected
	DND     []string // stations in do-not-disturb: it will not play
	Missing []string // places from the request with no station
}

// Tool ports. The station "here" is the turn's station from ctx.

// Intercom — the port of the announce tool.
type Intercom interface {
	// Intercom — says text at places (a room, a station name; «всем»/«везде» means all except this
	// one). The phrase goes out in the background, in the queue of each station's live stream.
	Intercom(ctx context.Context, places []string, text string) (IntercomResult, error)
}

// DND — the port of the do_not_disturb tool.
type DND interface {
	// SetDND — do-not-disturb at place ("" — here); the names of the stations where it was switched.
	SetDND(ctx context.Context, place string, on bool) ([]string, error)
	// DNDStatus — the mode of the stations at place ("" — here): name → on.
	DNDStatus(ctx context.Context, place string) (map[string]bool, error)
}

// Sleep — the port of the sleep_timer tool.
type Sleep interface {
	// SleepTimer — turns music and noise off here after `after` (the last 30 s fade out); 0 cancels
	// the timer. Returns when it will turn off (zero — no timer).
	SleepTimer(ctx context.Context, after time.Duration) (time.Time, error)
	// SleepTimerStatus — when the music here turns off; zero means no timer.
	SleepTimerStatus(ctx context.Context) time.Time
}

// Noise — the port of the noise tool.
type Noise interface {
	// Noise — noise here: white | pink | brown; "" turns it off. forAt > 0 also sets a sleep timer.
	Noise(ctx context.Context, color string, forAt time.Duration) error
}

// Memory — the port of the personal_memory tool.
type Memory interface {
	// Remember — remembers text about this turn's speaker (ErrUnknownSpeaker — the voice is not recognised).
	Remember(ctx context.Context, text string) (MemoryFact, error)
	// Memories — what we remember about the speaker.
	Memories(ctx context.Context) ([]MemoryFact, error)
	// Forget — forgets the speaker's fact id, or all their facts with all; how many were forgotten.
	Forget(ctx context.Context, id string, all bool) (int, error)
}

// Reports — the port of the report_problem tool.
type Reports interface {
	// Report — accepts a complaint about this turn's station and builds the report in the background;
	// ErrReportsOff means complaints are not configured.
	Report(ctx context.Context, complaint string) error
}

// Ports — the ports of all tools; an empty port makes its tool answer with the «хаб недоступен» error.
type Ports struct {
	Intercom Intercom
	DND      DND
	Sleep    Sleep
	Noise    Noise
	Memory   Memory
	Reports  Reports
}

// errNoHub — the tool was built without a hub.
var errNoHub = errors.New("хаб недоступен")

// Tools — all the hub's tools; loc — the home time zone for their answers (nil — the process's zone).
func Tools(p Ports, loc *time.Location) ([]tool.Tool, error) {
	if loc == nil {
		loc = time.Local
	}
	var out []tool.Tool
	var errs []error
	for _, mk := range []func() (tool.Tool, error){
		func() (tool.Tool, error) { return intercomTool(p.Intercom) },
		func() (tool.Tool, error) { return dndTool(p.DND) },
		func() (tool.Tool, error) { return sleepTool(p.Sleep, loc) },
		func() (tool.Tool, error) { return noiseTool(p.Noise) },
		func() (tool.Tool, error) { return memoryTool(p.Memory) },
		func() (tool.Tool, error) { return reportTool(p.Reports) },
	} {
		t, err := mk()
		errs = append(errs, err)
		if err == nil {
			out = append(out, t)
		}
	}
	return out, errors.Join(errs...)
}
