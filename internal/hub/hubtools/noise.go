package hubtools

import (
	"context"
	"time"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

type noiseArgs struct {
	// white | pink | brown | stop
	Color string `json:"color"`
	// How many minutes to play; 0 means until stopped.
	Minutes int `json:"minutes,omitempty"`
}

type noiseResult struct {
	Ok    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

func noiseTool(h Noise) (tool.Tool, error) {
	return functiontool.New(functiontool.Config{
		Name: "noise",
		Description: "Шум для сна на этой колонке, хаб генерирует его сам (без Spotify): white — белый, " +
			"pink — розовый (мягче), brown — коричневый (глухой, как водопад). stop — выключить. " +
			"minutes — сколько играть (затихнет в конце); 0 — пока не скажут «стоп». Музыка при этом встаёт на паузу.",
	}, func(ctx adkagent.Context, args noiseArgs) (noiseResult, error) {
		return runNoise(ctx, h, args), nil
	})
}

func runNoise(ctx context.Context, h Noise, args noiseArgs) noiseResult {
	if h == nil {
		return noiseResult{Error: errNoHub.Error()}
	}
	color := args.Color
	switch color {
	case "white", "pink", "brown":
	case "stop", "":
		color = ""
	default:
		return noiseResult{Error: "color: white|pink|brown|stop"}
	}
	if args.Minutes < 0 || args.Minutes > 600 {
		return noiseResult{Error: "minutes 0..600"}
	}
	if err := h.Noise(ctx, color, time.Duration(args.Minutes)*time.Minute); err != nil {
		return noiseResult{Error: err.Error()}
	}
	return noiseResult{Ok: true}
}
