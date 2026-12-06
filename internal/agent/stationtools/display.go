// display.go is the station display tool: the agent shows short
// text (temperature, timer) or a small picture on the segment display.
// The hub delivers it (to the turn's station), the agent only needs to know it was delivered,
// so Send is injected as a callback rather than a session client.
package stationtools

import (
	"context"

	stationv1 "github.com/alice-and-cheshire/cheshire/gen/go/cheshire/station/v1"

	adkagent "google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
)

// Display links the agent to the station's display.
type Display struct {
	// Send delivers a frame to the turn's station; the hub sets it after start.
	Send func(ctx context.Context, show *stationv1.DisplayShow) error
}

// displayArgs is what the model asks to show.
type displayArgs struct {
	// Text: digits, Latin letters, '°' (temperature: "-3°", "21°"),
	// ':' (time "9:41"), '-', space. Cyrillic is not displayed.
	Text string `json:"text"`
	// How long to show it, in seconds; 0 means the default minute.
	DurationSeconds int `json:"duration_seconds,omitempty"`
	// Scrolling text (text longer than 4 characters scrolls).
	Scroll bool `json:"scroll,omitempty"`
	// A small dot picture: rain|snow|sun|pulse; drawn over the
	// digits without getting in the way of the text.
	Animation string `json:"animation,omitempty"`
}

// Tool registers display with the agent.
func (d *Display) Tool() (tool.Tool, error) {
	return functiontool.New(functiontool.Config{
		Name: "display",
		Description: "Показать короткий текст на дисплее станции (4 семисегментные цифры, " +
			"двоеточие, градус). Показывается поверх часов и возвращается к ним сам. " +
			"Используй для таймеров («25:00»), напоминаний, значений по запросу. " +
			"Текст: цифры и латиница (кириллица НЕ отображается), '°' для градусов, ':' для времени. " +
			"Дольше 4 символов — ставь scroll=true. animation: rain|snow|sun|pulse — " +
			"картиночка из точек. Погоду НЕ показывай: дисплей обновляется автоматически.",
	}, func(ctx adkagent.Context, args displayArgs) (displayResult, error) {
		return d.run(ctx, args), nil
	})
}

func (d *Display) run(ctx context.Context, args displayArgs) displayResult {
	if d.Send == nil {
		return displayResult{Ok: false, Error: "дисплей не подключён"}
	}
	ms := int32(args.DurationSeconds) * 1000
	if ms <= 0 {
		ms = 60_000 // the default minute if the model gave no duration
	}
	if err := d.Send(ctx, &stationv1.DisplayShow{
		Text:       args.Text,
		Scroll:     args.Scroll,
		Animation:  args.Animation,
		DurationMs: ms,
	}); err != nil {
		return displayResult{Ok: false, Error: err.Error()}
	}
	return displayResult{Ok: true, Text: args.Text, Seconds: ms / 1000}
}

// displayResult is the tool's answer.
type displayResult struct {
	Ok      bool   `json:"ok"`
	Text    string `json:"text,omitempty"`
	Seconds int32  `json:"seconds,omitempty"`
	Error   string `json:"error,omitempty"`
}
