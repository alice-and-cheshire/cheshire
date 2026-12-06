// volume.go is the station volume tool: «громче»/«тише»/«сделай потише»
// by voice. audiod holds the volume (the source of truth): the tool sends a command to
// the current turn's station, and the display and HA update from the station's event.
package stationtools

import (
	"context"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// VolumeCommander is the volume of the turn's station.
type VolumeCommander struct {
	// Send is a command to the station the turn comes from.
	Send func(ctx context.Context, cmd *stationv1.Command) error
}

// volumeArgs is what the model asks to do with the volume.
type volumeArgs struct {
	// up | down | set
	Action string `json:"action"`
	// set: absolute level 0..100.
	Level uint32 `json:"level,omitempty"`
	// Step for up/down (default 10).
	Step int32 `json:"step,omitempty"`
}

// volumeResult is the result.
type volumeResult struct {
	Ok    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// Tool registers volume with the agent.
func (t *VolumeCommander) Tool() (tool.Tool, error) {
	return functiontool.New(functiontool.Config{
		Name: "volume",
		Description: "Громкость КОЛОНКИ, на которой говорим: «громче»/«тише»/" +
			"«сделай потише»/«уровень 30». Колонка покажет уровень на дисплее. " +
			"action=up — прибавить (step, по умолчанию 10), action=down — убавить, " +
			"action=set — точный уровень (level 0..100).",
	}, func(ctx adkagent.Context, args volumeArgs) (volumeResult, error) {
		return t.run(ctx, args), nil
	})
}

func (t *VolumeCommander) run(ctx context.Context, args volumeArgs) volumeResult {
	if t.Send == nil {
		return volumeResult{Ok: false, Error: "станция недоступна"}
	}
	var cmd *stationv1.Command
	switch args.Action {
	case "up", "down":
		// action sets the direction, step only the amount: «тише на -5» must not
		// make it louder.
		step := max(args.Step, -args.Step)
		if step == 0 {
			step = 10
		}
		if args.Action == "down" {
			step = -step
		}
		cmd = &stationv1.Command{Kind: &stationv1.Command_Volume{Volume: &stationv1.SetVolume{
			Change: &stationv1.SetVolume_Delta{Delta: step},
		}}}
	case "set":
		if args.Level > 100 {
			return volumeResult{Ok: false, Error: "level 0..100"}
		}
		cmd = &stationv1.Command{Kind: &stationv1.Command_Volume{Volume: &stationv1.SetVolume{
			Change: &stationv1.SetVolume_Level{Level: args.Level},
		}}}
	default:
		return volumeResult{Ok: false, Error: "action: up|down|set"}
	}
	if err := t.Send(ctx, cmd); err != nil {
		return volumeResult{Ok: false, Error: err.Error()}
	}
	return volumeResult{Ok: true}
}
